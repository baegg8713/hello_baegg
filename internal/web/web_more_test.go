package web

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestAppliancePages(t *testing.T) {
	e := newEnv(t)
	inst := e.get("/compare/washer/installed").Body.String()
	totals, sellers := ranking(inst)
	// A: 500,000 + 배송 3,000 + 설치 30,000 = 533,000, B: 520,000 + 20,000 = 540,000
	if sellers[0] != "가상몰 A" || totals[0] != "533,000" || totals[1] != "540,000" {
		t.Fatalf("설치 포함 %v %v", sellers, totals)
	}
	rep := e.get("/compare/washer/replacement").Body.String()
	totals, sellers = ranking(rep)
	// A: 533,000 + 수거 20,000 = 553,000, B: 540,000 + 15,000 = 555,000
	if sellers[0] != "가상몰 A" || totals[0] != "553,000" || totals[1] != "555,000" {
		t.Fatalf("수거 포함 %v %v", sellers, totals)
	}
	// 수거비 미확인이면 수거 질문에서 제외되고 설치 질문에는 남는다.
	e.db.MustExec(`UPDATE offers SET removal_fee = NULL WHERE id = $1`, e.ids.WasherOffers[0])
	e.srv.InvalidateCache()
	rep = e.get("/compare/washer/replacement").Body.String()
	totals, sellers = ranking(rep)
	if len(sellers) != 1 || sellers[0] != "가상몰 B" || !strings.Contains(rep, "수거비 미확인") {
		t.Fatalf("수거비 미확인 처리 %v", sellers)
	}
	if _, sellers = ranking(e.get("/compare/washer/installed").Body.String()); sellers[0] != "가상몰 A" {
		t.Fatal("설치 질문에서는 포함")
	}
	if !strings.Contains(rep, "단독 후보") {
		t.Fatal("후보가 하나면 단독 후보로 안내")
	}
}

func TestSmallBottlesAndBudget(t *testing.T) {
	e := newEnv(t)
	// 500mL 40병 = 20L. B 20병(10L) 5,600원 ×2 = 11,200, C 40병 9,500+배송 2,500 = 12,000, A 9,800+3,000 = 12,800
	h := e.get("/compare/water/small-bottles").Body.String()
	totals, sellers := ranking(h)
	if sellers[0] != "가상몰 B" || totals[0] != "11,200" {
		t.Fatalf("소형 %v %v", sellers, totals)
	}
	if r := e.get("/compare/water/small-bottles?bottles=10"); r.Code != 400 {
		t.Fatalf("최소 병 수 미만은 400, got %d", r.Code)
	}
	// 예산 2만 원: B 24L 14,400 보다 A 20L(13,000)+... 단독 최대 24L, 조합 A 1묶음(13,000)+? 나머지 7,000 으로 살 수 있는 것 없음
	b := e.get("/compare/water/budget").Body.String()
	totals, sellers = ranking(b)
	if sellers[0] != "가상몰 B" || totals[0] != "14,400" {
		t.Fatalf("예산 %v %v", sellers, totals)
	}
	if !strings.Contains(b, "가장 많이 살 수 있는 구성") {
		t.Fatal("예산 결론 문구")
	}
	if r := e.get("/compare/water/budget?budget_won=-1"); r.Code != 400 {
		t.Fatalf("예산 음수 %d", r.Code)
	}
}

func TestPublishGating(t *testing.T) {
	e := newEnv(t)
	ck, csrf := e.login("ops", "correct-horse-battery")
	pub := func(id int64, body string) resp {
		return e.do("POST", "/api/admin/pages/"+strconv.FormatInt(id, 10)+"/publish", body,
			map[string]string{"Content-Type": "application/json", "X-CSRF-Token": csrf}, ck)
	}
	// 직렬 설치는 호환 근거와 키트 가격이 없으면 공개할 수 없다.
	if r := pub(e.ids.PageStacking, `{}`); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("근거 없는 공개 %d %s", r.Code, r.Body.String())
	}
	if r := e.get("/compare/washer/stacking"); r.Code != 404 {
		t.Fatal("공개되면 안 됨")
	}
	e.db.MustExec(`UPDATE compare_pages SET config = config || '{"kit_price": 25000, "work_fee": 15000, "stack_evidence": "제조사 호환표 2026-12"}' WHERE id = $1`, e.ids.PageStacking)
	if r := pub(e.ids.PageStacking, `{}`); r.Code != 200 {
		t.Fatalf("공개 %d %s", r.Code, r.Body.String())
	}
	totals, sellers := ranking(e.get("/compare/washer/stacking").Body.String())
	// A: 500,000 + 배송 3,000 + 설치 30,000 + 키트 25,000 + 작업 15,000 = 573,000
	if sellers[0] != "가상몰 A" || totals[0] != "573,000" {
		t.Fatalf("직렬 설치 %v %v", sellers, totals)
	}
	// 비공개로 돌리면 사라진다(캐시 포함).
	if r := pub(e.ids.PageStacking, `{"publish": false}`); r.Code != 200 {
		t.Fatal(r.Code)
	}
	if r := e.get("/compare/washer/stacking"); r.Code != 404 {
		t.Fatalf("비공개 후에도 접근 가능 %d", r.Code)
	}
	// 후보가 없으면 공개 불가
	e.db.MustExec(`UPDATE offers SET status = 'suspended' WHERE variant_id = (SELECT variant_id FROM compare_page_variants WHERE page_id = $1 LIMIT 1)`, e.ids.PageInstalled)
	if r := pub(e.ids.PageInstalled, `{}`); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("후보 없는 공개 %d", r.Code)
	}
}

