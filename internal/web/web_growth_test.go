package web

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"searchproxy/internal/growth"
)

func (e *env) goAs(offerID int64, q string, cookies []*http.Cookie, ua string) resp {
	if ua == "" {
		ua = "Mozilla/5.0"
	}
	return e.do("GET", "/go/"+s(offerID)+q, "", map[string]string{"User-Agent": ua}, cookies...)
}

// --- TASK-35 대시보드 ---------------------------------------------------------------

func TestDashboardMetricsAndCSV(t *testing.T) {
	e := newEnv(t)
	a := e.admin()
	// 방문: 검색 2, AI 1(이동 1), 직접 1
	r1 := e.human("https://www.google.com/")
	e.human("https://www.google.com/")
	r3 := e.human("https://chatgpt.com/")
	e.human("")
	e.goAs(e.ids.OfferA, "?from=water/delivered-price", cookiesOf(r1), "")
	_ = r3
	e.do("GET", delivered, "", map[string]string{"User-Agent": "GPTBot/1.0"})
	e.do("GET", delivered, "", map[string]string{"User-Agent": "Googlebot/2.1"})
	e.get("/compare/nothing/here") // 404 (4xx)
	e.srv.Metrics.Flush(context.Background(), e.db)
	// 신고 처리 시간
	e.db.MustExec(`INSERT INTO price_reports (offer_id, reporter, message, status, created_at, handled_at) VALUES ($1,'x','m','resolved',$2,$3)`, e.ids.OfferA, e.now.Add(-2*time.Hour), e.now)
	// 광고 수익, 유지 비용
	a.must(t, 201, "POST", "/api/admin/revenue", `{"period_start":"2026-12-20T00:00:00Z","period_end":"2026-12-23T00:00:00Z","source":"ad","amount":12000,"status":"confirmed"}`)
	e.db.MustExec(`INSERT INTO reverify_log (offer_id, admin_id, seconds, created_at) VALUES ($1, 1, 1800, $2)`, e.ids.OfferA, e.now)

	m := a.must(t, 200, "GET", "/api/admin/metrics?from=2026-12-20&to=2026-12-23", "")
	svc := m["service"].(map[string]any)
	if svc["SessionsTotal"].(float64) != 4 || svc["ClickerSessions"].(float64) != 1 || svc["ClickRate"].(float64) != 0.25 {
		t.Fatalf("서비스 지표 %v", svc)
	}
	prod := m["product"].(map[string]any)
	if prod["Products"].(float64) != 4 || prod["Offers"].(float64) != 7 || prod["Reports"].(float64) != 1 || prod["AvgReportHours"].(float64) != 2 {
		t.Fatalf("상품 지표 %v", prod)
	}
	if prod["MissingRate"].(float64) != 0 {
		t.Fatalf("누락률 %v", prod["MissingRate"])
	}
	rev := m["revenue"].(map[string]any)["Total"].(map[string]any)
	if rev["AdWon"].(float64) != 12000 || rev["MaintenanceWon"].(float64) != 7500 || rev["ProfitWon"].(float64) != 4500 {
		t.Fatalf("수익 %v", rev)
	}
	// 필수 정보 누락: 비용 미확인과 배송 정책 없는 판매 조건이 늘면 누락률이 오른다.
	e.db.MustExec(`UPDATE offer_costs SET amount = NULL WHERE offer_id = $1 AND kind = 'option'`, e.ids.OfferA)
	e.db.MustExec(`UPDATE offers SET shipping_policy_id = NULL WHERE id = $1`, e.ids.OfferB)
	m = a.must(t, 200, "GET", "/api/admin/metrics", "")
	if r := m["product"].(map[string]any)["MissingRate"].(float64); r < 0.28 || r > 0.29 {
		t.Fatalf("누락률 2/7 이어야 함: %v", r)
	}
	// CSV
	ck, _ := e.login("ops", "correct-horse-battery")
	r := e.get("/admin/dashboard.csv?section=sources&from=2026-12-20&to=2026-12-23", ck)
	if r.Code != 200 || !strings.HasPrefix(r.Header().Get("Content-Type"), "text/csv") || !strings.Contains(r.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("CSV 응답 %d %v", r.Code, r.Header())
	}
	rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(r.Body.String(), "\ufeff"))).ReadAll()
	if err != nil || rows[0][0] != "유입 경로" {
		t.Fatalf("CSV 파싱 %v %v", err, rows)
	}
	found := map[string]string{}
	for _, row := range rows[1:] {
		found[row[0]] = row[1] + "/" + row[2]
	}
	if found["search"] != "2/1" || found["ai"] != "1/0" || found["direct"] != "1/0" {
		t.Fatalf("유입별 CSV %v", found)
	}
	for _, sec := range []string{"sessions", "pages", "crawlers", "routes", "revenue", "product"} {
		if r := e.get("/admin/dashboard.csv?section="+sec, ck); r.Code != 200 {
			t.Errorf("%s CSV %d", sec, r.Code)
		}
	}
	if r := e.get("/admin/dashboard.csv?section=bogus", ck); r.Code != 400 {
		t.Fatalf("알 수 없는 구간 %d", r.Code)
	}
	// 기간 검증
	a.must(t, 400, "GET", "/api/admin/metrics?from=2026-12-23&to=2026-12-01", "")
	a.must(t, 400, "GET", "/api/admin/metrics?from=2020-01-01&to=2026-12-23", "")
	a.must(t, 400, "GET", "/api/admin/metrics?from=abc", "")
	if h := e.get("/admin/dashboard?from=2026-12-20&to=2026-12-23", ck); h.Code != 200 || !strings.Contains(h.Body.String(), "운영 지표") || !strings.Contains(h.Body.String(), "크롤러별 방문") {
		t.Fatalf("지표 화면 %d", h.Code)
	}
	if !strings.Contains(e.get("/admin/dashboard", ck).Body.String(), "GPTBot") {
		t.Fatal("크롤러별 방문")
	}
}

