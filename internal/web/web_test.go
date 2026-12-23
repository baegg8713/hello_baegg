package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jmoiron/sqlx"

	"searchproxy/internal/core"
	"searchproxy/internal/seed"
)

type env struct {
	t   *testing.T
	db  *sqlx.DB
	srv *Server
	h   http.Handler
	ids seed.IDs
	now time.Time
}

func (e *env) clock() time.Time { return e.now }

func newEnv(t *testing.T) *env {
	t.Helper()
	db := core.NewTestDB(t)
	e := &env{t: t, db: db, now: time.Date(2026, 12, 23, 3, 0, 0, 0, time.UTC)}
	ids, err := seed.Run(context.Background(), db, e.now)
	if err != nil {
		t.Fatal(err)
	}
	e.ids = ids
	if err := core.CreateAdmin(context.Background(), db, "ops", "correct-horse-battery", true); err != nil {
		t.Fatal(err)
	}
	if err := core.CreateAdmin(context.Background(), db, "viewer", "viewer-password-1", false); err != nil {
		t.Fatal(err)
	}
	srv, err := New(db, Config{BaseURL: "https://example.test", Now: e.clock})
	if err != nil {
		t.Fatal(err)
	}
	e.srv, e.h = srv, srv.Handler()
	return e
}

type resp struct {
	*httptest.ResponseRecorder
}

func (r resp) Body_() string { return r.Body.String() }