func TestSEOFiles(t *testing.T) {
	e := newEnv(t)
	robots := e.get("/robots.txt").Body.String()
	for _, want := range []string{"Disallow: /admin", "Disallow: /go/", "Disallow: /api/", "User-agent: GPTBot", "Sitemap: https://example.test/sitemap.xml"} {
		if !strings.Contains(robots, want) {
			t.Fatalf("robots.txt 에 %q 없음:\n%s", want, robots)
		}
	}
	if strings.Contains(robots, "User-agent: Googlebot") || strings.Contains(robots, "ChatGPT-User") {
		t.Fatal("검색용·사용자 요청용 봇은 막지 않는다")
	}
	var set urlSet
	if err := xml.Unmarshal(e.get("/sitemap.xml").Body.Bytes(), &set); err != nil {
		t.Fatal(err)
	}
	var locs []string
	for _, u := range set.URLs {
		locs = append(locs, u.Loc)
		if strings.Contains(u.Loc, "/admin") || strings.Contains(u.Loc, "/go/") {
			t.Fatalf("sitemap 에 비공개 경로 %s", u.Loc)
		}
	}
	joined := strings.Join(locs, " ")
	if !strings.Contains(joined, "https://example.test/compare/water/delivered-price") || strings.Contains(joined, "stacking") {
		t.Fatalf("sitemap: %v", locs)
	}
	if !strings.Contains(e.get("/rss.xml").Body.String(), "<guid>water/delivered-price#v") {
		t.Fatal("RSS 항목 없음")
	}
	if r := e.get("/admin/login"); r.Header().Get("X-Robots-Tag") == "" {
		t.Fatal("운영자 경로는 noindex")
	}
	if r := e.get("/go/1"); r.Header().Get("X-Robots-Tag") == "" {
		t.Fatal("이동 경로는 noindex")
	}
}

func TestHomeReachesAllPublishedQuestions(t *testing.T) {
	e := newEnv(t)
	h := e.get("/").Body.String()
	for _, p := range []string{"water/delivered-price", "water/small-bottles", "water/budget", "washer/installed", "washer/replacement"} {
		if !strings.Contains(h, `href="/compare/`+p+`"`) {
			t.Fatalf("홈에서 %s 에 도달할 수 없음", p)
		}
	}
	if strings.Contains(h, "washer/stacking") {
		t.Fatal("비공개 질문이 홈에 노출됨")
	}
	if !strings.Contains(h, "계산 방법 요약") || !strings.Contains(h, "제휴 수수료를 받지 않으며") {
		t.Fatal("계산 방법 요약과 제휴 안내")
	}
	if e.get("/category/water").Code != 200 || e.get("/category/nothing").Code != 404 || e.get("/about/privacy").Code != 200 || e.get("/about/method").Code != 200 {
		t.Fatal("안내 페이지")
	}
}