// --- TASK-36 제휴 ---------------------------------------------------------------------

func TestAffiliateDisabledUntilApprovedAndEnabled(t *testing.T) {
	e := newEnv(t)
	a := e.admin()
	pid := id64(a.must(t, 200, "POST", "/api/admin/affiliate/partners", `{"code":"coup","name":"가상 제휴","allowed_hosts":["link.partner.example.com"],"click_param":"subid"}`), "id")
	a.must(t, 400, "POST", "/api/admin/affiliate/partners", `{"code":"Bad Code","name":"x"}`)
	a.must(t, 400, "POST", "/api/admin/affiliate/partners", `{"code":"x1","name":"x","allowed_hosts":["not a host"]}`)
	a.must(t, 400, "POST", "/api/admin/affiliate/partners", `{"code":"x2","name":"x","import_format":"nope"}`)
	// 링크 도메인 검증
	a.must(t, 400, "POST", "/api/admin/affiliate/links", `{"partner_id":`+s(pid)+`,"offer_id":`+s(e.ids.OfferA)+`,"url":"https://evil.example.org/x"}`)
	a.must(t, 400, "POST", "/api/admin/affiliate/links", `{"partner_id":`+s(pid)+`,"offer_id":`+s(e.ids.OfferA)+`,"url":"http://link.partner.example.com/x"}`)
	a.must(t, 400, "POST", "/api/admin/affiliate/links", `{"partner_id":`+s(pid)+`,"offer_id":99999,"url":"https://link.partner.example.com/x"}`)
	linkID := id64(a.must(t, 201, "POST", "/api/admin/affiliate/links", `{"partner_id":`+s(pid)+`,"offer_id":`+s(e.ids.OfferA)+`,"url":"https://link.partner.example.com/r?u=a"}`), "id")

	plain := "https://shop-a.example.test/water20"
	to := func(cookies []*http.Cookie, ua string) string {
		return e.goAs(e.ids.OfferA, "?from=water/delivered-price", cookies, ua).Header().Get("Location")
	}
	// 1) 제휴사 초안 + 서버 설정 꺼짐 → 일반 주소
	if got := to(nil, ""); got != plain {
		t.Fatalf("초안 %q", got)
	}
	// 2) 제휴사 승인했지만 서버 설정(AFFILIATE_ACTIVE)이 꺼져 있음 → 일반 주소
	a.must(t, 200, "POST", "/api/admin/affiliate/partners/"+s(pid)+"/status", `{"status":"approved"}`)
	if got := to(nil, ""); got != plain {
		t.Fatalf("설정 꺼짐 %q", got)
	}
	// 3) 둘 다 켜짐 → 제휴 주소 + 클릭 식별자, 클릭 기록에 토큰·링크 연결
	e.srv.Cfg.AffiliateActive = true
	got := to(nil, "")
	if !strings.HasPrefix(got, "https://link.partner.example.com/r?") || !strings.Contains(got, "u=a") || !strings.Contains(got, "subid=") {
		t.Fatalf("제휴 이동 %q", got)
	}
	var tok string
	var lid int64
	e.db.QueryRow(`SELECT click_token, affiliate_link_id FROM outbound_clicks ORDER BY id DESC LIMIT 1`).Scan(&tok, &lid)
	var plainClicks int
	e.db.Get(&plainClicks, `SELECT count(*) FROM outbound_clicks WHERE click_token IS NULL`)
	if plainClicks != 2 {
		t.Fatalf("일반 이동 클릭은 토큰이 없어야 함: %d", plainClicks)
	}
	if len(tok) != 32 || lid != linkID || !strings.Contains(got, "subid="+tok) {
		t.Fatalf("클릭 토큰 %q link %d", tok, lid)
	}
	// 봇·운영자·테스트는 일반 주소(제휴 클릭 생성 안 함)
	ck, _ := e.login("ops", "correct-horse-battery")
	for name, got := range map[string]string{"봇": to(nil, "Googlebot/2.1"), "운영자": to([]*http.Cookie{ck}, ""), "테스트": to(nil, "SearchProxyTest/1.0")} {
		if got != plain {
			t.Fatalf("%s 는 일반 주소여야 함: %q", name, got)
		}
	}
	var clicks int
	e.db.Get(&clicks, `SELECT count(*) FROM outbound_clicks`)
	if clicks != 3 { // 앞의 세 번(초안·설정 꺼짐·제휴)만 사람 클릭이다. 봇·운영자·테스트는 기록하지 않는다.
		t.Fatalf("클릭 %d", clicks)
	}
	// 중지·링크 끔·유효 기간 만료 → 일반 주소
	a.must(t, 200, "POST", "/api/admin/affiliate/links/"+s(linkID)+"/active", `{"active":false}`)
	if got := to(nil, ""); got != plain {
		t.Fatalf("링크 끔 %q", got)
	}
	a.must(t, 200, "POST", "/api/admin/affiliate/links/"+s(linkID)+"/active", `{"active":true}`)
	e.now = e.now.Add(time.Hour)
	a.must(t, 200, "POST", "/api/admin/affiliate/partners/"+s(pid)+"/status", `{"status":"suspended"}`)
	if got := to(nil, ""); got != plain {
		t.Fatalf("중지 %q", got)
	}
	a.must(t, 200, "POST", "/api/admin/affiliate/partners/"+s(pid)+"/status", `{"status":"approved"}`)
	e.db.MustExec(`UPDATE affiliate_links SET valid_to = $1 WHERE id = $2`, e.now.Add(-time.Minute), linkID)
	if got := to(nil, ""); got != plain {
		t.Fatalf("기간 만료 %q", got)
	}
	// 제휴 수수료는 비교 순위에 영향을 주지 않는다.
	before, _ := ranking(e.get(delivered + "?min_l=24").Body.String())
	e.db.MustExec(`INSERT INTO affiliate_conversions (partner_id, external_order_id, offer_id, order_amount, commission, status, ordered_at) VALUES ($1,'o1',$2,10000,9999999,'approved',$3)`, pid, e.ids.OfferA, e.now)
	e.srv.InvalidateCache()
	after, _ := ranking(e.get(delivered + "?min_l=24").Body.String())
	if strings.Join(before, ",") != strings.Join(after, ",") {
		t.Fatalf("수수료가 순위에 영향: %v → %v", before, after)
	}
	// 읽기 전용 운영자는 제휴를 바꿀 수 없다.
	vck, vcsrf := e.login("viewer", "viewer-password-1")
	if r := e.do("POST", "/api/admin/affiliate/partners/"+s(pid)+"/status", `{"status":"approved"}`, map[string]string{"Content-Type": "application/json", "X-CSRF-Token": vcsrf}, vck); r.Code != 403 {
		t.Fatal(r.Code)
	}
}

