package web

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"searchproxy/internal/core"
	"searchproxy/internal/growth"
)

// 봇 종류. search: 검색 색인, user: 사용자 요청으로 가져오는 AI 에이전트, training: 학습 수집.
const (
	botSearch   = "search"
	botUser     = "user"
	botTraining = "training"
	botOther    = "other"
)

var botSigs = []struct{ sub, name, kind string }{
	{"googlebot", "Googlebot", botSearch},
	{"bingbot", "Bingbot", botSearch},
	{"yeti", "Yeti(네이버)", botSearch},
	{"daumoa", "Daumoa(다음)", botSearch},
	{"oai-searchbot", "OAI-SearchBot", botSearch},
	{"perplexitybot", "PerplexityBot", botSearch},
	{"claude-searchbot", "Claude-SearchBot", botSearch},
	{"duckduckbot", "DuckDuckBot", botSearch},
	{"chatgpt-user", "ChatGPT-User", botUser},
	{"perplexity-user", "Perplexity-User", botUser},
	{"claude-user", "Claude-User", botUser},
	{"gptbot", "GPTBot", botTraining},
	{"claudebot", "ClaudeBot", botTraining},
	{"ccbot", "CCBot", botTraining},
	{"bytespider", "Bytespider", botTraining},
	{"google-extended", "Google-Extended", botTraining},
	{"applebot", "Applebot", botOther},
}

// classifyBot 은 User-Agent 로 봇 여부를 판별한다.
func classifyBot(ua string) (name, kind string, ok bool) {
	l := strings.ToLower(ua)
	for _, b := range botSigs {
		if strings.Contains(l, b.sub) {
			return b.name, b.kind, true
		}
	}
	if strings.Contains(l, "bot") || strings.Contains(l, "crawler") || strings.Contains(l, "spider") {
		return "기타 봇", botOther, true
	}
	return "", "", false
}

type ctxKey int

const botKey ctxKey = 1

// isBot 은 trackBots 가 판정한 결과를 반환한다.
func isBot(r *http.Request) bool {
	v, _ := r.Context().Value(botKey).(bool)
	return v
}

// trackBots 는 봇 요청을 집계에 기록하고 요청 맥락에 표시한다. 봇에게는 쿠키를 주지 않는다.
func (s *Server) trackBots(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if name, kind, ok := classifyBot(r.UserAgent()); ok {
			s.DB.ExecContext(r.Context(), `INSERT INTO crawler_hits (bot_name, bot_kind, path, created_at) VALUES ($1,$2,$3,$4)`,
				name, kind, r.URL.Path, s.now())
			r = r.WithContext(context.WithValue(r.Context(), botKey, true))
		}
		next.ServeHTTP(w, r)
	})
}

// track 은 사람 방문을 세션 단위로 기록한다. 봇은 crawler_hits 에만 남기고 방문 통계에서 제외한다.
// 운영자와 테스트 트래픽은 별도 종류의 세션으로 남아 일반 사용자 통계와 섞이지 않는다.
// 쿠키: vid(익명 방문자, 1년), vs(세션, 30분 슬라이딩). IP 와 전체 User-Agent 는 저장하지 않는다.
func (s *Server) track(w http.ResponseWriter, r *http.Request, pageKind, pagePath string, recordView bool) (growth.Visit, bool) {
	if isBot(r) {
		return growth.Visit{}, false
	}
	kind := growth.KindHuman
	if c, err := r.Cookie(adminCookie); err == nil {
		if _, err := core.SessionAdmin(r.Context(), s.DB, c.Value, s.now()); err == nil {
			kind = growth.KindAdmin
		}
	}
	if isTestTraffic(r) {
		kind = growth.KindTest
	}
	var vid, vs string
	if c, err := r.Cookie("vid"); err == nil {
		vid = c.Value
	}
	if c, err := r.Cookie("vs"); err == nil {
		vs = c.Value
	}
	now := s.now()
	v, err := s.Tracker.Begin(r.Context(), growth.BeginInput{VisitorID: vid, SessionID: vs, Referer: r.Referer(), SelfHost: r.Host,
		UTMSource: r.URL.Query().Get("utm_source"), Kind: kind, Path: r.URL.Path, Now: now})
	if err != nil {
		s.log.Error("방문 기록 실패", "err", err.Error())
		return growth.Visit{}, false
	}
	if v.NewVisitor {
		s.setCookie(w, "vid", v.VisitorID, 365*24*time.Hour)
	}
	s.setCookie(w, "vs", v.SessionID, growth.SessionIdle)
	if recordView {
		if err := s.Tracker.PageView(r.Context(), v, r.URL.Path, pageKind, pagePath, now); err != nil {
			s.log.Error("조회 기록 실패", "err", err.Error())
		}
	}
	return v, true
}

// isTestTraffic 은 시험 트래픽 표시(헤더, utm_medium=test, UA)를 확인한다. 테스트 방문은 통계와 수익 실험에서 제외한다.
func isTestTraffic(r *http.Request) bool {
	return r.Header.Get("X-Test-Traffic") == "1" || r.URL.Query().Get("utm_medium") == "test" || strings.Contains(r.UserAgent(), "SearchProxyTest")
}

func (s *Server) setCookie(w http.ResponseWriter, name, val string, age time.Duration) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: val, Path: "/", MaxAge: int(age.Seconds()), HttpOnly: true, Secure: s.Cfg.CookieSecure, SameSite: http.SameSiteLaxMode})
}

// limiter 는 단순한 IP 별 시간당 요청 수 제한이다.
type limiter struct {
	mu   sync.Mutex
	hits map[string][]time.Time
}

func newLimiter() *limiter { return &limiter{hits: map[string][]time.Time{}} }

// allow 는 window 안에서 key 의 요청이 max 를 넘지 않으면 true 를 반환하고 기록한다.
func (l *limiter) allow(key string, max int, window time.Duration, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cut := now.Add(-window)
	kept := l.hits[key][:0]
	for _, t := range l.hits[key] {
		if t.After(cut) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= max {
		l.hits[key] = kept
		return false
	}
	l.hits[key] = append(kept, now)
	if len(l.hits) > 10000 {
		l.hits = map[string][]time.Time{key: l.hits[key]}
	}
	return true
}
