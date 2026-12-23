package web

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"searchproxy/internal/growth"
)

func (e *env) human(ref string, cookies ...*http.Cookie) resp {
	h := map[string]string{"User-Agent": "Mozilla/5.0"}
	if ref != "" {
		h["Referer"] = ref
	}
	return e.do("GET", delivered, "", h, cookies...)
}

func cookiesOf(r resp) []*http.Cookie { return r.Result().Cookies() }

func cookieNamed(cs []*http.Cookie, name string) *http.Cookie {
	for _, c := range cs {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func TestSessionsAndSourceSeparation(t *testing.T) {
	e := newEnv(t)
	// 봇: 크롤러 기록만 남고 세션·클릭은 없다.
	e.do("GET", delivered, "", map[string]string{"User-Agent": "Mozilla/5.0 (compatible; GPTBot/1.0)"})
	e.do("GET", "/go/"+s(e.ids.OfferA), "", map[string]string{"User-Agent": "Googlebot/2.1"})
	var hits, sessions, clicks int
	e.db.Get(&hits, `SELECT count(*) FROM crawler_hits`)
	e.db.Get(&sessions, `SELECT count(*) FROM visit_sessions`)
	e.db.Get(&clicks, `SELECT count(*) FROM outbound_clicks`)
	if hits != 2 || sessions != 0 || clicks != 0 {
		t.Fatalf("봇: hits=%d sessions=%d clicks=%d", hits, sessions, clicks)
	}

	// AI 유입 사람 방문: 방문자·세션 쿠키, 최초 유입과 이번 유입 모두 ai
	r := e.human("https://chatgpt.com/")
	vid, vs := cookieNamed(cookiesOf(r), "vid"), cookieNamed(cookiesOf(r), "vs")
	if vid == nil || vs == nil {
		t.Fatal("쿠키 없음")
	}
	var first, src string
	e.db.Get(&first, `SELECT first_source FROM visitors WHERE id=$1`, vid.Value)
	e.db.Get(&src, `SELECT source FROM visit_sessions WHERE id=$1`, vs.Value)
	if first != "ai" || src != "ai" {
		t.Fatalf("유입 first=%s session=%s", first, src)
	}
	// 같은 세션에서 홈 → 비교 페이지로 이동해도 각 페이지 조회가 분석되고 세션은 그대로다.
	e.do("GET", "/", "", map[string]string{"User-Agent": "Mozilla/5.0", "Referer": "https://example.test/"}, vid, vs)
	e.do("GET", delivered+"?min_l=24", "", map[string]string{"User-Agent": "Mozilla/5.0", "Referer": "https://example.test/"}, vid, vs)
	var views, sess int
	e.db.Get(&views, `SELECT count(*) FROM page_views WHERE session_id=$1`, vs.Value)
	e.db.Get(&sess, `SELECT count(*) FROM visit_sessions WHERE visitor_id=$1`, vid.Value)
	if views != 3 || sess != 1 {
		t.Fatalf("조회 %d 세션 %d", views, sess)
	}
	var kinds []string
	e.db.Select(&kinds, `SELECT page_kind FROM page_views WHERE session_id=$1 ORDER BY id`, vs.Value)
	if strings.Join(kinds, ",") != "compare,home,compare" {
		t.Fatalf("페이지 종류 %v", kinds)
	}
	// 비교 조건 변경(기본값이 아닌 조건)만 이벤트로 남는다.
	var ev []string
	e.db.Select(&ev, `SELECT params::text FROM comparison_events WHERE session_id=$1`, vs.Value)
	if len(ev) != 1 || !strings.Contains(ev[0], `"min_l": "24"`) {
		t.Fatalf("조건 변경 이벤트 %v", ev)
	}
	// 구매 링크 클릭: 세션·이번 유입·최초 유입·수량이 연결된다.
	e.do("GET", "/go/"+s(e.ids.OfferA)+"?from=water/delivered-price&min_l=24&q=2", "", map[string]string{"User-Agent": "Mozilla/5.0", "Referer": "https://example.test/compare/water/delivered-price"}, vid, vs)
	var c struct {
		Session, VisitSource, FirstSource string
		Units                             int
	}
	e.db.QueryRow(`SELECT session_id, visit_source, first_source, units FROM outbound_clicks`).Scan(&c.Session, &c.VisitSource, &c.FirstSource, &c.Units)
	if c.Session != vs.Value || c.VisitSource != "ai" || c.FirstSource != "ai" || c.Units != 2 {
		t.Fatalf("클릭 %+v", c)
	}

	// 같은 방문자가 30분 뒤 검색으로 다시 오면 새 세션: 이번 유입은 search, 최초 유입은 ai 그대로
	e.now = e.now.Add(31 * time.Minute)
	r2 := e.do("GET", delivered, "", map[string]string{"User-Agent": "Mozilla/5.0", "Referer": "https://www.google.com/"}, vid, vs)
	vs2 := cookieNamed(cookiesOf(r2), "vs")
	if vs2 == nil || vs2.Value == vs.Value {
		t.Fatal("새 세션이어야 함")
	}
	e.db.Get(&src, `SELECT source FROM visit_sessions WHERE id=$1`, vs2.Value)
	e.db.Get(&first, `SELECT first_source FROM visitors WHERE id=$1`, vid.Value)
	if src != "search" || first != "ai" {
		t.Fatalf("재방문 유입 session=%s first=%s", src, first)
	}

	// 직접 방문(referrer 없음)과 알 수 없는 유입은 AI 로 분류하지 않는다.
	e.human("")
	e.human("::::")
	var bySource []string
	e.db.Select(&bySource, `SELECT source FROM visit_sessions WHERE kind='human' ORDER BY source`)
	if strings.Join(bySource, ",") != "ai,direct,search,unknown" {
		t.Fatalf("유입 분류 %v", bySource)
	}
}

func TestAdminAndTestTrafficAreSeparated(t *testing.T) {
	e := newEnv(t)
	ck, _ := e.login("ops", "correct-horse-battery")
	// 운영자 방문은 admin 세션이며 이동 기록(수익 통계)에 남지 않는다.
	r := e.do("GET", delivered, "", map[string]string{"User-Agent": "Mozilla/5.0"}, ck)
	vs := cookieNamed(cookiesOf(r), "vs")
	vid := cookieNamed(cookiesOf(r), "vid")
	e.do("GET", "/go/"+s(e.ids.OfferA)+"?from=water/delivered-price", "", map[string]string{"User-Agent": "Mozilla/5.0"}, ck, vs, vid)
	// 테스트 트래픽
	e.do("GET", delivered, "", map[string]string{"User-Agent": "Mozilla/5.0", "X-Test-Traffic": "1"})
	e.do("GET", delivered+"?utm_medium=test", "", map[string]string{"User-Agent": "Mozilla/5.0"})
	e.do("GET", delivered, "", map[string]string{"User-Agent": "SearchProxyTest/1.0"})
	var kinds []string
	e.db.Select(&kinds, `SELECT kind FROM visit_sessions ORDER BY kind`)
	if strings.Join(kinds, ",") != "admin,test,test,test" {
		t.Fatalf("종류 %v", kinds)
	}
	var clicks, human int
	e.db.Get(&clicks, `SELECT count(*) FROM outbound_clicks`)
	e.db.Get(&human, `SELECT count(*) FROM visit_sessions WHERE kind='human'`)
	if clicks != 0 || human != 0 {
		t.Fatalf("일반 통계에 섞임: clicks=%d human=%d", clicks, human)
	}
	d, err := e.srv.buildReport(context.Background(), 4)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range d.Rows {
		if row.VisitsSearch+row.VisitsAI+row.VisitsOther+row.Clicks != 0 {
			t.Fatalf("보고서에 운영자·테스트 방문이 섞임 %+v", row)
		}
	}
}

func TestWeeklyReport(t *testing.T) {
	e := newEnv(t)
	ck, _ := e.login("ops", "correct-horse-battery")
	r := e.human("https://www.google.com/search?q=x")
	e.do("GET", "/go/"+s(e.ids.OfferA)+"?from=water/delivered-price", "", map[string]string{"User-Agent": "Mozilla/5.0"}, cookiesOf(r)...)
	e.human("https://claude.ai/")
	e.do("GET", delivered, "", map[string]string{"User-Agent": "OAI-SearchBot/1.0"})
	e.db.MustExec(`INSERT INTO reverify_log (offer_id, admin_id, seconds, created_at) VALUES ($1, 1, 3600, $2)`, e.ids.OfferA, e.now)

	d, err := e.srv.buildReport(context.Background(), 4)
	if err != nil {
		t.Fatal(err)
	}
	var water weekCat
	for _, w := range d.Rows {
		if w.Category == "water" {
			water.VisitsSearch += w.VisitsSearch
			water.VisitsAI += w.VisitsAI
			water.Clicks += w.Clicks
			water.ClicksSearchAI += w.ClicksSearchAI
			water.Reverify += w.Reverify
			water.MaintenanceWon += w.MaintenanceWon
		}
	}
	if water.VisitsSearch != 1 || water.VisitsAI != 1 || water.Clicks != 1 || water.ClicksSearchAI != 1 || water.Reverify != 1 || water.MaintenanceWon != 15000 {
		t.Fatalf("집계 %+v", water)
	}
	total := 0
	for _, m := range d.Crawler {
		total += m["search"]
	}
	if total != 1 {
		t.Fatalf("크롤러 집계 %v", d.Crawler)
	}
	if h := e.get("/admin/report?weeks=4", ck); h.Code != 200 || !strings.Contains(h.Body.String(), "주간 보고서") {
		t.Fatal("보고서 화면")
	}
}

func TestRetentionPurgeAnonymizesButKeepsClickCounts(t *testing.T) {
	e := newEnv(t)
	r := e.human("https://chatgpt.com/")
	e.do("GET", "/go/"+s(e.ids.OfferA)+"?from=water/delivered-price", "", map[string]string{"User-Agent": "Mozilla/5.0"}, cookiesOf(r)...)
	e.do("GET", delivered, "", map[string]string{"User-Agent": "Googlebot/2.1"})
	later := e.now.Add(200 * 24 * time.Hour)
	// 새 방문(최근)은 남아야 한다.
	e.now = later
	e.human("")
	res, err := growth.Purge(context.Background(), e.db, later, growth.DefaultRetention)
	if err != nil {
		t.Fatal(err)
	}
	if res.Sessions != 1 || res.Visitors != 1 || res.Crawler != 1 || res.Clicks != 1 {
		t.Fatalf("정리 결과 %+v", res)
	}
	var sess, clicks, anon int
	e.db.Get(&sess, `SELECT count(*) FROM visit_sessions`)
	e.db.Get(&clicks, `SELECT count(*) FROM outbound_clicks`)
	e.db.Get(&anon, `SELECT count(*) FROM outbound_clicks WHERE visitor_id = '' AND session_id IS NULL`)
	if sess != 1 || clicks != 1 || anon != 1 {
		t.Fatalf("sessions=%d clicks=%d anonymized=%d", sess, clicks, anon)
	}
	// 멱등
	res2, _ := growth.Purge(context.Background(), e.db, later, growth.DefaultRetention)
	if res2.Sessions != 0 || res2.Visitors != 0 || res2.Clicks != 0 {
		t.Fatalf("두 번째 실행 %+v", res2)
	}
	// 주기 작업이 하루 한 번만 정리한다.
	if err := e.srv.Maintain(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestRequestAndCacheMetrics(t *testing.T) {
	e := newEnv(t)
	e.get(delivered)
	e.get(delivered)      // 캐시 적중
	e.get("/compare/x/y") // 404
	e.get("/api/healthz")
	if err := e.srv.Metrics.Flush(context.Background(), e.db); err != nil {
		t.Fatal(err)
	}
	var reqs, ms, errs int64
	e.db.Get(&reqs, `SELECT coalesce(sum(requests),0) FROM request_stats WHERE route = '/compare/{category}/{question}'`)
	e.db.Get(&errs, `SELECT coalesce(sum(requests),0) FROM request_stats WHERE status_class = 4`)
	e.db.Get(&ms, `SELECT coalesce(sum(total_ms),0) FROM request_stats`)
	if reqs != 3 || errs != 1 {
		t.Fatalf("요청 지표 reqs=%d errs=%d", reqs, errs)
	}
	var hits, misses int64
	e.db.Get(&hits, `SELECT coalesce(sum(hits),0) FROM cache_stats`)
	e.db.Get(&misses, `SELECT coalesce(sum(misses),0) FROM cache_stats`)
	if hits != 1 || misses != 1 {
		t.Fatalf("캐시 hits=%d misses=%d", hits, misses)
	}
	// 여러 번 Flush 해도 값이 두 번 더해지지 않는다.
	e.srv.Metrics.Flush(context.Background(), e.db)
	var again int64
	e.db.Get(&again, `SELECT coalesce(sum(requests),0) FROM request_stats WHERE route = '/compare/{category}/{question}'`)
	if again != reqs {
		t.Fatal("중복 반영")
	}
	_ = strconv.Itoa
}