func (a adm) importCSV(t *testing.T, pid int64, csvText string) map[string]any {
	t.Helper()
	r := a.e.do("POST", "/api/admin/affiliate/import?partner_id="+s(pid)+"&filename=t.csv", csvText, map[string]string{"Content-Type": "text/csv", "X-CSRF-Token": a.csrf}, a.ck)
	if r.Code != 200 {
		t.Fatalf("가져오기 %d %s", r.Code, r.Body.String())
	}
	var m map[string]any
	jsonUnmarshal(r.Body.Bytes(), &m)
	return m
}

func TestAffiliateImportDedupAndRevenue(t *testing.T) {
	e := newEnv(t)
	a := e.admin()
	e.srv.Cfg.AffiliateActive = true
	pid := id64(a.must(t, 200, "POST", "/api/admin/affiliate/partners", `{"code":"p1","name":"P1","allowed_hosts":["link.p1.example.com"]}`), "id")
	a.must(t, 200, "POST", "/api/admin/affiliate/partners/"+s(pid)+"/status", `{"status":"approved"}`)
	a.must(t, 201, "POST", "/api/admin/affiliate/links", `{"partner_id":`+s(pid)+`,"offer_id":`+s(e.ids.OfferA)+`,"url":"https://link.p1.example.com/a"}`)
	// 클릭을 만들고 그 토큰으로 주문을 정산한다.
	r := e.human("https://chatgpt.com/")
	loc := e.goAs(e.ids.OfferA, "?from=water/delivered-price", cookiesOf(r), "").Header().Get("Location")
	tok := loc[strings.Index(loc, "subid=")+6:]
	day := e.now.In(KST).Format("2006-01-02")
	csv1 := "order_id,ordered_at,amount,commission,status,click_id,offer_id\n" +
		"A-1," + day + ",20000,600,approved," + tok + ",\n" +
		"A-2," + day + ",50000,1500,pending,,\n" +
		"A-3," + day + ",30000,900,canceled,,\n" +
		"BAD,not-a-date,1,1,approved,,\n" +
		"A-4," + day + ",-5,1,approved,,\n" +
		"A-5," + day + ",1000,10,weird,,\n"
	res := a.importCSV(t, pid, csv1)
	if res["Inserted"].(float64) != 3 || res["Rejected"].(float64) != 3 || res["Unchanged"].(float64) != 0 {
		t.Fatalf("1차 %v", res)
	}
	// 같은 파일을 다시 가져와도 중복 정산되지 않는다.
	res = a.importCSV(t, pid, csv1)
	if res["Inserted"].(float64) != 0 || res["Unchanged"].(float64) != 3 || res["Updated"].(float64) != 0 {
		t.Fatalf("2차(중복) %v", res)
	}
	var n int
	e.db.Get(&n, `SELECT count(*) FROM affiliate_conversions`)
	if n != 3 {
		t.Fatalf("주문 %d", n)
	}
	// 상태 변경(대기 → 승인, 승인 → 취소)은 갱신으로 반영된다.
	csv2 := "order_id,ordered_at,amount,commission,status,click_id\nA-1," + day + ",20000,600,canceled,\nA-2," + day + ",50000,1500,approved,\n"
	res = a.importCSV(t, pid, csv2)
	if res["Updated"].(float64) != 2 || res["Inserted"].(float64) != 0 {
		t.Fatalf("3차(상태 변경) %v", res)
	}
	var st string
	e.db.Get(&st, `SELECT status FROM affiliate_conversions WHERE external_order_id='A-1'`)
	if st != "canceled" {
		t.Fatal("취소 반영")
	}
	// 필수 열이 없는 파일은 거부
	r2 := e.do("POST", "/api/admin/affiliate/import?partner_id="+s(pid), "order_id,amount\nx,1\n", map[string]string{"Content-Type": "text/csv", "X-CSRF-Token": a.csrf}, a.ck)
	if r2.Code != 400 {
		t.Fatalf("헤더 오류 %d", r2.Code)
	}
	// 수익 집계: 승인 A-2(1,500)만 수익, A-1·A-3 취소, 클릭으로 연결된 A-1 은 생수 상품군
	sum, err := growth.Revenue(context.Background(), e.db, e.now.Add(-24*time.Hour), e.now.Add(24*time.Hour), 15000, 0)
	if err != nil {
		t.Fatal(err)
	}
	var water, unclassified growth.CategoryRevenue
	for _, c := range sum.Categories {
		switch c.Slug {
		case "water":
			water = c
		case "(unclassified)":
			unclassified = c
		}
	}
	if water.AffCanceledWon != 600 || unclassified.AffApprovedWon != 1500 || unclassified.AffCanceledWon != 900 || sum.Total.RevenueWon != 1500 {
		t.Fatalf("수익 집계 water=%+v unclassified=%+v total=%+v", water, unclassified, sum.Total)
	}
	if water.Sessions != 1 {
		t.Fatalf("상품군 방문 %d", water.Sessions)
	}
}

