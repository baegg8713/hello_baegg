// Package web 는 공개 화면, 운영자 화면, JSON API 를 제공하는 HTTP 계층이다.
// 핸들러는 요청 해석·응답 렌더링만 하고, 검증과 비즈니스 로직과 SQL 은 도메인 패키지(catalog, offer, pages, growth)에 있다.
package web

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jmoiron/sqlx"

	"searchproxy/internal/catalog/unit"
	"searchproxy/internal/compare"
	"searchproxy/internal/core"
	"searchproxy/internal/growth"
	"searchproxy/internal/offer"
	"searchproxy/internal/pages"
)

//go:embed templates/*.html static/*
var assets embed.FS

// KST 는 화면 표시용 시간대다.
var KST = time.FixedZone("KST", 9*3600)

// Config 는 서버 설정이다.
type Config struct {
	BaseURL          string // 예: https://example.com (sitemap, canonical 에 사용)
	CookieSecure     bool
	HourlyCostWon    int64   // 재확인 작업 시간당 비용
	ServerCostWon    int64   // 주당 서버·데이터 비용
	ExpiredAlertRate float64 // 만료율 경고 기준(0~1)
	AffiliateActive  bool    // 제휴 승인 후에만 true. false 면 일반 판매처 링크이며 수수료를 받지 않는다
	AdsActive        bool    // 광고 서비스 승인 후에만 true. false 면 광고를 노출하지 않는다
	IndexNowKey      string
	IndexNowSend     func(ctx context.Context, urls []string) error
	Now              func() time.Time
	Logger           *slog.Logger
	RequestTimeout   time.Duration
	Retention        time.Duration // 방문 기록 보관 기간(0 이면 180일)
	DisableCache     bool          // true 면 서버 내부 캐시를 쓰지 않는다(모든 기능은 캐시 없이도 같은 결과를 낸다)
}

// Server 는 HTTP 핸들러 모음이다.
type Server struct {
	DB      *sqlx.DB
	Cfg     Config
	Units   *unit.Registry
	Engine  pages.Engine
	Reg     offer.Registrar
	Tracker growth.Tracker
	Metrics *growth.Metrics
	log     *slog.Logger
	// adsOverride 는 테스트가 광고 실험 그룹을 고정하는 데 쓴다.
	adsOverride string
	tmpl        map[string]*template.Template
	cache       *pageCache
	lim         *limiter
	mu          sync.Mutex
	lastPurge   time.Time
}

// New 는 서버를 만든다.
func New(db *sqlx.DB, cfg Config) (*Server, error) {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.ExpiredAlertRate <= 0 {
		cfg.ExpiredAlertRate = 0.2
	}
	if cfg.HourlyCostWon <= 0 {
		cfg.HourlyCostWon = 15000
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = 25 * time.Second
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(discard{}, nil))
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	units := unit.Default()
	s := &Server{DB: db, Cfg: cfg, Units: units, Engine: pages.Engine{Units: units}, Reg: offer.Registrar{Units: units}, Tracker: growth.Tracker{DB: db}, Metrics: growth.NewMetrics(),
		log: cfg.Logger, cache: newPageCache(), lim: newLimiter()}
	var err error
	if s.tmpl, err = loadTemplates(); err != nil {
		return nil, err
	}
	return s, nil
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

func (s *Server) now() time.Time { return s.Cfg.Now() }

// Handler 는 전체 라우터를 반환한다.
func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID, s.recoverer, s.accessLog, securityHeaders(s.Cfg.CookieSecure), s.timeout)

	static, _ := fs.Sub(assets, "static")
	r.Handle("/static/*", http.StripPrefix("/static/", http.FileServer(http.FS(static))))

	r.Get("/api/healthz", s.healthz)
	r.Get("/robots.txt", s.robots)
	r.Get("/sitemap.xml", s.sitemap)
	r.Get("/rss.xml", s.rss)
	if s.Cfg.IndexNowKey != "" {
		r.Get("/"+s.Cfg.IndexNowKey+".txt", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			fmt.Fprint(w, s.Cfg.IndexNowKey)
		})
	}

	r.Group(func(r chi.Router) {
		r.Use(s.trackBots)
		r.Get("/", s.home)
		r.Get("/category/{slug}", s.categoryPage)
		r.Get("/about/method", s.methodPage)
		r.Get("/about/privacy", s.privacyPage)
		r.Get("/compare/{category}/{question}", s.comparePage)
		r.Get("/go/{id}", s.goOffer)
		r.Post("/api/price-reports", s.priceReport)
		r.Get("/api/compare/{category}/{question}", s.apiCompare)
		r.Get("/openapi.json", s.openAPI)
	})

	s.adminRoutes(r)
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			jsonErr(w, http.StatusNotFound, "존재하지 않는 API 입니다")
			return
		}
		s.errorPage(w, r, http.StatusNotFound, "페이지를 찾을 수 없습니다")
	})
	return r
}

func (s *Server) timeout(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), s.Cfg.RequestTimeout)
		defer cancel()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