// 본문 순위표의 금액이 JSON-LD 와 같고, 단일 판매처와 조합이 구분되어야 한다.
func TestJSONLDMatchesBody(t *testing.T) {
	e := newEnv(t)
	// 두 판매처 조합이 1위가 되는 데이터: 12L 6,000 + 8L 4,500
	e.db.MustExec(`UPDATE offers SET price = 6000 WHERE id = $1`, e.ids.OfferA)
	e.db.MustExec(`UPDATE variants SET bundle_ml = 12000 WHERE id = (SELECT variant_id FROM offers WHERE id = $1)`, e.ids.OfferA)
	e.db.MustExec(`UPDATE shipping_policies SET per_order = 0 WHERE id = (SELECT shipping_policy_id FROM offers WHERE id = $1)`, e.ids.OfferA)
	e.db.MustExec(`UPDATE variants SET bundle_ml = 8000 WHERE id = (SELECT variant_id FROM offers WHERE id = $1)`, e.ids.OfferB)
	e.db.MustExec(`UPDATE offers SET price = 4500 WHERE id = $1`, e.ids.OfferB)
	e.srv.InvalidateCache()
	h := e.get(delivered + "?min_l=20").Body.String()
	totals, _ := ranking(h)
	if totals[0] != "10,500" {
		t.Fatalf("조합 총액 %v", totals)
	}
	m := regexp.MustCompile(`<script type="application/ld\+json">(.*?)</script>`).FindStringSubmatch(h)
	if m == nil {
		t.Fatal("JSON-LD 없음")
	}
	var doc struct {
		Items []struct {
			Position int `json:"position"`
			Item     struct {
				Price       string         `json:"price"`
				Description string         `json:"description"`
				Seller      map[string]any `json:"seller"`
			} `json:"item"`
		} `json:"itemListElement"`
	}
	if err := json.Unmarshal([]byte(m[1]), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Items) != len(totals) {
		t.Fatalf("항목 수 %d vs %d", len(doc.Items), len(totals))
	}
	for i, it := range doc.Items {
		if got := strings.ReplaceAll(totals[i], ",", ""); it.Item.Price != got {
			t.Fatalf("%d위 JSON-LD %s != 본문 %s", i+1, it.Item.Price, got)
		}
	}
	if doc.Items[0].Item.Seller != nil || !strings.Contains(doc.Items[0].Item.Description, "여러 판매처 조합") {
		t.Fatalf("조합 구분 %+v", doc.Items[0])
	}
	if doc.Items[1].Item.Seller == nil || !strings.Contains(doc.Items[1].Item.Description, "단일 판매처") {
		t.Fatalf("단일 구분 %+v", doc.Items[1])
	}
}

func TestOfferRegistration(t *testing.T) {
	e := newEnv(t)
	ck, csrf := e.login("ops", "correct-horse-battery")
	post := func(body string) resp {
		return e.do("POST", "/api/admin/offers", body, map[string]string{"Content-Type": "application/json", "X-CSRF-Token": csrf}, ck)
	}
	var seller, lic, page int64
	e.db.Get(&seller, `SELECT id FROM sellers WHERE domain = 'shop-c.example.test'`)
	e.db.Get(&lic, `SELECT id FROM source_licenses LIMIT 1`)
	page = e.ids.PageDelivered
	base := func(url string) string {
		b, _ := json.Marshal(map[string]any{"category": "water", "product_name": "가상 생수", "variant_label": "20L", "bundle_ml": 20000,
			"seller_id": seller, "source_license_id": lic, "url": url, "price": 9500, "option_fee": 0, "external_listing_id": "c-20", "page_ids": []int64{page}})
		return string(b)
	}
	if r := post(base("https://evil.example.org/x")); r.Code != 400 || !strings.Contains(r.Body.String(), "도메인") {
		t.Fatalf("외부 도메인 %d %s", r.Code, r.Body.String())
	}
	if r := post(base("http://shop-c.example.test/x")); r.Code != 400 {
		t.Fatalf("http %d", r.Code)
	}
	// 배송 정책이 없으면 배송비 미확인으로 제외된다(무료로 처리하지 않음).
	r := post(base("https://shop-c.example.test/water20"))
	if r.Code != 201 {
		t.Fatalf("등록 %d %s", r.Code, r.Body.String())
	}
	h := e.get(delivered + "?min_l=20").Body.String()
	if !strings.Contains(h, "가상몰 C") || !strings.Contains(h, "배송비 미확인") {
		t.Fatal("배송비 미확인 사유로 제외되어야 함")
	}
	if _, sellers := ranking(h); sellers[0] == "가상몰 C" {
		t.Fatal("미확인 비용 후보가 순위에 들어감")
	}
	// 같은 규격(20L)이므로 기존 질문에 자동 포함되었고, 같은 게시물 재등록은 충돌
	if r := post(base("https://shop-c.example.test/water20")); r.Code != 409 {
		t.Fatalf("중복 %d", r.Code)
	}
	var n int
	e.db.Get(&n, `SELECT count(*) FROM audit_logs WHERE action='offer.create'`)
	if n != 1 {
		t.Fatalf("감사 로그 %d", n)
	}
}

