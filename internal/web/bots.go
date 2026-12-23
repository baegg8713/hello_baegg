package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"searchproxy/internal/core"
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

var aiHosts = []string{"chatgpt.com", "chat.openai.com", "perplexity.ai", "gemini.google.com", "claude.ai", "copilot.microsoft.com", "you.com", "poe.com"}
var searchHosts = []string{"google.", "bing.com", "naver.com", "daum.net", "duckduckgo.com", "yahoo.", "search.brave.com"}

// classifySource 는 Referer 로 최초 유입 경로를 분류한다. 알 수 없으면 unknown.
func classifySource(referer string, selfHost string) string {
	if referer == "" {
		return "direct"
	}
	u, err := url.Parse(referer)
	if err != nil || u.Host == "" {
		return "unknown"
	}
	h := strings.ToLower(u.Hostname())
	if h == selfHost {
		return "internal"
	}
	for _, a := range aiHosts {
		if h == a || strings.HasSuffix(h, "."+a) {
			return "ai"
		}
	}
	for _, a := range searchHosts {
		if strings.Contains(h, a) {
			return "search"
		}
	}
	return "other"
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

// visitor 는 사람 방문자의 익명 식별자와 최초 유입 경로를 쿠키로 유지한다.
// 새 방문(세션 쿠키 없음)이면 visits 에 기록한다. 봇과 운영자 요청은 기록하지 않는다.
func (s *Server) visitor(w http.ResponseWriter, r *http.Request, record bool) (id, source string) {
	if isBot(r) {
		return "", "bot"
	}
	if c, err := r.Cookie(adminCookie); err == nil {
		if _, err := core.SessionAdmin(r.Context(), s.DB, c.Value, s.now()); err == nil {
			return "", "admin"
		}
	}
	vid, _ := r.Cookie("vid")
	fs, _ := r.Cookie("fs")
	if vid == nil || len(vid.Value) != 32 {
		b := make([]byte, 16)
		rand.Read(b)
		id = hex.EncodeToString(b)
		source = classifySource(r.Referer(), r.Host)
		if source == "internal" {
			source = "unknown"
		}
		if q := r.URL.Query().Get("utm_source"); q != "" && source == "direct" {
			source = "other"
		}
		s.setCookie(w, "vid", id, 365*24*time.Hour)
		s.setCookie(w, "fs", source, 365*24*time.Hour)
	} else {
		id = vid.Value
		source = "unknown"
		if fs != nil {
			source = fs.Value
		}
	}
	if record {
		if _, err := r.Cookie("vs"); err != nil {
			s.setCookie(w, "vs", "1", 30*time.Minute)
			s.DB.ExecContext(r.Context(), `INSERT INTO visits (visitor_id, first_source, page_path, created_at) VALUES ($1,$2,$3,$4)`,
				id, source, r.URL.Path, s.now())
		}
	}
	return id, source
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