// --- TASK-39 광고 실험 --------------------------------------------------------------

func (e *env) visitorsInBothGroups(t *testing.T, expID int64) (none, banner []*http.Cookie) {
	t.Helper()
	for i := 0; i < 60 && (none == nil || banner == nil); i++ {
		r := e.human("https://www.google.com/")
		vid := cookieNamed(cookiesOf(r), "vid")
		vs := cookieNamed(cookiesOf(r), "vs")
		g := growth.AssignedGroup(context.Background(), e.db, expID, vid.Value)
		if g == growth.GroupNone && none == nil {
			none = []*http.Cookie{vid, vs}
		}
		if g == growth.GroupBanner && banner == nil {
			banner = []*http.Cookie{vid, vs}
		}
	}
	if none == nil || banner == nil {
		t.Fatal("두 그룹 방문자를 만들지 못함")
	}
	return
}

func TestExperimentGroupsCacheAndAnalysis(t *testing.T) {
	e := newEnv(t)
	a := e.admin()
	start := e.now.Add(-time.Hour).UTC().Format(time.RFC3339)
	// 광고 서비스 승인 전에는 시작할 수 없다.
	xid := id64(a.must(t, 201, "POST", "/api/admin/experiments", `{"name":"배너 실험","starts_at":"`+start+`","min_sample":500}`), "id")
	a.must(t, 400, "POST", "/api/admin/experiments/"+s(xid)+"/state", `{"action":"start"}`)
	a.must(t, 400, "POST", "/api/admin/experiments", `{"name":"","starts_at":"`+start+`"}`)
	a.must(t, 400, "POST", "/api/admin/experiments", `{"name":"기간","starts_at":"`+start+`","ends_at":"2020-01-01T00:00:00Z"}`)
	e.srv.Cfg.AdsActive = true
	a.must(t, 200, "POST", "/api/admin/experiments/"+s(xid)+"/state", `{"action":"start"}`)
	// 범위가 겹치는 두 번째 실험은 시작할 수 없다(그룹 혼합 방지).
	x2 := id64(a.must(t, 201, "POST", "/api/admin/experiments", `{"name":"겹침","starts_at":"`+start+`"}`), "id")
	a.must(t, 409, "POST", "/api/admin/experiments/"+s(x2)+"/state", `{"action":"start"}`)

	none, banner := e.visitorsInBothGroups(t, xid)
	adAttr := `class="ad"`
	view := func(cs []*http.Cookie) string {
		return e.do("GET", delivered, "", map[string]string{"User-Agent": "Mozilla/5.0"}, cs...).Body.String()
	}
	// 같은 주소를 번갈아 요청해도(서버 캐시를 거쳐도) 그룹이 섞이지 않는다.
	for i := 0; i < 3; i++ {
		if strings.Contains(view(none), adAttr) {
			t.Fatal("광고 없음 그룹에 광고가 보임")
		}
		if !strings.Contains(view(banner), adAttr) {
			t.Fatal("배너 그룹에 광고가 안 보임")
		}
	}
	// 방문자는 재방문해도 같은 그룹을 유지한다.
	g1 := growth.AssignedGroup(context.Background(), e.db, xid, none[0].Value)
	e.now = e.now.Add(2 * time.Hour)
	view(none)
	if growth.AssignedGroup(context.Background(), e.db, xid, none[0].Value) != g1 || g1 != growth.GroupNone {
		t.Fatal("그룹이 바뀜")
	}
	// 실험에 참여하지 않는 사람(비교 페이지 밖), 봇은 배정되지 않는다.
	e.do("GET", delivered, "", map[string]string{"User-Agent": "Googlebot/2.1"})
	var assigned int
	e.db.Get(&assigned, `SELECT count(*) FROM experiment_assignments`)
	var humans int
	e.db.Get(&humans, `SELECT count(DISTINCT visitor_id) FROM visit_sessions WHERE kind='human'`)
	if assigned != humans {
		t.Fatalf("배정 %d vs 사람 방문자 %d", assigned, humans)
	}

	// 이동과 주문: 두 그룹의 클릭 식별자로 주문을 구분할 수 있으면 판단한다.
	e.srv.Cfg.AffiliateActive = true
	pid := id64(a.must(t, 200, "POST", "/api/admin/affiliate/partners", `{"code":"px","name":"PX","allowed_hosts":["link.px.example.com"]}`), "id")
	a.must(t, 200, "POST", "/api/admin/affiliate/partners/"+s(pid)+"/status", `{"status":"approved"}`)
	a.must(t, 201, "POST", "/api/admin/affiliate/links", `{"partner_id":`+s(pid)+`,"offer_id":`+s(e.ids.OfferA)+`,"url":"https://link.px.example.com/a","valid_from":"`+start+`"}`)
	clickTok := func(cs []*http.Cookie) string {
		loc := e.goAs(e.ids.OfferA, "?from=water/delivered-price", cs, "").Header().Get("Location")
		return loc[strings.Index(loc, "subid=")+6:]
	}
	// 세션이 만료되었을 수 있으므로 비교 페이지를 다시 본 뒤(새 세션 쿠키) 이동한다.
	refresh := func(cs []*http.Cookie) []*http.Cookie {
		r := e.do("GET", delivered, "", map[string]string{"User-Agent": "Mozilla/5.0"}, cs...)
		out := []*http.Cookie{cs[0]}
		if vs := cookieNamed(cookiesOf(r), "vs"); vs != nil {
			return append(out, vs)
		}
		return cs
	}
	none, banner = refresh(none), refresh(banner)
	tNone, tBanner := clickTok(none), clickTok(banner)
	var groups []string
	e.db.Select(&groups, `SELECT experiment_group FROM outbound_clicks ORDER BY id`)
	if strings.Join(groups, ",") != "none,banner" {
		t.Fatalf("클릭의 실험 그룹 %v", groups)
	}
	res, err := growth.AnalyzeExperiment(context.Background(), e.db, xid, e.now)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Hold || !strings.Contains(res.Verdict, "표본 부족") {
		t.Fatalf("표본 부족이면 보류: %+v", res.Verdict)
	}
	// 표본을 채운다(그룹별 최소 2명으로 기준을 낮춰 확인한다).
	e.db.MustExec(`UPDATE experiments SET min_sample = 2 WHERE id = $1`, xid)
	for i := 0; i < 40; i++ {
		e.human("https://www.google.com/")
	}
	res, _ = growth.AnalyzeExperiment(context.Background(), e.db, xid, e.now)
	if res.Groups[0].Sessions < 2 || res.Groups[1].Sessions < 2 {
		t.Fatalf("표본 %v", res.Groups)
	}
	if res.Groups[0].Clickers != 1 || res.Groups[1].Clickers != 1 {
		t.Fatalf("이동 방문 %+v", res.Groups)
	}
	// 표본은 충분하지만 확정된 정산 수익이 없으면 보류한다.
	if !res.Hold || !strings.Contains(res.Verdict, "확정된 정산 수익이 없") {
		t.Fatalf("정산 수익이 없으면 보류: %s", res.Verdict)
	}
	_ = tNone
	day := e.now.Add(-10 * time.Minute).UTC().Format(time.RFC3339) // 실험 기간 안의 주문 시각
	// 정산 대기 주문이 있으면 보류
	a.importCSV(t, pid, "order_id,ordered_at,amount,commission,status,click_id\nX1,"+day+",10000,300,pending,"+tBanner+"\n")
	if res, _ = growth.AnalyzeExperiment(context.Background(), e.db, xid, e.now); !res.Hold || !strings.Contains(res.Verdict, "확정되지 않은") {
		t.Fatalf("대기 주문 보류: %s", res.Verdict)
	}
	// 클릭 식별자가 없는 승인 주문은 그룹별로 구분할 수 없어 보류
	a.importCSV(t, pid, "order_id,ordered_at,amount,commission,status,click_id\nX1,"+day+",10000,300,approved,"+tBanner+"\nX2,"+day+",20000,600,approved,\n")
	if res, _ = growth.AnalyzeExperiment(context.Background(), e.db, xid, e.now); !res.Hold || !strings.Contains(res.Verdict, "구분할 수 없는") || res.UnattributedOrders != 1 {
		t.Fatalf("구분 불가 보류: %s (%d)", res.Verdict, res.UnattributedOrders)
	}
	// 구분 가능한 주문만 있으면(두 그룹에 각각 승인) 판단한다.
	a.importCSV(t, pid, "order_id,ordered_at,amount,commission,status,click_id\nX2,"+day+",20000,600,canceled,\nX3,"+day+",10000,100,approved,"+tNone+"\n")
	res, _ = growth.AnalyzeExperiment(context.Background(), e.db, xid, e.now)
	if res.Hold {
		t.Fatalf("판단 가능해야 함: %s", res.Verdict)
	}
	if !strings.Contains(res.Verdict, "배너 그룹") && !strings.Contains(res.Verdict, "광고 없음 그룹") {
		t.Fatalf("판단 문구 %s", res.Verdict)
	}
	if !strings.Contains(res.Verdict, "통계 검정은 하지 않았습니다") {
		t.Fatal("통계 검정 비수행 명시")
	}
	// 그룹이 지정되지 않은 광고 수익은 보류 사유
	a.must(t, 201, "POST", "/api/admin/revenue", `{"period_start":"2026-12-20T00:00:00Z","period_end":"2026-12-24T00:00:00Z","source":"ad","amount":5000}`)
	if res, _ = growth.AnalyzeExperiment(context.Background(), e.db, xid, e.now); !res.Hold || res.UnattributedAdWon != 5000 {
		t.Fatalf("그룹 미지정 광고 수익 보류: %s", res.Verdict)
	}
	// 화면
	ck, _ := e.login("ops", "correct-horse-battery")
	if r := e.get("/admin/experiments?id="+s(xid), ck); r.Code != 200 || !strings.Contains(r.Body.String(), "판단 보류") {
		t.Fatalf("실험 화면 %d", r.Code)
	}
	a.must(t, 200, "POST", "/api/admin/experiments/"+s(xid)+"/state", `{"action":"stop"}`)
	if strings.Contains(view(banner), adAttr) {
		t.Fatal("중지된 실험은 광고를 노출하면 안 됨")
	}
}

