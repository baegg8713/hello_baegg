package web

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"strings"
	"time"

	"searchproxy/internal/core"
	"searchproxy/internal/growth"
	"searchproxy/internal/pages"
)

// robots.txt. 검색용·사용자 요청용 봇은 허용하고, 학습용 봇은 원천 조건이 확정될 때까지 막는다.
// 운영자, API, 판매처 이동 경로는 모든 봇에서 제외한다.
func (s *Server) robots(w http.ResponseWriter, r *http.Request) {
	var b strings.Builder
	for _, bot := range botSigs {
		if bot.kind == botTraining {
			fmt.Fprintf(&b, "User-agent: %s\nDisallow: /\n\n", robotsToken(bot.sub))
		}
	}
	b.WriteString("User-agent: *\nDisallow: /admin\nDisallow: /api/\nDisallow: /go/\n\n")
	if s.Cfg.BaseURL != "" {
		fmt.Fprintf(&b, "Sitemap: %s/sitemap.xml\n", s.Cfg.BaseURL)
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	fmt.Fprint(w, b.String())
}

func robotsToken(sub string) string {
	switch sub {
	case "gptbot":
		return "GPTBot"
	case "claudebot":
		return "ClaudeBot"
	case "ccbot":
		return "CCBot"
	case "bytespider":
		return "Bytespider"
	case "google-extended":
		return "Google-Extended"
	}
	return sub
}

type urlEntry struct {
	Loc     string `xml:"loc"`
	Lastmod string `xml:"lastmod,omitempty"`
}

type urlSet struct {
	XMLName xml.Name   `xml:"http://www.sitemaps.org/schemas/sitemap/0.9 urlset"`
	URLs    []urlEntry `xml:"url"`
}

func (s *Server) sitemap(w http.ResponseWriter, r *http.Request) {
	ps, err := pages.ListPages(r.Context(), s.DB, true)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	var latest time.Time
	set := urlSet{}
	cats := map[string]time.Time{}
	var order []string
	for _, p := range ps {
		set.URLs = append(set.URLs, urlEntry{s.absURL("/compare/" + p.Path), p.Lastmod.UTC().Format("2006-01-02")})
		if p.Lastmod.After(latest) {
			latest = p.Lastmod
		}
		if _, ok := cats[p.CategorySlug]; !ok {
			order = append(order, p.CategorySlug)
		}
		if p.Lastmod.After(cats[p.CategorySlug]) {
			cats[p.CategorySlug] = p.Lastmod
		}
	}
	// 홈과 상품군 목록의 lastmod 는 소속 질문 중 가장 최근 변경 시각이다.
	head := []urlEntry{{Loc: s.absURL("/")}}
	if !latest.IsZero() {
		head[0].Lastmod = latest.UTC().Format("2006-01-02")
	}
	for _, c := range order {
		head = append(head, urlEntry{s.absURL("/category/" + c), cats[c].UTC().Format("2006-01-02")})
	}
	set.URLs = append(head, set.URLs...)
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	fmt.Fprint(w, xml.Header)
	enc := xml.NewEncoder(w)
	enc.Indent("", " ")
	enc.Encode(set)
}

type rssItem struct {
	Title   string `xml:"title"`
	Link    string `xml:"link"`
	GUID    string `xml:"guid"`
	PubDate string `xml:"pubDate"`
	Desc    string `xml:"description"`
}

type rssFeed struct {
	XMLName xml.Name `xml:"rss"`
	Version string   `xml:"version,attr"`
	Channel struct {
		Title string    `xml:"title"`
		Link  string    `xml:"link"`
		Desc  string    `xml:"description"`
		Items []rssItem `xml:"item"`
	} `xml:"channel"`
}

func (s *Server) rss(w http.ResponseWriter, r *http.Request) {
	ps, err := pages.ListPages(r.Context(), s.DB, true)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	var f rssFeed
	f.Version = "2.0"
	f.Channel.Title = "결제 총액 비교 갱신 소식"
	f.Channel.Link = s.absURL("/")
	f.Channel.Desc = "비교 결과가 바뀐 질문 목록"
	for _, p := range ps {
		f.Channel.Items = append(f.Channel.Items, rssItem{
			Title: p.Question, Link: s.absURL("/compare/" + p.Path),
			GUID:    fmt.Sprintf("%s#v%d", p.Path, p.Version),
			PubDate: p.Lastmod.UTC().Format(time.RFC1123Z),
			Desc:    fmt.Sprintf("결과 버전 %d, 갱신 %s", p.Version, kst(p.Lastmod)),
		})
	}
	w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	fmt.Fprint(w, xml.Header)
	xml.NewEncoder(w).Encode(f)
}

// Handlers 는 작업 실행기에 등록할 처리기 모음이다.
func (s *Server) Handlers() map[string]core.Handler {
	return map[string]core.Handler{
		// 판매 조건 변경 뒤 공개 결과를 다시 계산하고 실제 변경이 있을 때만 버전을 올린다.
		"page.refresh": func(ctx context.Context, _ json.RawMessage) error {
			_, err := s.Engine.Refresh(ctx, s.DB, s.now())
			s.cache.Invalidate()
			return err
		},
		// 색인 알림. 전송에 실패하면 오류를 반환해 같은 작업이 재시도된다.
		"indexnow": func(ctx context.Context, payload json.RawMessage) error {
			var p struct {
				Path string `json:"path"`
			}
			if err := json.Unmarshal(payload, &p); err != nil {
				return err
			}
			if s.Cfg.IndexNowSend == nil || s.Cfg.IndexNowKey == "" {
				return nil
			}
			return s.Cfg.IndexNowSend(ctx, []string{s.absURL("/compare/" + p.Path)})
		},
	}
}

// RunJobs 는 실행 시각이 된 작업을 처리한다. 주기적으로 호출한다.
func (s *Server) RunJobs(ctx context.Context) (int, error) {
	return core.RunDue(ctx, s.DB, s.now(), s.Handlers())
}

// RefreshPages 는 공개 질문의 결과를 다시 계산해 바뀐 것이 있으면 캐시를 비운다.
func (s *Server) RefreshPages(ctx context.Context) error {
	changed, err := s.Engine.Refresh(ctx, s.DB, s.now())
	if len(changed) > 0 {
		s.cache.Invalidate()
	}
	return err
}

// Maintain 은 주기 작업이다: 요청·캐시 지표를 DB 에 반영하고, 하루에 한 번 보관 기간이 지난 방문 기록을 정리한다.
func (s *Server) Maintain(ctx context.Context) error {
	var firstErr error
	if err := s.Metrics.Flush(ctx, s.DB); err != nil {
		firstErr = err
	}
	s.mu.Lock()
	due := s.now().Sub(s.lastPurge) >= 24*time.Hour
	if due {
		s.lastPurge = s.now()
	}
	s.mu.Unlock()
	if due {
		ret := s.Cfg.Retention
		if ret <= 0 {
			ret = growth.DefaultRetention
		}
		if _, err := growth.Purge(ctx, s.DB, s.now(), ret); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
