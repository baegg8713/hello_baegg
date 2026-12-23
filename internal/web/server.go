// Package web 는 공개 화면, 운영자 화면, JSON API 를 제공하는 HTTP 계층이다.
package web

import (
	"context"
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jmoiron/sqlx"

	"searchproxy/internal/core"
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
	IndexNowKey      string
	IndexNowSend     func(ctx context.Context, urls []string) error
	Now              func() time.Time
}

// Server 는 HTTP 핸들러 모음이다.
type Server struct {
	DB    *sqlx.DB
	Cfg   Config
	tmpl  map[string]*template.Template
	cache *pageCache
	lim   *limiter
	mu    sync.Mutex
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
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	s := &Server{DB: db, Cfg: cfg, cache: newPageCache(), lim: newLimiter()}
	var err error
	if s.tmpl, err = loadTemplates(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Server) now() time.Time { return s.Cfg.Now() }

// Handler 는 전체 라우터를 반환한다.
func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID, middleware.Recoverer, securityHeaders(s.Cfg.CookieSecure))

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
	})

	r.Get("/admin/login", s.loginForm)
	r.Post("/admin/login", s.loginSubmit)
	r.Group(func(r chi.Router) {
		r.Use(s.requireAdmin)
		r.Post("/admin/logout", s.logout)
		r.Get("/admin", s.adminDashboard)
		r.Get("/admin/queue", s.adminQueue)
		r.Get("/admin/report", s.adminReport)
		r.Get("/admin/offers/{id}", s.adminOffer)
		r.Group(func(r chi.Router) {
			r.Use(s.requireWrite)
			r.Post("/admin/offers/{id}/verify", s.adminVerifyForm)
			r.Post("/admin/offers", s.adminCreateOfferForm)
			r.Post("/admin/pages/{id}/publish", s.adminPublishForm)
			r.Post("/admin/reports/{id}/resolve", s.adminResolveReport)
			r.Post("/api/admin/offers/{id}/verify", s.apiVerify)
			r.Post("/api/admin/pages/{id}/publish", s.apiPublish)
			r.Post("/api/admin/offers", s.apiCreateOffer)
		})
	})
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		s.errorPage(w, r, http.StatusNotFound, "페이지를 찾을 수 없습니다")
	})
	return r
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
	t, ok := s.tmpl[name]
	if !ok {
		http.Error(w, "template missing: "+name, http.StatusInternalServerError)
		return
	}
	var sb strings.Builder
	if err := t.ExecuteTemplate(&sb, "layout", pd); err != nil {
		log.Printf("render %s: %v", name, err)
		http.Error(w, "서버 오류", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	fmt.Fprint(w, sb.String())
}

func (s *Server) errorPage(w http.ResponseWriter, r *http.Request, status int, msg string) {
	s.render(w, status, "error.html", pageData{Title: msg, NoIndex: true, Data: map[string]any{"Status": status, "Message": msg}})
}

func (s *Server) serverError(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("%s %s: %v", r.Method, r.URL.Path, err)
	s.errorPage(w, r, http.StatusInternalServerError, "일시적인 오류가 발생했습니다")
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