func TestExperimentRespectsAdForbiddingSourceAndGate(t *testing.T) {
	e := newEnv(t)
	a := e.admin()
	e.srv.Cfg.AdsActive = true
	start := e.now.Add(-time.Hour).UTC().Format(time.RFC3339)
	xid := id64(a.must(t, 201, "POST", "/api/admin/experiments", `{"name":"x","starts_at":"`+start+`","min_sample":1}`), "id")
	a.must(t, 200, "POST", "/api/admin/experiments/"+s(xid)+"/state", `{"action":"start"}`)
	_, banner := e.visitorsInBothGroups(t, xid)
	if !strings.Contains(e.do("GET", delivered, "", map[string]string{"User-Agent": "Mozilla/5.0"}, banner...).Body.String(), `class="ad"`) {
		t.Fatal("배너 그룹에 광고")
	}
	// 광고를 금지한 원천이 섞이면 해당 페이지에는 광고도, 실험 노출 집계도 없다.
	e.db.MustExec(`UPDATE source_licenses SET allow_ads = false`)
	e.srv.InvalidateCache()
	before := exposures(e, xid)
	if strings.Contains(e.do("GET", delivered, "", map[string]string{"User-Agent": "Mozilla/5.0"}, banner...).Body.String(), `class="ad"`) {
		t.Fatal("광고 금지 원천 페이지에 광고")
	}
	if exposures(e, xid) != before {
		t.Fatal("광고가 나가지 않은 조회가 실험 노출로 집계됨")
	}
	// 질문 설정으로 광고를 끄면 광고 없음
	e.db.MustExec(`UPDATE source_licenses SET allow_ads = true`)
	e.db.MustExec(`UPDATE compare_pages SET ads_allowed = false`)
	e.srv.InvalidateCache()
	if strings.Contains(e.do("GET", delivered, "", map[string]string{"User-Agent": "Mozilla/5.0"}, banner...).Body.String(), `class="ad"`) {
		t.Fatal("광고 불허 질문에 광고")
	}
	// 승인(ADS_ACTIVE) 전 서버는 광고를 절대 노출하지 않는다.
	e.db.MustExec(`UPDATE compare_pages SET ads_allowed = true`)
	e.srv.Cfg.AdsActive = false
	e.srv.InvalidateCache()
	if strings.Contains(e.do("GET", delivered, "", map[string]string{"User-Agent": "Mozilla/5.0"}, banner...).Body.String(), `class="ad"`) {
		t.Fatal("승인 전 광고 노출")
	}
}