func (e *env) do(method, target string, body string, hdr map[string]string, cookies ...*http.Cookie) resp {
	e.t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.RemoteAddr = "203.0.113.9:4000"
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	for _, c := range cookies {
		if c != nil {
			req.AddCookie(c)
		}
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return resp{rec}
}

func (e *env) get(target string, cookies ...*http.Cookie) resp {
	return e.do("GET", target, "", map[string]string{"User-Agent": "Mozilla/5.0 test"}, cookies...)
}

// login 은 운영자로 로그인해 세션 쿠키와 CSRF 토큰을 돌려준다.
func (e *env) login(user, pass string) (*http.Cookie, string) {
	e.t.Helper()
	r := e.do("POST", "/admin/login", url.Values{"username": {user}, "password": {pass}}.Encode(),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if r.Code != http.StatusSeeOther {
		e.t.Fatalf("로그인 실패 %d: %s", r.Code, r.Body.String())
	}
	var ck *http.Cookie
	for _, c := range r.Result().Cookies() {
		if c.Name == adminCookie {
			ck = c
		}
	}
	if ck == nil {
		e.t.Fatal("세션 쿠키 없음")
	}
	page := e.get("/admin", ck)
	m := regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindStringSubmatch(page.Body.String())
	if m == nil {
		e.t.Fatalf("CSRF 토큰 없음: %s", page.Body.String())
	}
	return ck, m[1]
}

func (e *env) apiVerify(ck *http.Cookie, csrf string, offerID int64, body string) resp {
	return e.do("POST", "/api/admin/offers/"+strconv.FormatInt(offerID, 10)+"/verify", body,
		map[string]string{"Content-Type": "application/json", "X-CSRF-Token": csrf}, ck)
}

var captionRe = regexp.MustCompile(`(\d+)위 · 결제 총액 ([\d,]+)원`)

// ranking 은 HTML 순위표에서 (순위별 총액, 순위별 첫 판매처)를 뽑는다.
func ranking(html string) (totals []string, sellers []string) {
	for _, m := range captionRe.FindAllStringSubmatch(html, -1) {
		totals = append(totals, m[2])
	}
	rowRe := regexp.MustCompile(`<table class="rank">[\s\S]*?<th scope="row" data-label="판매처">([^<]+)<`)
	for _, m := range rowRe.FindAllStringSubmatch(html, -1) {
		sellers = append(sellers, m[1])
	}
	return
}

const delivered = "/compare/water/delivered-price"

// 기획 1절 시연 시나리오: 20L→24L 로 바꾸면 1위가 A→B, B 품절 처리 후 같은 주소에서 A 가 1위,
// 이전 화면의 B 구매 버튼은 품절된 상품으로 보내지 않는다.
func TestFirstDemoScenario(t *testing.T) {
	e := newEnv(t)

	r20 := e.get(delivered + "?min_l=20")
	if r20.Code != 200 {
		t.Fatalf("status %d", r20.Code)
	}
	totals, sellers := ranking(r20.Body.String())
	if sellers[0] != "가상몰 A" || totals[0] != "13,000" {
		t.Fatalf("20L: sellers=%v totals=%v", sellers, totals)
	}

	r24 := e.get(delivered + "?min_l=24")
	totals, sellers = ranking(r24.Body.String())
	if sellers[0] != "가상몰 B" || totals[0] != "14,400" {
		t.Fatalf("24L: sellers=%v totals=%v", sellers, totals)
	}
	oldPage := r24.Body.String()
	goB := "/go/" + strconv.FormatInt(e.ids.OfferB, 10)
	if !strings.Contains(oldPage, goB+"?from=") {
		t.Fatalf("B 구매 링크가 없음")
	}
	// 판매 중에는 등록된 판매처 주소로 이동하고 클릭이 기록된다.
	g := e.get(goB + "?from=water/delivered-price")
	if g.Code != http.StatusFound || g.Header().Get("Location") != "https://shop-b.example.test/water24" {
		t.Fatalf("이동 %d %s", g.Code, g.Header().Get("Location"))
	}
	var clicks int
	e.db.Get(&clicks, `SELECT count(*) FROM outbound_clicks WHERE offer_id = $1 AND page_path = 'water/delivered-price'`, e.ids.OfferB)
	if clicks != 1 {
		t.Fatalf("클릭 기록 %d", clicks)
	}

	ck, csrf := e.login("ops", "correct-horse-battery")
	if v := e.apiVerify(ck, csrf, e.ids.OfferB, `{"status":"sold_out","note":"품절"}`); v.Code != 200 {
		t.Fatalf("verify %d %s", v.Code, v.Body.String())
	}

	after := e.get(delivered + "?min_l=24")
	totals, sellers = ranking(after.Body.String())
	if sellers[0] != "가상몰 A" || totals[0] != "23,000" {
		t.Fatalf("B 품절 후 24L: sellers=%v totals=%v", sellers, totals)
	}
	if !strings.Contains(after.Body.String(), "품절") {
		t.Fatal("제외 사유에 품절이 있어야 함")
	}
	if strings.Contains(after.Body.String(), goB) {
		t.Fatal("품절된 B 의 구매 링크가 남아 있음")
	}
	// 이전 화면의 구매 버튼
	g = e.get(goB + "?from=water/delivered-price")
	if g.Code != http.StatusGone || g.Header().Get("Location") != "" {
		t.Fatalf("품절 이동 %d %q", g.Code, g.Header().Get("Location"))
	}
	if !strings.Contains(g.Body.String(), "/compare/water/delivered-price") {
		t.Fatal("재비교 링크가 있어야 함")
	}
	e.db.Get(&clicks, `SELECT count(*) FROM outbound_clicks WHERE offer_id = $1`, e.ids.OfferB)
	if clicks != 1 {
		t.Fatalf("품절 이동은 클릭으로 기록하지 않음: %d", clicks)
	}
}

func TestJSOffResultsAreURLs(t *testing.T) {
	e := newEnv(t)
	for _, q := range []string{"?min_l=20", "?min_l=24"} {
		html := e.get(delivered + q).Body.String()
		if !strings.Contains(html, `<form method="get" action="/compare/water/delivered-price"`) {
			t.Fatal("GET 폼이어야 함")
		}
		if strings.Contains(html, "<script src") {
			t.Fatal("JS 의존 금지")
		}
	}
}

func TestSectionOrder(t *testing.T) {
	e := newEnv(t)
	html := e.get(delivered).Body.String()
	order := []string{"<h1>", "제휴 수수료를 받지 않으며", "결론", "<h2 id=\"f-h\">조건", "순위표", "계산 근거와 제외 사유"}
	last := -1
	for _, s := range order {
		i := strings.Index(html, s)
		if i < 0 || i < last {
			t.Fatalf("%q 위치 오류 (%d <= %d)", s, i, last)
		}
		last = i
	}
	if !strings.Contains(html, `<link rel="canonical" href="https://example.test/compare/water/delivered-price">`) {
		t.Fatal("canonical 은 기본 질문 주소")
	}
	if c := e.get(delivered + "?min_l=24").Body.String(); !strings.Contains(c, `href="https://example.test/compare/water/delivered-price"`) {
		t.Fatal("조건 주소의 canonical 은 기본 주소")
	}
}

func TestBadInput(t *testing.T) {
	e := newEnv(t)
	for _, q := range []string{"?min_l=abc", "?min_l=-3", "?min_l=0", "?min_l=99999", "?max_won=0", "?max_won=x"} {
		r := e.get(delivered + q)
		if r.Code != 400 || !strings.Contains(r.Body.String(), "값을 고쳐") {
			t.Fatalf("%s → %d", q, r.Code)
		}
	}
	if r := e.get("/compare/water/nothing"); r.Code != 404 {
		t.Fatalf("없는 질문 %d", r.Code)
	}
	// 비공개 질문은 존재 여부도 노출하지 않는다.
	if r := e.get("/compare/washer/stacking"); r.Code != 404 {
		t.Fatalf("비공개 질문 %d", r.Code)
	}
	// 정상 조건에 결과가 없으면 200 과 제외 이유
	r := e.get(delivered + "?min_l=24&max_won=100")
	if r.Code != 200 || !strings.Contains(r.Body.String(), "예산 초과") || !strings.Contains(r.Body.String(), "결과가 없습니다") {
		t.Fatalf("결과 없음 %d", r.Code)
	}
}

func TestRevokedDataIsNotPublic(t *testing.T) {
	e := newEnv(t)
	var lic int64
	e.db.Get(&lic, `INSERT INTO source_licenses (name, allow_store, allow_republish, allow_rerank, allow_ads, ttl_seconds, attribution, revoked_at)
		VALUES ('철회됨', true, true, true, true, 86400, '철회 출처', now()) RETURNING id`)
	e.db.MustExec(`UPDATE offers SET source_license_id = $1 WHERE id = $2`, lic, e.ids.OfferB)
	e.srv.InvalidateCache()
	html := e.get(delivered + "?min_l=24").Body.String()
	for _, secret := range []string{"가상몰 B", "14,400", "철회 출처", "water24", "/go/" + strconv.FormatInt(e.ids.OfferB, 10)} {
		if strings.Contains(html, secret) {
			t.Fatalf("철회된 데이터 %q 가 HTML 에 남음", secret)
		}
	}
	if !strings.Contains(html, "가상몰 A") {
		t.Fatal("A 는 남아야 함")
	}
	if g := e.get("/go/" + strconv.FormatInt(e.ids.OfferB, 10)); g.Code != http.StatusGone {
		t.Fatalf("철회 데이터 이동 %d", g.Code)
	}
	// 구조화 데이터와 sitemap, RSS 에도 없다.
	if strings.Contains(html, "14400") {
		t.Fatal("JSON-LD 에 가격 남음")
	}
}

func TestCacheNeverServesExpiredPrices(t *testing.T) {
	e := newEnv(t)
	first := e.get(delivered)
	if cc := first.Header().Get("Cache-Control"); !strings.Contains(cc, "max-age=") {
		t.Fatalf("Cache-Control=%q", cc)
	}
	m := regexp.MustCompile(`max-age=(\d+)`).FindStringSubmatch(first.Header().Get("Cache-Control"))
	if age, _ := strconv.Atoi(m[1]); age > 300 {
		t.Fatalf("캐시 수명 %d 초 > 5분", age)
	}
	// 6분 뒤에는 5분 캐시가 만료되어 다시 계산하지만 아직 유효하다.
	e.now = e.now.Add(6 * time.Minute)
	if h := e.get(delivered).Body.String(); !strings.Contains(h, "가상몰 A") {
		t.Fatal("유효 기간 안에는 결과가 있어야 함")
	}
	// 가격 확인 유효 시간(12시간) 이 지나면 캐시를 거쳐도 가격이 사라진다.
	e.now = e.now.Add(12 * time.Hour)
	h := e.get(delivered).Body.String()
	if strings.Contains(h, "13,000") || !strings.Contains(h, "확인 유효 시간 경과") {
		t.Fatalf("만료된 가격이 남음")
	}
	if g := e.get("/go/" + strconv.FormatInt(e.ids.OfferA, 10)); g.Code != http.StatusGone {
		t.Fatalf("만료 가격 이동 %d", g.Code)
	}
}

func TestCacheTTLLimitedByNextExpiry(t *testing.T) {
	e := newEnv(t)
	// 확인 시각을 11시간 59분 전으로 당겨 만료까지 1분만 남긴다.
	e.db.MustExec(`UPDATE offers SET verified_at = $1`, e.now.Add(-12*time.Hour+time.Minute))
	e.srv.InvalidateCache()
	r := e.get(delivered)
	m := regexp.MustCompile(`max-age=(\d+)`).FindStringSubmatch(r.Header().Get("Cache-Control"))
	if m == nil {
		t.Fatalf("Cache-Control=%q", r.Header().Get("Cache-Control"))
	}
	if age, _ := strconv.Atoi(m[1]); age > 60 {
		t.Fatalf("다음 만료까지 60초인데 캐시 수명 %d", age)
	}
}

func TestAdminProtection(t *testing.T) {
	e := newEnv(t)
	body := `{"status":"sold_out"}`
	id := e.ids.OfferA
	if r := e.apiVerify(nil, "x", id, body); r.Code != 401 {
		t.Fatalf("미로그인 %d", r.Code)
	}
	if r := e.get("/admin"); r.Code != http.StatusSeeOther {
		t.Fatalf("미로그인 화면 %d", r.Code)
	}
	ck, csrf := e.login("ops", "correct-horse-battery")
	if r := e.apiVerify(ck, "wrong", id, body); r.Code != 403 {
		t.Fatalf("CSRF 없음 %d", r.Code)
	}
	vck, vcsrf := e.login("viewer", "viewer-password-1")
	if r := e.apiVerify(vck, vcsrf, id, body); r.Code != 403 {
		t.Fatalf("읽기 전용 %d", r.Code)
	}
	var st string
	e.db.Get(&st, `SELECT status FROM offers WHERE id = $1`, id)
	if st != "active" {
		t.Fatalf("거부된 요청이 저장됨: %s", st)
	}
	bad := e.do("POST", "/admin/login", url.Values{"username": {"ops"}, "password": {"nope"}}.Encode(), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if bad.Code != 401 {
		t.Fatalf("잘못된 비밀번호 %d", bad.Code)
	}
	if r := e.apiVerify(ck, csrf, id, body); r.Code != 200 {
		t.Fatalf("정상 요청 %d", r.Code)
	}
}

func TestVerifyIsAtomicAndAudited(t *testing.T) {
	e := newEnv(t)
	ck, csrf := e.login("ops", "correct-horse-battery")
	id := e.ids.OfferA

	if r := e.apiVerify(ck, csrf, id, `{"price":-5}`); r.Code != 400 {
		t.Fatalf("음수 가격 %d", r.Code)
	}
	if r := e.apiVerify(ck, csrf, id, `{"price":9000,"status":"bogus"}`); r.Code != 400 {
		t.Fatalf("잘못된 상태 %d", r.Code)
	}
	var price int64
	var n int
	e.db.Get(&price, `SELECT price FROM offers WHERE id=$1`, id)
	e.db.Get(&n, `SELECT count(*) FROM audit_logs WHERE entity='offer'`)
	if price != 10000 || n != 0 {
		t.Fatalf("실패 요청이 일부 저장됨: price=%d audit=%d", price, n)
	}

	e.now = e.now.Add(time.Hour)
	if r := e.apiVerify(ck, csrf, id, `{"price":9000,"stock":5,"note":"가격 인하"}`); r.Code != 200 {
		t.Fatalf("정상 %d %s", r.Code, r.Body.String())
	}
	var a struct {
		AdminID int64           `db:"admin_id"`
		Before  json.RawMessage `db:"before"`
		After   json.RawMessage `db:"after"`
	}
	if err := e.db.Get(&a, `SELECT admin_id, before, after FROM audit_logs WHERE entity='offer' AND entity_id=$1`, id); err != nil {
		t.Fatal(err)
	}
	var b, af map[string]any
	json.Unmarshal(a.Before, &b)
	json.Unmarshal(a.After, &af)
	if b["price"].(float64) != 10000 || af["price"].(float64) != 9000 || a.AdminID == 0 {
		t.Fatalf("감사 로그 %s → %s", a.Before, a.After)
	}
	var obs int
	e.db.Get(&obs, `SELECT count(*) FROM offer_observations WHERE offer_id=$1 AND note='가격 인하'`, id)
	if obs != 1 {
		t.Fatal("확인 이력이 없음")
	}
	// 새 가격이 같은 주소에 바로 반영된다.
	totals, _ := ranking(e.get(delivered + "?min_l=20").Body.String())
	if totals[0] != "12,000" {
		t.Fatalf("반영 안 됨 %v", totals)
	}
}

func TestVersionAndLastmodChangeOnlyWithResult(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if _, err := e.srv.RunJobs(ctx); err != nil {
		t.Fatal(err)
	}
	e.srv.RefreshPages(ctx)
	var v0 int
	var lm0 time.Time
	e.db.QueryRow(`SELECT version, lastmod FROM compare_pages WHERE id=$1`, e.ids.PageDelivered).Scan(&v0, &lm0)

	ck, csrf := e.login("ops", "correct-horse-battery")
	e.now = e.now.Add(time.Hour)
	// 같은 값으로 재확인: 확인 시각만 바뀌고 결과는 같다.
	e.apiVerify(ck, csrf, e.ids.OfferA, `{"price":10000}`)
	var v1 int
	var lm1 time.Time
	e.db.QueryRow(`SELECT version, lastmod FROM compare_pages WHERE id=$1`, e.ids.PageDelivered).Scan(&v1, &lm1)
	if v1 != v0 || !lm1.Equal(lm0) {
		t.Fatalf("결과가 같은데 버전/lastmod 변경: %d→%d %v→%v", v0, v1, lm0, lm1)
	}
	e.now = e.now.Add(time.Hour)
	e.apiVerify(ck, csrf, e.ids.OfferB, `{"status":"sold_out"}`)
	var v2 int
	var lm2 time.Time
	e.db.QueryRow(`SELECT version, lastmod FROM compare_pages WHERE id=$1`, e.ids.PageDelivered).Scan(&v2, &lm2)
	if v2 != v1+1 || !lm2.Equal(e.now) {
		t.Fatalf("결과가 바뀌면 갱신: %d→%d lastmod=%v", v1, v2, lm2)
	}
	var n int
	e.db.Get(&n, `SELECT count(*) FROM jobs WHERE kind='indexnow' AND done_at IS NULL AND payload->>'path'='water/delivered-price'`)
	if n == 0 {
		t.Fatal("IndexNow 작업이 저장되어야 함")
	}
}

func TestIndexNowRetries(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	calls := 0
	e.srv.Cfg.IndexNowKey = "abc123"
	e.srv.Cfg.IndexNowSend = func(_ context.Context, urls []string) error {
		calls++
		if calls == 1 {
			return context.DeadlineExceeded
		}
		return nil
	}
	core.Enqueue(ctx, e.db, "indexnow", map[string]string{"path": "water/delivered-price"}, e.now)
	e.srv.RunJobs(ctx)
	var attempts int
	var last *string
	e.db.QueryRow(`SELECT attempts, last_error FROM jobs WHERE kind='indexnow'`).Scan(&attempts, &last)
	if attempts != 1 || last == nil {
		t.Fatalf("실패가 저장되어야 함: %d %v", attempts, last)
	}
	e.now = e.now.Add(2 * time.Minute)
	e.srv.RunJobs(ctx)
	var done bool
	e.db.Get(&done, `SELECT done_at IS NOT NULL FROM jobs WHERE kind='indexnow'`)
	if !done || calls != 2 {
		t.Fatalf("재시도 후 완료: done=%v calls=%d", done, calls)
	}
}

func TestGoRejectsForeignDomain(t *testing.T) {
	e := newEnv(t)
	e.db.MustExec(`UPDATE offers SET url = 'https://evil.example.org/x' WHERE id = $1`, e.ids.OfferA)
	g := e.get("/go/" + strconv.FormatInt(e.ids.OfferA, 10))
	if g.Code != http.StatusGone || g.Header().Get("Location") != "" {
		t.Fatalf("%d %q", g.Code, g.Header().Get("Location"))
	}
	e.db.MustExec(`UPDATE offers SET url = 'http://shop-a.example.test/x' WHERE id = $1`, e.ids.OfferA)
	if g := e.get("/go/" + strconv.FormatInt(e.ids.OfferA, 10)); g.Code != http.StatusGone {
		t.Fatalf("http 주소 %d", g.Code)
	}
}

func TestBotsAreNotCountedAsVisitors(t *testing.T) {
	e := newEnv(t)
	e.do("GET", delivered, "", map[string]string{"User-Agent": "Mozilla/5.0 (compatible; GPTBot/1.0)"})
	e.do("GET", "/go/"+strconv.FormatInt(e.ids.OfferA, 10), "", map[string]string{"User-Agent": "Googlebot/2.1"})
	var hits, visits, clicks int
	e.db.Get(&hits, `SELECT count(*) FROM crawler_hits`)
	e.db.Get(&visits, `SELECT count(*) FROM visits`)
	e.db.Get(&clicks, `SELECT count(*) FROM outbound_clicks`)
	if hits != 2 || visits != 0 || clicks != 0 {
		t.Fatalf("hits=%d visits=%d clicks=%d", hits, visits, clicks)
	}
	// 사람 방문: 최초 유입 경로(AI)를 쿠키에 고정하고 이동 기록과 연결한다.
	r := e.do("GET", delivered, "", map[string]string{"User-Agent": "Mozilla/5.0", "Referer": "https://chatgpt.com/"})
	var vid, fs *http.Cookie
	for _, c := range r.Result().Cookies() {
		switch c.Name {
		case "vid":
			vid = c
		case "fs":
			fs = c
		}
	}
	if vid == nil || fs == nil || fs.Value != "ai" {
		t.Fatalf("쿠키 %v %v", vid, fs)
	}
	e.do("GET", "/go/"+strconv.FormatInt(e.ids.OfferA, 10)+"?from=water/delivered-price", "", map[string]string{"User-Agent": "Mozilla/5.0", "Referer": "https://example.test/"}, vid, fs)
	var src string
	e.db.Get(&src, `SELECT first_source FROM outbound_clicks WHERE visitor_id = $1`, vid.Value)
	if src != "ai" {
		t.Fatalf("이동 기록의 최초 유입=%q", src)
	}
}

func TestPriceReports(t *testing.T) {
	e := newEnv(t)
	post := func() resp {
		return e.do("POST", "/api/price-reports", `{"offer_id":`+strconv.FormatInt(e.ids.OfferA, 10)+`,"message":"가격이 다릅니다"}`,
			map[string]string{"Content-Type": "application/json", "User-Agent": "Mozilla/5.0"})
	}
	if r := post(); r.Code != http.StatusAccepted {
		t.Fatalf("접수 %d %s", r.Code, r.Body.String())
	}
	if r := post(); r.Code != 200 || !strings.Contains(r.Body.String(), "duplicate") {
		t.Fatalf("중복 %d %s", r.Code, r.Body.String())
	}
	if r := e.do("POST", "/api/price-reports", `{"offer_id":99999}`, map[string]string{"Content-Type": "application/json"}); r.Code != 404 {
		t.Fatalf("없는 조건 %d", r.Code)
	}
	var n int
	e.db.Get(&n, `SELECT count(*) FROM price_reports WHERE status='open'`)
	if n != 1 {
		t.Fatalf("신고 %d", n)
	}
	// 빈도 제한
	var limited bool
	for i := 0; i < 15; i++ {
		r := e.do("POST", "/api/price-reports", `{"offer_id":`+strconv.FormatInt(e.ids.OfferB, 10)+`}`, map[string]string{"Content-Type": "application/json", "User-Agent": "ua" + strconv.Itoa(i)})
		if r.Code == http.StatusTooManyRequests {
			limited = true
		}
	}
	if !limited {
		t.Fatal("요청 빈도 제한이 동작해야 함")
	}
}