// accessLog 는 요청 한 줄을 구조화 로그로 남긴다. 쿼리 문자열·쿠키·헤더·본문은 기록하지 않는다
// (조건 값과 세션·CSRF 토큰 같은 민감 정보가 로그에 남지 않게 한다).
func (s *Server) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: 200}
		next.ServeHTTP(sw, r)
		if rc := chi.RouteContext(r.Context()); rc != nil && s.Metrics != nil {
			route := rc.RoutePattern()
			if route == "" {
				route = "(unmatched)"
			}
			s.Metrics.ObserveRequest(s.now(), route, sw.status, time.Since(start))
		}
		s.log.Info("request", "method", r.Method, "path", redactPath(r.URL.Path), "status", sw.status,
			"ms", time.Since(start).Milliseconds(), "request_id", middleware.GetReqID(r.Context()))
	})
}

// redactPath 는 경로 안의 식별자성 값은 그대로 두되, 관리자 경로의 숫자 이후는 남기지 않는다.
func redactPath(p string) string {
	if len(p) > 200 {
		return p[:200]
	}
	return p
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil && v != http.ErrAbortHandler {
				s.log.Error("panic", "path", r.URL.Path, "value", fmt.Sprint(v))
				if strings.HasPrefix(r.URL.Path, "/api/") {
					jsonErr(w, http.StatusInternalServerError, "일시적인 오류가 발생했습니다")
				} else {
					http.Error(w, "일시적인 오류가 발생했습니다", http.StatusInternalServerError)
				}
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func securityHeaders(secure bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("X-Frame-Options", "DENY")
			h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
			h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
			if secure {
				h.Set("Strict-Transport-Security", "max-age=31536000")
			}
			if strings.HasPrefix(r.URL.Path, "/admin") || strings.HasPrefix(r.URL.Path, "/api/admin") || strings.HasPrefix(r.URL.Path, "/go/") {
				h.Set("X-Robots-Tag", "noindex, nofollow")
			}
			next.ServeHTTP(w, r)
		})
	}
}

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.DB.PingContext(ctx); err != nil {
		http.Error(w, `{"status":"db unavailable"}`, http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprint(w, `{"status":"ok"}`)
}

// pageData 는 모든 템플릿이 공유하는 바깥 틀 데이터다.
type pageData struct {
	Title       string
	Description string
	Canonical   string
	NoIndex     bool
	JSONLD      template.HTML
	Admin       *core.Admin
	Flash       string
	Data        any
}

func (s *Server) render(w http.ResponseWriter, status int, name string, pd pageData) {
	body, err := s.renderString(name, pd)
	if err != nil {
		s.log.Error("render", "template", name, "err", err.Error())
		http.Error(w, "서버 오류", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	fmt.Fprint(w, body)
}

func (s *Server) renderString(name string, pd pageData) (string, error) {
	t, ok := s.tmpl[name]
	if !ok {
		return "", fmt.Errorf("template missing: %s", name)
	}
	var sb strings.Builder
	if err := t.ExecuteTemplate(&sb, "layout", pd); err != nil {
		return "", err
	}
	return sb.String(), nil
}

func (s *Server) errorPage(w http.ResponseWriter, r *http.Request, status int, msg string) {
	s.render(w, status, "error.html", pageData{Title: msg, NoIndex: true, Data: map[string]any{"Status": status, "Message": msg}})
}

// statusOf 는 도메인 오류를 HTTP 상태와 사용자 메시지로 바꾼다. 서버 오류는 메시지를 숨기고 기록한다.
func (s *Server) statusOf(r *http.Request, err error) (int, string) {
	msg := err.Error()
	switch {
	case errors.Is(err, core.ErrInvalid), errors.Is(err, compare.ErrInvalidCondition):
		return http.StatusBadRequest, strings.TrimPrefix(msg, "입력이 올바르지 않습니다: ")
	case errors.Is(err, core.ErrConflict):
		return http.StatusConflict, strings.TrimPrefix(msg, "이미 있는 항목입니다: ")
	case errors.Is(err, core.ErrNotFound), errors.Is(err, pages.ErrNotFound), errors.Is(err, offer.ErrLicenseNotFound):
		return http.StatusNotFound, msg
	case errors.Is(err, pages.ErrNotPublishable), errors.Is(err, compare.ErrTooComplex):
		return http.StatusUnprocessableEntity, msg
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return http.StatusServiceUnavailable, "요청 처리 시간이 초과되었습니다. 잠시 뒤 다시 시도해 주세요"
	}
	s.log.Error("server error", "method", r.Method, "path", r.URL.Path, "err", msg)
	return http.StatusInternalServerError, "일시적인 오류가 발생했습니다"
}

func (s *Server) serverError(w http.ResponseWriter, r *http.Request, err error) {
	status, msg := s.statusOf(r, err)
	s.errorPage(w, r, status, msg)
}

func (s *Server) absURL(path string) string {
	if s.Cfg.BaseURL == "" {
		return path
	}
	return s.Cfg.BaseURL + path
}

func queryString(v url.Values) string {
	if len(v) == 0 {
		return ""
	}
	return "?" + v.Encode()
}