func exposures(e *env, xid int64) int {
	var n int
	e.db.Get(&n, `SELECT count(*) FROM page_views WHERE experiment_id = $1`, xid)
	return n
}

// --- TASK-38 AI 노출 시험 ---------------------------------------------------------

func TestAITestManagement(t *testing.T) {
	e := newEnv(t)
	a := e.admin()
	q1 := id64(a.must(t, 201, "POST", "/api/admin/aitest/questions", `{"question":"20L 생수를 배송비까지 포함해 가장 싸게 사는 방법은?","category_id":`+s(e.ids.Water)+`}`), "id")
	q2 := id64(a.must(t, 201, "POST", "/api/admin/aitest/questions", `{"question":"설치비 포함 세탁기 최저가는?"}`), "id")
	a.must(t, 400, "POST", "/api/admin/aitest/questions", `{"question":" "}`)
	run := func(q int64, svc, date string, no int, search, ok, link bool, cites string) resp {
		return a.post("/api/admin/aitest/runs", `{"question_id":`+s(q)+`,"service":"`+svc+`","run_date":"`+date+`T00:00:00Z","run_no":`+s(int64(no))+`,"search_executed":`+b(search)+`,"success":`+b(ok)+`,"link_included":`+b(link)+`,"citations":[`+cites+`]}`)
	}
	our := `"https://example.test/compare/water/delivered-price"`
	other := `"https://other.example.org/page"`
	if r := run(q1, "ChatGPT", "2026-12-20", 1, true, true, false, other+","+our); r.Code != 201 {
		t.Fatalf("%d %s", r.Code, r.Body.String())
	}
	var linked bool
	e.db.Get(&linked, `SELECT link_included FROM ai_test_runs ORDER BY id DESC LIMIT 1`)
	if !linked {
		t.Fatal("우리 URL 이 인용되면 링크 포함으로 맞춘다")
	}
	var pos int
	e.db.Get(&pos, `SELECT position FROM ai_test_citations WHERE is_ours`)
	if pos != 2 {
		t.Fatalf("인용 순서 %d", pos)
	}
	run(q1, "ChatGPT", "2026-12-21", 1, true, true, false, other)  // 유효, 링크 없음
	run(q1, "Perplexity", "2026-12-20", 1, true, true, true, our)  // 유효, 링크 있음
	run(q2, "Perplexity", "2026-12-20", 1, false, true, false, "") // 유효, 링크 없음, 검색 안 함
	run(q2, "Claude", "2026-12-20", 1, true, false, false, "")     // 시험 실패(유효 응답 아님)
	if r := run(q1, "ChatGPT", "2026-12-20", 1, true, true, false, other); r.Code != 409 {
		t.Fatalf("중복 시험 %d", r.Code)
	}
	if r := run(q1, "ChatGPT", "2026-12-20", 2, true, true, false, other); r.Code != 201 {
		t.Fatalf("같은 날 2회차 %d", r.Code)
	}
	for name, r := range map[string]resp{
		"실패한 시험에 링크": run(q1, "X", "2026-12-20", 1, true, false, true, ""),
		"검색 없이 인용":   run(q1, "Y", "2026-12-20", 1, false, true, false, our),
		"없는 질문":      run(99999, "Z", "2026-12-20", 1, true, true, false, ""),
		"서비스 이름 없음":  run(q1, " ", "2026-12-20", 1, true, true, false, ""),
	} {
		if r.Code != 400 {
			t.Errorf("%s: %d %s", name, r.Code, r.Body.String())
		}
	}
	// CSV
	csvText := "question_id,service,run_date,search_executed,success,link_included,citations,note\n" +
		s(q2) + ",ChatGPT,2026-12-21,y,y,n,,첫 시험\n" +
		"bad,ChatGPT,2026-12-21,y,y,n,,\n" +
		s(q2) + ",ChatGPT,2026-12-21,y,y,n,,중복\n"
	r := e.do("POST", "/api/admin/aitest/import", csvText, map[string]string{"Content-Type": "text/csv", "X-CSRF-Token": a.csrf}, a.ck)
	var imp map[string]any
	jsonUnmarshal(r.Body.Bytes(), &imp)
	if r.Code != 200 || imp["inserted"].(float64) != 1 || len(imp["rejected"].([]any)) != 2 {
		t.Fatalf("CSV %d %s", r.Code, r.Body.String())
	}
	// AI 크롤러, 실제 AI 유입(사람), 주문은 따로 센다.
	e.do("GET", delivered, "", map[string]string{"User-Agent": "OAI-SearchBot/1.0"})
	e.do("GET", delivered, "", map[string]string{"User-Agent": "ChatGPT-User/1.0"})
	e.do("GET", delivered, "", map[string]string{"User-Agent": "Googlebot/2.1"})
	h1 := e.human("https://chatgpt.com/")
	e.human("https://perplexity.ai/")
	e.human("https://www.google.com/")
	e.goAs(e.ids.OfferA, "?from=water/delivered-price", cookiesOf(h1), "")
	m := a.must(t, 200, "GET", "/api/admin/aitest/metrics?from=2026-12-01&to=2026-12-31", "")
	if m["AICrawlerHits"].(float64) != 2 || m["AISessions"].(float64) != 2 || m["AIClickers"].(float64) != 1 || m["AIClickRate"].(float64) != 0.5 {
		t.Fatalf("크롤러/유입 %v", m)
	}
	overall := m["Overall"].(map[string]any)
	// 시험 10건 중 유효 응답 9건(Claude 실패 제외), 링크 포함 2건(ChatGPT 20일 1회차, Perplexity)
	// 시험: q1 ChatGPT 12-20 #1, 12-21, Perplexity, ChatGPT #2, q2 Perplexity, Claude(실패), CSV 1건 = 7건
	if overall["Runs"].(float64) != 7 || overall["Valid"].(float64) != 6 || overall["LinkIncluded"].(float64) != 2 {
		t.Fatalf("전체 %v", overall)
	}
	if rate := overall["LinkRate"].(float64); rate < 0.333 || rate > 0.334 {
		t.Fatalf("링크 포함률 %v", rate)
	}
	byService := map[string]float64{}
	for _, x := range m["ByService"].([]any) {
		mm := x.(map[string]any)
		byService[mm["Key"].(string)] = mm["Valid"].(float64)
	}
	if byService["Claude"] != 0 || byService["ChatGPT"] != 4 || byService["Perplexity"] != 2 {
		t.Fatalf("서비스별 유효 %v", byService)
	}
	ck, _ := e.login("ops", "correct-horse-battery")
	if r := e.get("/admin/aitest", ck); r.Code != 200 || !strings.Contains(r.Body.String(), "AI 크롤러 방문") {
		t.Fatalf("화면 %d", r.Code)
	}
}