func TestQueueReportsAndAlerts(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ck, csrf := e.login("ops", "correct-horse-battery")

	// 신고 접수 → 대기열 최상단
	e.do("POST", "/api/price-reports", `{"offer_id":`+strconv.FormatInt(e.ids.OfferA, 10)+`,"message":"다릅니다"}`, map[string]string{"Content-Type": "application/json", "User-Agent": "Mozilla/5.0"})
	// 만료 임박/만료 건을 만든다.
	e.db.MustExec(`UPDATE offers SET verified_at = $1 WHERE id = $2`, e.now.Add(-12*time.Hour+30*time.Minute), e.ids.OfferB) // 임박
	q := e.get("/admin/queue", ck).Body.String()
	iReport := strings.Index(q, "다릅니다")
	iSoon := strings.Index(q, "<td>만료 임박</td>")
	iA := strings.Index(q, "<td>신고</td>")
	if iReport < 0 || iSoon < 0 || iA < 0 || iA > iSoon {
		t.Fatalf("대기열 순서 report=%d soon=%d a=%d\n%s", iReport, iSoon, iA, q)
	}
	// 신고 처리 → 소요 시간 기록
	var rid int64
	e.db.Get(&rid, `SELECT id FROM price_reports LIMIT 1`)
	e.now = e.now.Add(10 * time.Minute)
	r := e.do("POST", "/admin/reports/"+strconv.FormatInt(rid, 10)+"/resolve",
		url.Values{"csrf": {csrf}, "action": {"resolve"}, "resolution": {"가격 수정"}, "seconds": {"90"}}.Encode(),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, ck)
	if r.Code != http.StatusSeeOther {
		t.Fatalf("처리 %d", r.Code)
	}
	var secs int
	var handled bool
	e.db.Get(&secs, `SELECT coalesce(sum(seconds),0) FROM reverify_log`)
	e.db.Get(&handled, `SELECT handled_at IS NOT NULL AND handled_at - created_at >= interval '10 minutes' FROM price_reports WHERE id=$1`, rid)
	if secs != 90 || !handled {
		t.Fatalf("처리 기록 secs=%d handled=%v", secs, handled)
	}

	// 경고: 유효 후보 1개 이하(B 품절), 만료율
	e.apiVerify(ck, csrf, e.ids.OfferB, `{"status":"sold_out"}`)
	al, err := e.srv.alerts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var single bool
	for _, a := range al {
		if strings.Contains(a.Message, "유효 후보가 1개") {
			single = true
		}
	}
	if !single {
		t.Fatalf("유효 후보 경고 없음: %+v", al)
	}
	e.now = e.now.Add(13 * time.Hour)
	al, _ = e.srv.alerts(ctx)
	var rate bool
	for _, a := range al {
		if strings.Contains(a.Message, "만료율") {
			rate = true
		}
	}
	if !rate {
		t.Fatalf("만료율 경고 없음: %+v", al)
	}
	// 7일 연속 크롤러 0건
	e.now = e.now.Add(8 * 24 * time.Hour)
	al, _ = e.srv.alerts(ctx)
	var crawl bool
	for _, a := range al {
		if strings.Contains(a.Message, "크롤러") {
			crawl = true
		}
	}
	if !crawl {
		t.Fatalf("크롤러 경고 없음: %+v", al)
	}
	e.db.MustExec(`INSERT INTO crawler_hits (bot_name, bot_kind, path, created_at) VALUES ('Googlebot','search','/',$1)`, e.now.Add(-time.Hour))
	al, _ = e.srv.alerts(ctx)
	for _, a := range al {
		if strings.Contains(a.Message, "크롤러") {
			t.Fatal("최근 방문이 있으면 경고하지 않음")
		}
	}
}

func TestWeeklyReport(t *testing.T) {
	e := newEnv(t)
	ck, _ := e.login("ops", "correct-horse-battery")
	ua := map[string]string{"User-Agent": "Mozilla/5.0", "Referer": "https://www.google.com/search?q=x"}
	r := e.do("GET", delivered, "", ua)
	var cookies []*http.Cookie
	cookies = append(cookies, r.Result().Cookies()...)
	e.do("GET", "/go/"+strconv.FormatInt(e.ids.OfferA, 10)+"?from=water/delivered-price", "", map[string]string{"User-Agent": "Mozilla/5.0"}, cookies...)
	e.do("GET", delivered, "", map[string]string{"User-Agent": "Mozilla/5.0", "Referer": "https://claude.ai/"})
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

func TestAdminPagesRender(t *testing.T) {
	e := newEnv(t)
	ck, _ := e.login("ops", "correct-horse-battery")
	for _, p := range []string{"/admin", "/admin/queue", "/admin/report", "/admin/offers/" + strconv.FormatInt(e.ids.OfferA, 10)} {
		if r := e.get(p, ck); r.Code != 200 || r.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s → %d %q", p, r.Code, r.Header().Get("Cache-Control"))
		}
	}
	if r := e.get("/admin/offers/9999", ck); r.Code != 404 {
		t.Fatal(r.Code)
	}
}