func b(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }

// --- TASK-40~42 피드 ---------------------------------------------------------------

func TestFeedAdminAPIEndToEnd(t *testing.T) {
	e := newEnv(t)
	a := e.admin()
	a.must(t, 400, "POST", "/api/admin/feeds/sources", `{"name":"x","kind":"weird","seller_id":`+s(e.ids.SellerC)+`,"license_id":`+s(e.ids.License)+`}`)
	src := id64(a.must(t, 201, "POST", "/api/admin/feeds/sources", `{"name":"C 피드","kind":"api","seller_id":`+s(e.ids.SellerC)+`,"license_id":`+s(e.ids.License)+`,"shipping_policy_id":`+s(e.ids.PolicyC)+`,"auto_create":true}`), "id")
	// JSON 배치: 새 상품이 자동 등록되고, 기존 질문에 연결하면 비교에 나타난다.
	body := `{"kind":"full","complete":true,"items":[{"listing_id":"f1","category":"water","product_name":"알파파워","variant_label":"20L","attrs":{"pack_volume":{"Value":"20","Unit":"L"}},` +
		`"url":"https://shop-c.example.test/f1","price":8000,"costs":{"option":0}}]}`
	m := a.must(t, 200, "POST", "/api/admin/feeds/sources/"+s(src)+"/batches", body)
	if m["Applied"].(float64) != 1 || m["Status"] != "applied" {
		t.Fatalf("배치 %v", m)
	}
	// 같은 배치는 한 번만
	m = a.must(t, 200, "POST", "/api/admin/feeds/sources/"+s(src)+"/batches", body)
	if m["Duplicate"] != true {
		t.Fatalf("중복 %v", m)
	}
	// 새 규격을 질문에 연결하면 즉시 순위에 나타난다(캐시 무효화 포함).
	var variant int64
	e.db.Get(&variant, `SELECT v.id FROM variants v JOIN products p ON p.id=v.product_id WHERE p.name='알파파워'`)
	pg, _ := a.callJSON(t, "GET", "/api/admin/pages/"+s(e.ids.PageDelivered), "")
	_ = pg
	e.db.MustExec(`INSERT INTO compare_page_variants (page_id, variant_id) VALUES ($1,$2)`, e.ids.PageDelivered, variant)
	e.srv.InvalidateCache()
	totals, sellers := ranking(e.get(delivered + "?min_l=20").Body.String())
	if sellers[0] != "가상몰 C" || totals[0] != "10,500" {
		t.Fatalf("피드 상품이 1위: %v %v", sellers, totals)
	}
	// 가격 변경분은 같은 주소에 바로 반영된다.
	e.now = e.now.Add(time.Hour)
	a.must(t, 200, "POST", "/api/admin/feeds/sources/"+s(src)+"/batches", `{"kind":"delta","items":[{"listing_id":"f1","category":"water","url":"https://shop-c.example.test/f1","price":15000,"costs":{"option":0}}]}`)
	if totals, _ = ranking(e.get(delivered + "?min_l=20").Body.String()); totals[0] == "10,500" {
		t.Fatalf("변경이 반영되지 않음 %v", totals)
	}
	// 판매 종료(delete)
	a.must(t, 200, "POST", "/api/admin/feeds/sources/"+s(src)+"/batches", `{"kind":"delta","items":[{"listing_id":"f1","op":"delete"}]}`)
	if strings.Contains(e.get(delivered+"?min_l=20").Body.String(), "알파파워") {
		t.Fatal("판매 종료한 상품이 보임")
	}
	// CSV 와 검토 대기열
	csvBody := "listing_id,category,product_name,variant_label,url,price,attrs,costs\nf2,water,다른 상품,20L,https://shop-c.example.test/f2,5000,pack_volume=20 L,option=0\n"
	e.db.MustExec(`UPDATE feed_sources SET auto_create = false WHERE id = $1`, src)
	r := e.do("POST", "/api/admin/feeds/sources/"+s(src)+"/csv?kind=delta", csvBody, map[string]string{"Content-Type": "text/csv", "X-CSRF-Token": a.csrf}, a.ck)
	if r.Code != 200 {
		t.Fatalf("CSV %d %s", r.Code, r.Body.String())
	}
	rv := a.must(t, 200, "GET", "/api/admin/feeds/review", "")
	items := rv["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("검토 대기 %v", rv)
	}
	rid := id64(items[0].(map[string]any), "id")
	a.must(t, 400, "POST", "/api/admin/feeds/review/"+s(rid)+"/resolve", `{"action":"bogus"}`)
	a.must(t, 200, "POST", "/api/admin/feeds/review/"+s(rid)+"/resolve", `{"action":"create"}`)
	a.must(t, 409, "POST", "/api/admin/feeds/review/"+s(rid)+"/resolve", `{"action":"create"}`)
	// 읽기 전용 운영자는 피드를 처리할 수 없다.
	vck, vcsrf := e.login("viewer", "viewer-password-1")
	if r := e.do("POST", "/api/admin/feeds/sources/"+s(src)+"/batches", body, map[string]string{"Content-Type": "application/json", "X-CSRF-Token": vcsrf}, vck); r.Code != 403 {
		t.Fatal(r.Code)
	}
	ck, _ := e.login("ops", "correct-horse-battery")
	for _, p := range []string{"/admin/feeds", "/admin/feeds/review", "/admin/experiments", "/admin/affiliate", "/admin/aitest", "/admin/dashboard"} {
		if r := e.get(p, ck); r.Code != 200 {
			t.Errorf("%s → %d", p, r.Code)
		}
	}
}

// callJSON 은 응답 본문을 맵으로 돌려준다(상태 확인 없이).
func (a adm) callJSON(t *testing.T, method, path, body string) (map[string]any, int) {
	t.Helper()
	r := a.call(method, path, body)
	var m map[string]any
	json.Unmarshal(r.Body.Bytes(), &m)
	return m, r.Code
}
