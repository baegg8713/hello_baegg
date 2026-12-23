package web

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// --- 도우미 ----------------------------------------------------------------

type adm struct {
	e    *env
	ck   *http.Cookie
	csrf string
}

func (e *env) admin() adm {
	ck, csrf := e.login("ops", "correct-horse-battery")
	return adm{e, ck, csrf}
}

func (a adm) call(method, path, body string) resp {
	return a.e.do(method, path, body, map[string]string{"Content-Type": "application/json", "X-CSRF-Token": a.csrf}, a.ck)
}

func (a adm) post(path, body string) resp { return a.call("POST", path, body) }

func (a adm) must(t *testing.T, want int, method, path, body string) map[string]any {
	t.Helper()
	r := a.call(method, path, body)
	if r.Code != want {
		t.Fatalf("%s %s → %d (want %d): %s", method, path, r.Code, want, r.Body.String())
	}
	var m map[string]any
	json.Unmarshal(r.Body.Bytes(), &m)
	return m
}

func id64(m map[string]any, key string) int64 {
	if f, ok := m[key].(float64); ok {
		return int64(f)
	}
	return 0
}

func s(n int64) string { return strconv.FormatInt(n, 10) }

// --- TASK-19 원천 권한 ---------------------------------------------------------

func TestLicenseValidationAndStoreForbidden(t *testing.T) {
	e := newEnv(t)
	a := e.admin()
	// 근거 없이 허용할 수 없다.
	a.must(t, 400, "POST", "/api/admin/sources", `{"name":"근거 없음","allow_store":true,"ttl_seconds":3600}`)
	// 저장이 금지되면 재게시·광고도 허용할 수 없다.
	a.must(t, 400, "POST", "/api/admin/sources", `{"name":"모순","allow_store":false,"allow_ads":true,"ttl_seconds":3600}`)
	forbid := id64(a.must(t, 200, "POST", "/api/admin/sources", `{"name":"저장 금지","allow_store":false,"ttl_seconds":3600}`), "id")
	body := func(lic int64) string {
		return `{"category":"water","product_name":"가상 생수","variant_label":"20L","attrs":{"pack_volume":{"Value":"20","Unit":"L"}},` +
			`"seller_id":` + s(e.ids.SellerC) + `,"source_license_id":` + s(lic) + `,"url":"https://shop-c.example.test/x","price":9000,"external_listing_id":"lic-test"}`
	}
	r := a.post("/api/admin/offers", body(forbid))
	if r.Code != 400 || !strings.Contains(r.Body.String(), "저장이 허용되지 않아") {
		t.Fatalf("저장 금지 원천 %d %s", r.Code, r.Body.String())
	}
	var n int
	e.db.Get(&n, `SELECT count(*) FROM offers WHERE external_listing_id = 'lic-test'`)
	if n != 0 {
		t.Fatal("저장 금지 원천의 데이터가 등록됨")
	}
	// 존재하지 않는 원천
	if r := a.post("/api/admin/offers", body(99999)); r.Code != 400 {
		t.Fatalf("없는 원천 %d", r.Code)
	}
	// 철회된 원천에는 등록할 수 없다.
	ok := id64(a.must(t, 200, "POST", "/api/admin/sources", `{"name":"허용","allow_store":true,"allow_republish":true,"allow_rerank":true,"ttl_seconds":3600,"evidence":"계약서","confirmed_on":"2026-12-01T00:00:00Z"}`), "id")
	if r := a.post("/api/admin/offers", body(ok)); r.Code != 201 {
		t.Fatalf("허용 원천 등록 %d %s", r.Code, r.Body.String())
	}
	a.must(t, 400, "POST", "/api/admin/sources/"+s(ok)+"/revoke", `{"reason":""}`)
	a.must(t, 200, "POST", "/api/admin/sources/"+s(ok)+"/revoke", `{"reason":"계약 종료"}`)
	if r := a.post("/api/admin/offers", strings.Replace(body(ok), "lic-test", "lic-test2", 1)); r.Code != 400 || !strings.Contains(r.Body.String(), "철회") {
		t.Fatalf("철회 원천 등록 %d %s", r.Code, r.Body.String())
	}
	// 변경 이력
	var actions []string
	e.db.Select(&actions, `SELECT action FROM audit_logs WHERE entity='license' AND entity_id=$1 ORDER BY id`, ok)
	if len(actions) != 2 || actions[0] != "license.create" || actions[1] != "license.revoke" {
		t.Fatalf("원천 변경 이력 %v", actions)
	}
}

// 권한 철회 시: HTML, JSON-LD, 공개 API, 구매 링크, 캐시에서 모두 즉시 사라진다. 복구하면 돌아온다.
func TestLicenseRevokeRemovesEverywhere(t *testing.T) {
	e := newEnv(t)
	a := e.admin()
	// B 만 별도 원천을 쓰도록 분리한다.
	var lic2 int64
	e.db.Get(&lic2, `INSERT INTO source_licenses (name, allow_store, allow_republish, allow_rerank, allow_ads, ttl_seconds, attribution, evidence, confirmed_on)
		VALUES ('B 전용', true, true, true, true, 86400, 'B 출처', '계약', now()) RETURNING id`)
	e.db.MustExec(`UPDATE offers SET source_license_id = $1 WHERE id = $2`, lic2, e.ids.OfferB)
	e.srv.InvalidateCache()

	url := delivered + "?min_l=24"
	before := e.get(url).Body.String()
	if !strings.Contains(before, "가상몰 B") || !strings.Contains(before, "B 출처") {
		t.Fatal("철회 전에는 B 가 보여야 함")
	}
	apiBefore := e.get("/api/compare/water/delivered-price?min_l=24").Body.String()
	if !strings.Contains(apiBefore, "가상몰 B") {
		t.Fatal("API 에 B 가 보여야 함")
	}
	goB := "/go/" + s(e.ids.OfferB) + "?from=water/delivered-price&min_l=24"
	if g := e.get(goB); g.Code != http.StatusFound {
		t.Fatalf("철회 전 이동 %d", g.Code)
	}

	a.must(t, 200, "POST", "/api/admin/sources/"+s(lic2)+"/revoke", `{"reason":"계약 해지"}`)

	for name, body := range map[string]string{
		"HTML": e.get(url).Body.String(), "API": e.get("/api/compare/water/delivered-price?min_l=24").Body.String(),
	} {
		for _, secret := range []string{"가상몰 B", "14,400", "14400", "B 출처", "water24", "/go/" + s(e.ids.OfferB)} {
			if strings.Contains(body, secret) {
				t.Fatalf("%s 에 철회된 데이터 %q 가 남음", name, secret)
			}
		}
	}
	// JSON-LD 도 같은 HTML 안에 있으므로 위 검사에 포함된다. 구매 링크는 막힌다.
	g := e.get(goB)
	if g.Code != http.StatusGone || g.Header().Get("Location") != "" {
		t.Fatalf("철회 후 이동 %d", g.Code)
	}
	// 공개 결과가 즉시 다시 계산되어 버전이 바뀌었다.
	var ver int
	e.db.Get(&ver, `SELECT version FROM compare_pages WHERE id = $1`, e.ids.PageDelivered)
	if ver < 2 {
		t.Fatalf("결과 버전 %d", ver)
	}

	a.must(t, 200, "POST", "/api/admin/sources/"+s(lic2)+"/revoke", `{"reason":"재계약","restore":true}`)
	if !strings.Contains(e.get(url).Body.String(), "가상몰 B") {
		t.Fatal("복구 뒤에는 다시 보여야 함")
	}
}

// 광고가 금지된 원천이 있는 페이지에서는 광고를 노출하지 않는다.
func TestAdsDisabledWhenSourceForbidsAds(t *testing.T) {
	e := newEnv(t)
	e.srv.Cfg.AdsActive = true
	e.srv.adsOverride = "banner"
	defer func() { e.srv.adsOverride = "" }()
	if !strings.Contains(e.get(delivered).Body.String(), `class="ad"`) {
		t.Fatal("광고가 허용된 원천에서는 광고 실험 그룹에 광고가 보여야 함")
	}
	e.db.MustExec(`UPDATE source_licenses SET allow_ads = false`)
	e.srv.InvalidateCache()
	if strings.Contains(e.get(delivered).Body.String(), `class="ad"`) {
		t.Fatal("광고 금지 원천이 포함된 페이지에서는 광고를 노출하면 안 됨")
	}
}

// --- TASK-20~22 속성·규격·상품군 판별 ----------------------------------------------

func TestAttributeValidationOnRegistration(t *testing.T) {
	e := newEnv(t)
	a := e.admin()
	reg := func(variant, attrs string) resp {
		return a.post("/api/admin/offers", `{"category":"water","product_name":"속성 시험","variant_label":"`+variant+`","attrs":`+attrs+`,"seller_id":`+s(e.ids.SellerC)+
			`,"source_license_id":`+s(e.ids.License)+`,"url":"https://shop-c.example.test/`+variant+`","price":5000,"external_listing_id":"`+variant+`"}`)
	}
	for name, attrs := range map[string]string{
		"필수 속성 누락":   `{"bottle_volume":{"Value":"500","Unit":"mL"}}`,
		"잘못된 단위":     `{"pack_volume":{"Value":"20","Unit":"kg"}}`,
		"허용되지 않은 단위": `{"pack_volume":{"Value":"20","Unit":"TB"}}`,
		"음수":         `{"pack_volume":{"Value":"-5","Unit":"L"}}`,
		"범위 초과":      `{"pack_volume":{"Value":"5000","Unit":"L"}}`,
		"정밀도 초과":     `{"pack_volume":{"Value":"0.0001","Unit":"L"}}`,
		"정의에 없는 속성":  `{"pack_volume":{"Value":"20","Unit":"L"},"color":{"Value":"red"}}`,
		"숫자 아님":      `{"pack_volume":{"Value":"abc","Unit":"L"}}`,
	} {
		if r := reg("v-"+strings.ReplaceAll(name, " ", "-"), attrs); r.Code != 400 {
			t.Errorf("%s: %d %s", name, r.Code, r.Body.String())
		}
	}
	if r := reg("정상", `{"pack_volume":{"Value":"1.5","Unit":"L"}}`); r.Code != 201 {
		t.Fatalf("정상 등록 %d %s", r.Code, r.Body.String())
	}
	var v int64
	e.db.Get(&v, `SELECT va.int_value FROM variant_attributes va JOIN variants x ON x.id=va.variant_id WHERE x.label='정상'`)
	if v != 1500 {
		t.Fatalf("기본 단위 mL 로 저장되어야 함: %d", v)
	}
}

// 500mL 40병을 찾는 질문에서 2L×10병은 총용량이 같아도 제외한다.
func TestSpecMismatchBottleVolume(t *testing.T) {
	e := newEnv(t)
	a := e.admin()
	// 총용량 20L, 병당 2L, 10병. 가격이 가장 싸다.
	r := a.post("/api/admin/offers", `{"category":"water","product_name":"가상 휴대용 생수 500mL","variant_label":"2L x 10병","attrs":{"pack_volume":{"Value":"20","Unit":"L"},`+
		`"bottle_volume":{"Value":"2","Unit":"L"},"bottles_per_pack":{"Value":"10","Unit":"병"}},"seller_id":`+s(e.ids.SellerB)+`,"source_license_id":`+s(e.ids.License)+
		`,"shipping_policy_id":`+s(e.ids.PolicyB)+`,"url":"https://shop-b.example.test/2l","price":1000,"external_listing_id":"2l","costs":[{"kind":"option","amount":0,"required":true}]}`)
	if r.Code != 201 {
		t.Fatalf("%d %s", r.Code, r.Body.String())
	}
	h := e.get("/compare/water/small-bottles").Body.String()
	if strings.Contains(h, "2L x 10병") {
		t.Fatal("병당 용량이 다른 규격이 500mL 질문에 들어옴")
	}
	totals, _ := ranking(h)
	if totals[0] != "11,200" {
		t.Fatalf("기존 순위가 바뀜: %v", totals)
	}
	// 같은 총용량 기준 질문에서는 이 규격이 가장 싸다(질문이 규격 조건을 정한다).
	if strings.Contains(e.get(delivered).Body.String(), "2L x 10병") {
		t.Fatal("직접 선택 방식 질문에는 연결하지 않은 규격이 들어오면 안 됨")
	}
}

// 상품군 판별은 NULL 이 아니라 질문의 계산 방식과 상품군 정보로 한다: 용량 속성이 있는 가전도, 설치비가 없는 생수도 올바르게 계산된다.
func TestCategoryTypeIsExplicitNotInferredFromNull(t *testing.T) {
	e := newEnv(t)
	var pt, rp string
	e.db.Get(&pt, `SELECT product_type FROM categories WHERE slug='washer'`)
	e.db.Get(&rp, `SELECT required_policies::text FROM categories WHERE slug='washer'`)
	if pt != "appliance" || !strings.Contains(rp, "installation") {
		t.Fatalf("명시적 상품군 정보: %s %s", pt, rp)
	}
	// 세탁기 규격에 용량 속성을 붙여도 생수 계산이 적용되지 않는다.
	a := e.admin()
	a.must(t, 200, "PUT", "/api/admin/categories/"+s(e.ids.Washer)+"/attributes", `[{"code":"model_code","required":true,"order":1},{"code":"brand","order":2},{"code":"pack_volume","order":3}]`)
	a.must(t, 200, "PUT", "/api/admin/variants/"+s(e.ids.WasherVariant), `{"label":"WX-100","attrs":{"model_code":{"Value":"WX-100"},"pack_volume":{"Value":"20","Unit":"L"}}}`)
	totals, sellers := ranking(e.get("/compare/washer/installed").Body.String())
	if totals[0] != "533,000" || sellers[0] != "가상몰 A" {
		t.Fatalf("속성이 있어도 가전 계산은 그대로: %v %v", totals, sellers)
	}
}

// --- TASK-23~25 배송·묶음·부가 비용 -------------------------------------------------

func TestShippingPolicyValidationAndVersions(t *testing.T) {
	e := newEnv(t)
	a := e.admin()
	bad := []string{
		`{"seller_id":` + s(e.ids.SellerA) + `,"name":"음수","per_order":-1,"per_unit":0,"per_box":0}`,
		`{"seller_id":` + s(e.ids.SellerA) + `,"name":"상자","per_order":0,"per_unit":0,"bundles_per_box":2}`,
		`{"seller_id":` + s(e.ids.SellerA) + `,"name":"무게","per_order":0,"per_unit":0,"per_box":0,"weight_step_g":500}`,
		`{"seller_id":` + s(e.ids.SellerA) + `,"name":"무료기준 0","per_order":0,"per_unit":0,"per_box":0,"free_over":0}`,
		`{"seller_id":99999,"name":"없는 판매처","per_order":0,"per_unit":0,"per_box":0}`,
		`{"seller_id":` + s(e.ids.SellerA) + `,"name":"","per_order":0,"per_unit":0,"per_box":0}`,
		`{"seller_id":` + s(e.ids.SellerA) + `,"name":"지역중복","per_order":0,"per_unit":0,"per_box":0,"regions":[{"region":"제주","deliverable":true,"surcharge":1},{"region":"제주","deliverable":true,"surcharge":2}]}`,
		`{"seller_id":` + s(e.ids.SellerA) + `,"name":"기간","per_order":0,"per_unit":0,"per_box":0,"valid_from":"2026-12-02T00:00:00Z","valid_to":"2026-12-01T00:00:00Z"}`,
	}
	for i, b := range bad {
		if r := a.post("/api/admin/shipping-policies", b); r.Code != 400 {
			t.Errorf("case %d: %d %s", i, r.Code, r.Body.String())
		}
	}
	// 다른 판매처의 정책을 판매 조건에 연결할 수 없다.
	r := a.post("/api/admin/offers", `{"category":"water","product_name":"가상 생수","variant_label":"20L","seller_id":`+s(e.ids.SellerC)+`,"source_license_id":`+s(e.ids.License)+
		`,"shipping_policy_id":`+s(e.ids.PolicyA)+`,"url":"https://shop-c.example.test/own","price":9000,"external_listing_id":"own"}`)
	if r.Code != 400 || !strings.Contains(r.Body.String(), "판매처의 것이 아닙니다") {
		t.Fatalf("소유 관계 %d %s", r.Code, r.Body.String())
	}
	var n int
	if err := e.db.Get(&n, `SELECT 1 FROM offers WHERE false`); err == nil {
		_ = n
	}
	// DB 수준에서도 막힌다(복합 외래 키).
	if _, err := e.db.Exec(`UPDATE offers SET shipping_policy_id = $1 WHERE id = $2`, e.ids.PolicyA, e.ids.OfferB); err == nil {
		t.Fatal("다른 판매처의 정책 연결이 DB 에서 허용됨")
	}

	// 새 버전: 이전 버전은 남고, 판매 조건은 새 버전을 즉시 따른다. 확인 이력은 당시 버전을 참조한다.
	before := e.get(delivered + "?min_l=20").Body.String()
	if t0, _ := ranking(before); t0[0] != "13,000" {
		t.Fatalf("변경 전 %v", t0)
	}
	e.now = e.now.Add(time.Hour)
	v2 := a.must(t, 201, "POST", "/api/admin/shipping-policies/"+s(e.ids.PolicyA)+"/versions", `{"name":"기본 배송","per_order":5000,"per_unit":0,"per_box":0}`)
	if v2["version"].(float64) != 2 {
		t.Fatalf("버전 %v", v2["version"])
	}
	if t0, _ := ranking(e.get(delivered + "?min_l=20").Body.String()); t0[0] != "14,400" {
		// A 는 이제 15,000 이라 B 가 1위
		t.Fatalf("새 배송비가 즉시 반영되지 않음: %v", t0)
	}
	hist := a.must(t, 200, "GET", "/api/admin/shipping-policies/"+s(e.ids.PolicyA)+"/history", "")
	items := hist["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("이력 %d", len(items))
	}
	var oldPer, validTo any
	e.db.QueryRow(`SELECT per_order, valid_to FROM shipping_policies WHERE id = $1`, e.ids.PolicyA).Scan(&oldPer, &validTo)
	if oldPer.(int64) != 3000 || validTo == nil {
		t.Fatalf("이전 버전은 덮어쓰지 않고 종료만 표시: %v %v", oldPer, validTo)
	}
	// 확인 이력은 확인 당시 정책 행을 참조한다.
	a.must(t, 200, "POST", "/api/admin/offers/"+s(e.ids.OfferA)+"/verify", `{"price":10000}`)
	var pols []int64
	e.db.Select(&pols, `SELECT shipping_policy_id FROM offer_observations WHERE offer_id=$1 ORDER BY observed_at, id`, e.ids.OfferA)
	if len(pols) < 2 || pols[0] != e.ids.PolicyA || pols[len(pols)-1] == e.ids.PolicyA {
		t.Fatalf("확인 이력의 정책 참조 %v", pols)
	}
	// 정책을 끄면 그 정책을 쓰는 판매 조건은 배송비 미확인으로 제외된다.
	a.must(t, 200, "POST", "/api/admin/shipping-policies/"+s(e.ids.PolicyA)+"/active", `{"active":false}`)
	if h := e.get(delivered + "?min_l=20").Body.String(); !strings.Contains(h, "배송비 미확인") {
		t.Fatal("중지된 정책은 미확인으로 제외")
	}
}

// 같은 판매처·같은 묶음배송 그룹의 상품은 주문당 배송비를 한 번만 낸다(실제 DB 데이터).
func TestBundledShippingEndToEnd(t *testing.T) {
	e := newEnv(t)
	a := e.admin()
	pol := a.must(t, 201, "POST", "/api/admin/shipping-policies", `{"seller_id":`+s(e.ids.SellerC)+`,"name":"묶음배송","bundled":true,"per_order":3000,"per_unit":0,"per_box":0}`)
	pid := id64(pol, "id")
	var pages []int64
	e.db.Select(&pages, `SELECT id FROM compare_pages WHERE path = 'water/delivered-price'`)
	reg := func(label, ml string, price int) {
		r := a.post("/api/admin/offers", `{"category":"water","product_name":"가상 생수","variant_label":"`+label+`","attrs":{"pack_volume":{"Value":"`+ml+`","Unit":"L"}},"seller_id":`+s(e.ids.SellerC)+
			`,"source_license_id":`+s(e.ids.License)+`,"shipping_policy_id":`+s(pid)+`,"url":"https://shop-c.example.test/`+label+`","price":`+strconv.Itoa(price)+
			`,"external_listing_id":"`+label+`","costs":[{"kind":"option","amount":0,"required":true}],"page_ids":[`+s(pages[0])+`]}`)
		if r.Code != 201 {
			t.Fatalf("%d %s", r.Code, r.Body.String())
		}
	}
	reg("12L", "12", 6000)
	reg("8L", "8", 3500)
	h := e.get(delivered + "?min_l=20").Body.String()
	totals, sellers := ranking(h)
	if sellers[0] != "가상몰 C" || totals[0] != "12,500" {
		t.Fatalf("묶음배송 1위 %v %v", sellers, totals)
	}
	if !strings.Contains(h, "가상 생수 12L") || !strings.Contains(h, "가상 생수 8L") {
		t.Fatal("한 주문에 두 상품이 보여야 함")
	}
	// 배송비 행은 주문당 한 번만 나온다.
	row := regexpMust(`<tr class="shipping">[\s\S]*?</tr>`).FindAllString(strings.SplitN(h, "2위", 2)[0], -1)
	if len(row) != 1 || !strings.Contains(row[0], "3,000원") {
		t.Fatalf("배송비 행 %v", row)
	}
}

func TestRegionShippingAndInstallRegion(t *testing.T) {
	e := newEnv(t)
	a := e.admin()
	// 지역별 추가 배송비: 제주 +5,000, 울릉 배송 불가, 도서 미확인
	a.must(t, 201, "POST", "/api/admin/shipping-policies/"+s(e.ids.PolicyB)+"/versions", `{"name":"무료 배송","per_order":0,"per_unit":0,"per_box":0,"regions":[`+
		`{"region":"제주","deliverable":true,"surcharge":5000},{"region":"울릉","deliverable":false},{"region":"백령","deliverable":true}]}`)
	// 지역 입력이 있는 질문을 만든다(코드 변경 없이 설정만으로).
	pg := a.must(t, 201, "POST", "/api/admin/pages", `{"category_id":`+s(e.ids.Water)+`,"path":"water/by-region","question":"지역별 최저가","calculator":"min_requirement","selection":"explicit",`+
		`"params":{"target":{"param":"min_l","label":"최소 용량","unit":"L","default":24,"min":1,"max":1000},"region":{"param":"region","label":"지역"},"metric":["pack_volume"],"metric_unit":"L"},`+
		`"variant_ids":[`+s(variantOf(e, e.ids.OfferA))+`,`+s(variantOf(e, e.ids.OfferB))+`],"ads_allowed":true}`)
	a.must(t, 200, "POST", "/api/admin/pages/"+s(id64(pg, "id"))+"/publish", `{}`)
	base := "/compare/water/by-region?min_l=24"
	totals, sellers := ranking(e.get(base).Body.String())
	if sellers[0] != "가상몰 B" || totals[0] != "14,400" {
		t.Fatalf("지역 없음 %v %v", sellers, totals)
	}
	totals, _ = ranking(e.get(base + "&region=제주").Body.String())
	if totals[0] != "19,400" {
		t.Fatalf("제주 추가 배송비 포함 %v", totals)
	}
	h := e.get(base + "&region=울릉").Body.String()
	if !strings.Contains(h, "배송 불가 지역") {
		t.Fatal("배송 불가 지역 사유")
	}
	if _, sellers = ranking(h); sellers[0] == "가상몰 B" {
		t.Fatal("배송 불가 판매처가 순위에 있음")
	}
	h = e.get(base + "&region=백령").Body.String()
	if !strings.Contains(h, "지역별 배송비 미확인") {
		t.Fatal("추가 배송비 미확인 사유")
	}
	// 서로 다른 지역 입력이 서로의 캐시를 오염시키지 않는다.
	if t2, _ := ranking(e.get(base + "&region=제주").Body.String()); t2[0] != "19,400" {
		t.Fatal("캐시 오염")
	}
	if t3, _ := ranking(e.get(base).Body.String()); t3[0] != "14,400" {
		t.Fatal("캐시 오염(지역 없음)")
	}
}

func variantOf(e *env, offerID int64) int64 {
	var v int64
	e.db.Get(&v, `SELECT variant_id FROM offers WHERE id = $1`, offerID)
	return v
}

// 모델 불일치, 설치 지역 불일치, 필수 비용 미확인, 무료와 미확인의 구분.
func TestModelInstallRegionAndUnknownCosts(t *testing.T) {
	e := newEnv(t)
	a := e.admin()
	// 다른 모델(WX-200)의 판매 조건은 WX-100 질문에 들어오지 않는다.
	r := a.post("/api/admin/offers", `{"category":"washer","product_name":"가상 세탁기","variant_label":"WX-200","attrs":{"model_code":{"Value":"WX-200"}},"seller_id":`+s(e.ids.SellerC)+
		`,"source_license_id":`+s(e.ids.License)+`,"shipping_policy_id":`+s(e.ids.PolicyC)+`,"url":"https://shop-c.example.test/wx200","price":100000,"external_listing_id":"wx200",`+
		`"costs":[{"kind":"option","amount":0,"required":true},{"kind":"install","amount":1000}]}`)
	if r.Code != 201 {
		t.Fatalf("%d %s", r.Code, r.Body.String())
	}
	h := e.get("/compare/washer/installed").Body.String()
	if strings.Contains(h, "가상몰 C") || strings.Contains(h, "WX-200") {
		t.Fatal("모델이 다른 후보가 들어옴")
	}
	// 설치 지역: 질문에 지역 입력을 두고, A 의 설치 가능 지역을 서울로 한정한다.
	a.must(t, 200, "POST", "/api/admin/offers/"+s(e.ids.WasherOffers[0])+"/costs", `{"kind":"install","amount":30000,"region":"서울"}`)
	a.must(t, 200, "DELETE", "/api/admin/offers/"+s(e.ids.WasherOffers[0])+"/costs?kind=install&region=*", "")
	pg := a.must(t, 201, "POST", "/api/admin/pages", `{"category_id":`+s(e.ids.Washer)+`,"path":"washer/region-install","question":"지역 설치","calculator":"lowest_total","selection":"attribute",`+
		`"conditions":[{"attr":"model_code","op":"eq","value":"WX-100"}],"params":{"cost_kinds":["install"],"max_sellers":1,"region":{"param":"region","label":"설치 지역","options":["서울","부산"]}},"ads_allowed":true}`)
	a.must(t, 200, "POST", "/api/admin/pages/"+s(id64(pg, "id"))+"/publish", `{}`) // 지역 없음: B(설치 전지역)만 후보
	hs := e.get("/compare/washer/region-install?region=서울").Body.String()
	totals, sellers := ranking(hs)
	if sellers[0] != "가상몰 A" || totals[0] != "533,000" {
		t.Fatalf("서울 %v %v", sellers, totals)
	}
	hb := e.get("/compare/washer/region-install?region=부산").Body.String()
	if !strings.Contains(hb, "설치비 제공 지역 불일치") {
		t.Fatal("설치 지역 불일치 사유")
	}
	if _, sellers = ranking(hb); len(sellers) != 1 || sellers[0] != "가상몰 B" {
		t.Fatalf("부산은 B 만: %v", sellers)
	}
	if r := e.get("/compare/washer/region-install?region=대전"); r.Code != 400 {
		t.Fatalf("선택지 밖 지역 %d", r.Code)
	}
	// 무료(0)와 미확인(null) 은 다르다: B 의 설치비를 0 으로 확인하면 포함되고 순위가 오른다.
	a.must(t, 200, "POST", "/api/admin/offers/"+s(e.ids.WasherOffers[1])+"/verify", `{"costs":{"install":0}}`)
	totals, sellers = ranking(e.get("/compare/washer/region-install?region=부산").Body.String())
	if totals[0] != "520,000" || sellers[0] != "가상몰 B" {
		t.Fatalf("무료 설치 %v %v", totals, sellers)
	}
	a.must(t, 200, "POST", "/api/admin/offers/"+s(e.ids.WasherOffers[1])+"/verify", `{"costs":{"install":null}}`)
	if h := e.get("/compare/washer/region-install?region=부산").Body.String(); !strings.Contains(h, "설치비 미확인") {
		t.Fatal("null 은 미확인")
	}
}

func regexpMust(p string) *regexp.Regexp { return regexp.MustCompile(p) }

// --- 동시성·캐시 -----------------------------------------------------------------

func TestConcurrentVerifyKeepsConsistentHistory(t *testing.T) {
	e := newEnv(t)
	a := e.admin()
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			a.post("/api/admin/offers/"+s(e.ids.OfferA)+"/verify", `{"price":`+strconv.Itoa(9000+i*10)+`}`)
			e.get(delivered + "?min_l=20")
		}(i)
	}
	wg.Wait()
	// 변경 이력의 before→after 가 끊김 없이 이어져야 한다(잠금으로 직렬화됨).
	type row struct {
		Before, After []byte
	}
	var rows []row
	e.db.Select(&rows, `SELECT before, after FROM audit_logs WHERE action='offer.verify' AND entity_id=$1 ORDER BY id`, e.ids.OfferA)
	if len(rows) != 12 {
		t.Fatalf("이력 %d건", len(rows))
	}
	price := func(b []byte) float64 {
		var m map[string]any
		json.Unmarshal(b, &m)
		return m["price"].(float64)
	}
	prev := 10000.0
	for i, r := range rows {
		if price(r.Before) != prev {
			t.Fatalf("%d번째 이력의 변경 전 값 %v 이 이전 변경 후 %v 와 다름", i, price(r.Before), prev)
		}
		prev = price(r.After)
	}
	var cur float64
	e.db.Get(&cur, `SELECT price FROM offers WHERE id=$1`, e.ids.OfferA)
	if cur != prev {
		t.Fatal("최종 가격과 마지막 이력이 다름")
	}
	// 최종 화면은 최종 가격을 보여 준다.
	totals, _ := ranking(e.get(delivered + "?min_l=20").Body.String())
	want := comma(int64(cur) + 3000)
	if totals[0] != want {
		t.Fatalf("최종 화면 %v want %s", totals, want)
	}
}

func TestCacheKeyIgnoresArbitraryParams(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 30; i++ {
		e.get(delivered + "?utm_source=x" + strconv.Itoa(i) + "&junk=" + strconv.Itoa(i))
	}
	e.get(delivered)
	e.get(delivered + "?min_l=20")
	e.srv.cache.mu.Lock()
	n := len(e.srv.cache.entries)
	e.srv.cache.mu.Unlock()
	if n != 1 {
		t.Fatalf("기본 조건 캐시 항목 %d 개(1개여야 함)", n)
	}
	e.get(delivered + "?min_l=24")
	e.srv.cache.mu.Lock()
	n = len(e.srv.cache.entries)
	e.srv.cache.mu.Unlock()
	if n != 2 {
		t.Fatalf("조건이 다르면 별도 항목: %d", n)
	}
}

// 캐시를 끄고도(저장하지 않아도) 모든 기능이 같은 결과를 낸다.
func TestWorksWithoutCache(t *testing.T) {
	e := newEnv(t)
	e.srv.cache = &pageCache{entries: map[string]cacheEntry{}}
	e.srv.Cfg.DisableCache = true
	totals, _ := ranking(e.get(delivered + "?min_l=24").Body.String())
	if totals[0] != "14,400" {
		t.Fatal(totals)
	}
	e.srv.cache.mu.Lock()
	n := len(e.srv.cache.entries)
	e.srv.cache.mu.Unlock()
	if n != 0 {
		t.Fatal("캐시를 껐는데 저장됨")
	}
	if r := e.get(delivered); !strings.Contains(r.Header().Get("Cache-Control"), "no-cache") && !strings.Contains(r.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("Cache-Control=%q", r.Header().Get("Cache-Control"))
	}
}

// --- TASK-31 구매 링크 ------------------------------------------------------------

func TestGoKeepsConditionsAndValidates(t *testing.T) {
	e := newEnv(t)
	a := e.admin()
	goB := "/go/" + s(e.ids.OfferB)
	a.must(t, 200, "POST", "/api/admin/offers/"+s(e.ids.OfferB)+"/verify", `{"status":"sold_out"}`)
	g := e.get(goB + "?from=water/delivered-price&min_l=24&q=1&utm=zzz")
	if g.Code != http.StatusGone || !strings.Contains(g.Body.String(), `href="/compare/water/delivered-price?min_l=24"`) {
		t.Fatalf("비교 조건 유지 %d", g.Code)
	}
	// 존재하지 않는 판매 조건은 404, 요청 매개변수로 받은 외부 주소로는 가지 않는다.
	if r := e.get("/go/99999"); r.Code != 404 {
		t.Fatal(r.Code)
	}
	goA := "/go/" + s(e.ids.OfferA)
	for _, q := range []string{"?to=https://evil.example.org", "?redirect=//evil.example.org", "?url=http://evil"} {
		r := e.get(goA + q)
		if r.Header().Get("Location") != "https://shop-a.example.test/water20" {
			t.Fatalf("%s → %q", q, r.Header().Get("Location"))
		}
	}
	// 질문과 연결되지 않은 판매 조건 / 비공개 질문 / 재고 부족
	if r := e.get(goA + "?from=washer/installed"); r.Code != http.StatusGone {
		t.Fatalf("연결되지 않은 질문 %d", r.Code)
	}
	if r := e.get(goA + "?from=washer/stacking"); r.Code != http.StatusGone {
		t.Fatalf("비공개 질문 %d", r.Code)
	}
	if r := e.get(goA + "?from=nothing/here"); r.Code != http.StatusGone {
		t.Fatalf("없는 질문 %d", r.Code)
	}
	a.must(t, 200, "POST", "/api/admin/offers/"+s(e.ids.OfferA)+"/verify", `{"stock":2}`)
	if r := e.get(goA + "?from=water/delivered-price&min_l=40&q=3"); r.Code != http.StatusGone {
		t.Fatalf("재고 부족 %d", r.Code)
	}
	if r := e.get(goA + "?from=water/delivered-price&min_l=40&q=2"); r.Code != http.StatusFound {
		t.Fatalf("재고 충분 %d", r.Code)
	}
	// 필수 비용이 미확인으로 바뀌면 질문이 요구하는 경우 이동하지 않는다.
	a.must(t, 200, "POST", "/api/admin/offers/"+s(e.ids.WasherOffers[0])+"/verify", `{"costs":{"install":null}}`)
	if r := e.get("/go/" + s(e.ids.WasherOffers[0]) + "?from=washer/installed"); r.Code != http.StatusGone {
		t.Fatalf("설치비 미확인 %d", r.Code)
	}
	// 판매처 비활성
	a.must(t, 200, "PUT", "/api/admin/sellers/"+s(e.ids.SellerA), `{"name":"가상몰 A","domain":"shop-a.example.test","active":false}`)
	if r := e.get(goA); r.Code != http.StatusGone {
		t.Fatalf("비활성 판매처 %d", r.Code)
	}
}

// --- TASK-26·29 계산 방식과 질문 관리 --------------------------------------------------

func TestPageManagement(t *testing.T) {
	e := newEnv(t)
	a := e.admin()
	good := func(path, q string) string {
		return `{"category_id":` + s(e.ids.Water) + `,"path":"` + path + `","question":"` + q + `","calculator":"min_requirement","selection":"explicit","title_template":"{min_l}L 이상 질문",` +
			`"params":{"target":{"param":"min_l","label":"최소 용량","unit":"L","default":30,"min":1,"max":500},"metric":["pack_volume"],"metric_unit":"L"},"variant_ids":[` +
			s(variantOf(e, e.ids.OfferA)) + `,` + s(variantOf(e, e.ids.OfferB)) + `]}`
	}
	// 검증 실패
	for name, b := range map[string]string{
		"알 수 없는 계산 방식": strings.Replace(good("water/p1", "q"), "min_requirement", "magic", 1),
		"경로가 상품군과 다름":  good("washer/p1", "q"),
		"경로 형식":        good("Water/P 1", "q"),
		"지표 속성 없음":     strings.Replace(good("water/p1", "q"), `"metric":["pack_volume"]`, `"metric":[]`, 1),
		"단위 종류 불일치":    strings.Replace(good("water/p1", "q"), `"unit":"L"`, `"unit":"kg"`, 1),
		"제목 템플릿 자리표시자": strings.Replace(good("water/p1", "q"), "{min_l}", "{nope}", 1),
		"기본값 범위 밖":     strings.Replace(good("water/p1", "q"), `"default":30`, `"default":900`, 1),
		"질문 문구 없음":     good("water/p1", ""),
	} {
		if r := a.post("/api/admin/pages", b); r.Code != 400 {
			t.Errorf("%s: %d %s", name, r.Code, r.Body.String())
		}
	}
	id := id64(a.must(t, 201, "POST", "/api/admin/pages", good("water/p1", "새 질문")), "id")
	if r := a.post("/api/admin/pages", good("water/p1", "중복")); r.Code != 409 {
		t.Fatalf("경로 중복 %d", r.Code)
	}
	if e.get("/compare/water/p1").Code != 404 {
		t.Fatal("발행 전에는 비공개")
	}
	// 미리보기(공개 전)
	pv := a.must(t, 200, "GET", "/api/admin/pages/"+s(id)+"/preview?min_l=24", "")
	if pv["publish_check"] != "ok" {
		t.Fatalf("미리보기 %v", pv)
	}
	a.must(t, 200, "POST", "/api/admin/pages/"+s(id)+"/publish", `{}`)
	h := e.get("/compare/water/p1?min_l=24")
	if h.Code != 200 || !strings.Contains(h.Body.String(), "<h1>24L 이상 질문</h1>") || !strings.Contains(h.Body.String(), "<title>24L 이상 질문") {
		t.Fatal("제목·H1 이 입력값을 반영해야 함")
	}
	if !strings.Contains(h.Body.String(), "24L 이상") {
		t.Fatal("결론도 같은 조건")
	}
	// 공개 중인 질문의 경로는 바꿀 수 없고, 잘못된 수정은 저장되지 않는다.
	a.must(t, 400, "PUT", "/api/admin/pages/"+s(id), good("water/p2", "경로 변경"))
	a.must(t, 400, "PUT", "/api/admin/pages/"+s(id), strings.Replace(good("water/p1", "변경"), "min_requirement", "magic", 1))
	var q string
	e.db.Get(&q, `SELECT question FROM compare_pages WHERE id=$1`, id)
	if q != "새 질문" {
		t.Fatalf("실패한 수정이 저장됨: %q", q)
	}
	// 수정이 후보를 없애면(공개 검사 실패) 거부된다.
	if r := a.call("PUT", "/api/admin/pages/"+s(id), strings.Replace(good("water/p1", "변경"), `"variant_ids":[`+s(variantOf(e, e.ids.OfferA))+`,`+s(variantOf(e, e.ids.OfferB))+`]`, `"variant_ids":[]`, 1)); r.Code != 422 {
		t.Fatalf("후보 없는 공개 질문 수정 %d %s", r.Code, r.Body.String())
	}
	a.must(t, 200, "PUT", "/api/admin/pages/"+s(id), good("water/p1", "수정한 질문"))
	// 복제와 이력
	c := a.must(t, 201, "POST", "/api/admin/pages/"+s(id)+"/clone", `{"path":"water/p1-copy"}`)
	var pub bool
	e.db.Get(&pub, `SELECT published FROM compare_pages WHERE id=$1`, id64(c, "id"))
	if pub {
		t.Fatal("복제본은 비공개")
	}
	revs := a.must(t, 200, "GET", "/api/admin/pages/"+s(id)+"/revisions", "")["items"].([]any)
	if len(revs) < 3 {
		t.Fatalf("이력 %d", len(revs))
	}
	// 숫자만 바뀌는 조건은 새 페이지가 아니라 GET 매개변수다.
	if r := e.get("/compare/water/p1?min_l=9999"); r.Code != 400 {
		t.Fatalf("범위 밖 입력 %d", r.Code)
	}
}

func TestPageWithUnitPriceAndLowestTotalCalculators(t *testing.T) {
	e := newEnv(t)
	a := e.admin()
	pg := a.must(t, 201, "POST", "/api/admin/pages", `{"category_id":`+s(e.ids.Water)+`,"path":"water/unit-price","question":"리터당 가장 싼 곳은?","calculator":"unit_price","selection":"explicit",`+
		`"params":{"target":{"param":"min_l","label":"기준 용량","unit":"L","default":24,"min":1,"max":500},"metric":["pack_volume"],"metric_unit":"L"},"variant_ids":[`+
		s(variantOf(e, e.ids.OfferA))+`,`+s(variantOf(e, e.ids.OfferB))+`]}`)
	a.must(t, 200, "POST", "/api/admin/pages/"+s(id64(pg, "id"))+"/publish", `{}`)
	// 24L 기준: A 는 2묶음(40L) 23,000원 = 575원/L, B 는 1묶음(24L) 14,400원 = 600원/L. 단위당 가격은 실제 구매량 기준이다.
	var res map[string]any
	json.Unmarshal(e.get("/api/compare/water/unit-price").Body.Bytes(), &res)
	ranked := res["ranked"].([]any)
	top := ranked[0].(map[string]any)
	if res["calculator"] != "unit_price" || top["total_won"].(float64) != 23000 || top["unit_price_won"].(float64) != 575 || ranked[1].(map[string]any)["unit_price_won"].(float64) != 600 {
		t.Fatalf("%v", res)
	}
	h := e.get("/compare/water/unit-price").Body.String()
	if !strings.Contains(h, "단위당 가격이 가장 낮은 구성") || !strings.Contains(h, "L당 575원") {
		t.Fatal("단위당 가격 결론")
	}
}

// --- TASK-37 공개 API ------------------------------------------------------------

func TestPublicAPIMatchesHTMLAndOpenAPI(t *testing.T) {
	e := newEnv(t)
	for _, q := range []string{"?min_l=20", "?min_l=24", "?min_l=24&max_won=20000", ""} {
		htmlTotals, _ := ranking(e.get(delivered + q).Body.String())
		r := e.get("/api/compare/water/delivered-price" + q)
		if r.Code != 200 || !strings.HasPrefix(r.Header().Get("Content-Type"), "application/json") {
			t.Fatalf("%s: %d", q, r.Code)
		}
		var doc map[string]any
		if err := json.Unmarshal(r.Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		if errs := validateAgainst(openAPIDoc(), "Compare", doc); len(errs) > 0 {
			t.Fatalf("%s: OpenAPI 스키마 불일치: %v", q, errs)
		}
		ranked := doc["ranked"].([]any)
		if len(ranked) != len(htmlTotals) {
			t.Fatalf("%s: 항목 수 %d vs %d", q, len(ranked), len(htmlTotals))
		}
		for i, c := range ranked {
			want := strings.ReplaceAll(htmlTotals[i], ",", "")
			if got := strconv.FormatInt(int64(c.(map[string]any)["total_won"].(float64)), 10); got != want {
				t.Fatalf("%s: %d위 API %s != HTML %s", q, i+1, got, want)
			}
		}
		if doc["result_version"].(float64) < 1 || doc["next_expiry"] == nil {
			t.Fatalf("버전·만료 %v %v", doc["result_version"], doc["next_expiry"])
		}
	}
	// 오류 응답과 비공개
	for path, want := range map[string]int{
		"/api/compare/water/delivered-price?min_l=abc": 400, "/api/compare/water/nothing": 404, "/api/compare/washer/stacking": 404,
	} {
		r := e.get(path)
		var m map[string]any
		json.Unmarshal(r.Body.Bytes(), &m)
		if r.Code != want || m["error"] == nil {
			t.Fatalf("%s → %d %s", path, r.Code, r.Body.String())
		}
		if errs := validateAgainst(openAPIDoc(), "Error", m); len(errs) > 0 {
			t.Fatalf("Error 스키마 %v", errs)
		}
	}
	// 단일 구성과 조합이 구분되고, 구매 링크가 있다.
	var doc apiCompare
	json.Unmarshal(e.get("/api/compare/water/delivered-price?min_l=20").Body.Bytes(), &doc)
	if doc.Ranked[0].SellerCount != 1 || doc.Ranked[0].Orders[0].Lines[0].BuyURL == "" || !strings.HasPrefix(doc.Ranked[0].Orders[0].Lines[0].BuyURL, "https://example.test/go/") {
		t.Fatalf("%+v", doc.Ranked[0])
	}
	// OpenAPI 문서 자체
	r := e.get("/openapi.json")
	var spec map[string]any
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &spec) != nil || spec["openapi"] != "3.0.3" {
		t.Fatal("openapi.json")
	}
}

// 최소한의 JSON 스키마 검사기: required, type, items, $ref, nullable 만 지원한다.
func validateAgainst(spec map[string]any, schema string, v any) []string {
	schemas := spec["components"].(map[string]any)["schemas"].(map[string]any)
	var errs []string
	var walk func(path string, sch map[string]any, v any)
	walk = func(path string, sch map[string]any, v any) {
		if ref, ok := sch["$ref"].(string); ok {
			walk(path, schemas[strings.TrimPrefix(ref, "#/components/schemas/")].(map[string]any), v)
			return
		}
		if v == nil {
			if sch["nullable"] != true {
				errs = append(errs, path+": null 불가")
			}
			return
		}
		switch sch["type"] {
		case "object":
			m, ok := v.(map[string]any)
			if !ok {
				errs = append(errs, path+": 객체가 아님")
				return
			}
			if req, ok := sch["required"].([]string); ok {
				for _, k := range req {
					if _, has := m[k]; !has {
						errs = append(errs, path+"."+k+": 필수 필드 없음")
					}
				}
			}
			if props, ok := sch["properties"].(map[string]any); ok {
				for k, pv := range m {
					if ps, has := props[k]; has {
						walk(path+"."+k, ps.(map[string]any), pv)
					} else {
						errs = append(errs, path+"."+k+": 스키마에 없는 필드")
					}
				}
			}
			if ap, ok := sch["additionalProperties"].(map[string]any); ok {
				for k, pv := range m {
					walk(path+"."+k, ap, pv)
				}
			}
		case "array":
			a, ok := v.([]any)
			if !ok {
				errs = append(errs, path+": 배열이 아님")
				return
			}
			for i, it := range a {
				walk(path+"["+strconv.Itoa(i)+"]", sch["items"].(map[string]any), it)
			}
		case "string":
			str, ok := v.(string)
			if !ok {
				errs = append(errs, path+": 문자열이 아님")
				return
			}
			if sch["format"] == "date-time" {
				if _, err := time.Parse(time.RFC3339, str); err != nil {
					errs = append(errs, path+": date-time 아님")
				}
			}
		case "integer":
			f, ok := v.(float64)
			if !ok || f != float64(int64(f)) {
				errs = append(errs, path+": 정수가 아님")
			}
		case "boolean":
			if _, ok := v.(bool); !ok {
				errs = append(errs, path+": 불리언이 아님")
			}
		}
	}
	walk("$", schemas[schema].(map[string]any), v)
	return errs
}

// --- 화면 요구사항(JS 없음·모바일) --------------------------------------------------

func TestNoJavaScriptAndMobileReady(t *testing.T) {
	e := newEnv(t)
	for _, p := range []string{"/", delivered, "/compare/washer/installed", "/category/water", "/about/method"} {
		h := e.get(p).Body.String()
		if strings.Contains(h, "<script") && !strings.Contains(h, "application/ld+json") {
			t.Fatalf("%s: 스크립트 사용", p)
		}
		for _, bad := range []string{"<script src", "onclick=", "onchange=", "javascript:"} {
			if strings.Contains(h, bad) {
				t.Fatalf("%s: %q 포함", p, bad)
			}
		}
		if !strings.Contains(h, `<meta name="viewport" content="width=device-width, initial-scale=1">`) || !strings.Contains(h, `lang="ko"`) {
			t.Fatalf("%s: viewport/lang", p)
		}
	}
	h := e.get(delivered).Body.String()
	if !strings.Contains(h, `data-label="소계"`) || !strings.Contains(h, `data-label="배송"`) {
		t.Fatal("모바일 카드 레이아웃용 data-label")
	}
	css := e.get("/static/site.css").Body.String()
	if !strings.Contains(css, "@media (max-width:640px)") || !strings.Contains(css, "attr(data-label)") {
		t.Fatal("모바일 CSS")
	}
	if r := e.get("/static/site.css"); r.Code != 200 {
		t.Fatal(r.Code)
	}
}

// --- 관리자 화면·API 스모크 --------------------------------------------------------

func TestAdminScreensRender(t *testing.T) {
	e := newEnv(t)
	ck, _ := e.login("ops", "correct-horse-battery")
	for _, p := range []string{"/admin", "/admin/offers", "/admin/offers?q=생수&expired=0&status=active", "/admin/offers/new", "/admin/offers/new?category_id=" + s(e.ids.Water) + "&seller_id=" + s(e.ids.SellerA),
		"/admin/offers/" + s(e.ids.OfferA), "/admin/sources", "/admin/sources?edit=" + s(e.ids.License), "/admin/shipping", "/admin/shipping?id=" + s(e.ids.PolicyA),
		"/admin/sellers", "/admin/categories", "/admin/categories?edit=" + s(e.ids.Water), "/admin/products", "/admin/products?q=가상&active=1",
		"/admin/pages", "/admin/pages/new?category_id=" + s(e.ids.Water), "/admin/pages/" + s(e.ids.PageDelivered), "/admin/pages/" + s(e.ids.PageDelivered) + "?preview=1",
		"/admin/audit", "/admin/audit?entity=offer&id=" + s(e.ids.OfferA), "/admin/queue", "/admin/report"} {
		r := e.get(p, ck)
		if r.Code != 200 {
			t.Errorf("%s → %d\n%s", p, r.Code, firstLines(r.Body.String(), 3))
		}
	}
	var pid int64
	e.db.Get(&pid, `SELECT id FROM products LIMIT 1`)
	if r := e.get("/admin/products/"+s(pid), ck); r.Code != 200 {
		t.Errorf("상품 상세 %d", r.Code)
	}
	// 목록 검색·페이지네이션
	a := e.admin()
	m := a.must(t, 200, "GET", "/api/admin/offers?per_page=3&page=2", "")
	if len(m["items"].([]any)) != 3 || m["total"].(float64) != 7 || m["page"].(float64) != 2 {
		t.Fatalf("페이지네이션 %v", m)
	}
	m = a.must(t, 200, "GET", "/api/admin/offers?q=세탁기", "")
	if m["total"].(float64) != 2 {
		t.Fatalf("검색 %v", m["total"])
	}
	m = a.must(t, 200, "GET", "/api/admin/products?q=%25&per_page=50", "")
	if m["total"].(float64) != 0 {
		t.Fatalf("LIKE 이스케이프 %v", m["total"])
	}
	// 읽기 전용 운영자는 쓰기 화면의 폼이 없고, API 쓰기는 거부된다.
	vck, vcsrf := e.login("viewer", "viewer-password-1")
	if h := e.get("/admin/sources", vck).Body.String(); strings.Contains(h, "원천 등록") {
		t.Fatal("읽기 전용에 쓰기 폼이 보임")
	}
	if r := e.do("POST", "/api/admin/sellers", `{"name":"x","domain":"x.example.com"}`, map[string]string{"Content-Type": "application/json", "X-CSRF-Token": vcsrf}, vck); r.Code != 403 {
		t.Fatalf("읽기 전용 쓰기 %d", r.Code)
	}
}

func firstLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, "\n")
}

// 상품·상품군·속성·판매처 관리 API
func TestCatalogAdminAPI(t *testing.T) {
	e := newEnv(t)
	a := e.admin()
	// 속성 정의: 새 속성을 코드 변경 없이 추가
	a.must(t, 400, "POST", "/api/admin/attributes", `{"code":"Bad Code","name":"x","data_type":"string"}`)
	a.must(t, 400, "POST", "/api/admin/attributes", `{"code":"cap","name":"용량","data_type":"int"}`)
	a.must(t, 400, "POST", "/api/admin/attributes", `{"code":"cap","name":"용량","data_type":"int","dimension":"volume","allowed_units":["kg"]}`)
	a.must(t, 200, "POST", "/api/admin/attributes", `{"code":"cap_x","name":"용량","data_type":"int","dimension":"data_decimal","allowed_units":["GB","TB"],"min_value":1}`)
	a.must(t, 409, "POST", "/api/admin/attributes", `{"code":"cap_x","name":"용량","data_type":"int","dimension":"data_decimal"}`)
	// 상품군
	a.must(t, 400, "POST", "/api/admin/categories", `{"slug":"Bad Slug","name":"x","ttl_seconds":3600}`)
	a.must(t, 400, "POST", "/api/admin/categories", `{"slug":"ok","name":"x","ttl_seconds":10}`)
	a.must(t, 400, "POST", "/api/admin/categories", `{"slug":"ok","name":"x","ttl_seconds":3600,"product_type":"weird"}`)
	cid := id64(a.must(t, 201, "POST", "/api/admin/categories", `{"slug":"ssd-test","name":"SSD","ttl_seconds":3600,"product_type":"component"}`), "id")
	a.must(t, 409, "POST", "/api/admin/categories", `{"slug":"ssd-test","name":"SSD","ttl_seconds":3600}`)
	a.must(t, 400, "PUT", "/api/admin/categories/"+s(cid), `{"slug":"renamed","name":"SSD","ttl_seconds":3600}`) // 코드 변경 불가
	a.must(t, 400, "PUT", "/api/admin/categories/"+s(cid)+"/attributes", `[{"code":"nope"}]`)
	a.must(t, 200, "PUT", "/api/admin/categories/"+s(cid)+"/attributes", `[{"code":"cap_x","required":true,"order":1},{"code":"brand","order":2}]`)
	// 상품·규격
	pid := id64(a.must(t, 201, "POST", "/api/admin/products", `{"category_id":`+s(cid)+`,"name":"테스트 SSD","brand":"X"}`), "id")
	a.must(t, 409, "POST", "/api/admin/products", `{"category_id":`+s(cid)+`,"name":"테스트 SSD"}`)
	a.must(t, 400, "POST", "/api/admin/products/"+s(pid)+"/variants", `{"label":"2TB","attrs":{}}`) // 필수 속성 누락
	vid := id64(a.must(t, 201, "POST", "/api/admin/products/"+s(pid)+"/variants", `{"label":"2TB","attrs":{"cap_x":{"Value":"2","Unit":"TB"}}}`), "id")
	a.must(t, 409, "POST", "/api/admin/products/"+s(pid)+"/variants", `{"label":"2TB","attrs":{"cap_x":{"Value":"2","Unit":"TB"}}}`)
	vs := a.must(t, 200, "GET", "/api/admin/products/"+s(pid)+"/variants", "")["items"].([]any)
	if vs[0].(map[string]any)["attrs"].([]any)[0].(map[string]any)["text"] != "2TB" {
		t.Fatalf("표시 단위 %v", vs)
	}
	// 값이 저장된 속성은 상품군에서 뺄 수 없다. 코드·자료형 변경도 불가.
	a.must(t, 400, "PUT", "/api/admin/categories/"+s(cid)+"/attributes", `[{"code":"brand"}]`)
	a.must(t, 400, "PUT", "/api/admin/attributes/"+s(attrID(e, "cap_x")), `{"code":"cap_x","name":"용량","data_type":"string"}`)
	// 비활성화(삭제하지 않는다)
	a.must(t, 200, "PUT", "/api/admin/variants/"+s(vid), `{"label":"2TB","attrs":{"cap_x":{"Value":"2","Unit":"TB"}},"active":false}`)
	a.must(t, 200, "PUT", "/api/admin/products/"+s(pid), `{"name":"테스트 SSD","brand":"Y","active":false}`)
	var act bool
	e.db.Get(&act, `SELECT active FROM products WHERE id=$1`, pid)
	if act {
		t.Fatal("비활성화 되어야 함")
	}
	// 공개 질문이 있는 상품군은 비활성화할 수 없다.
	a.must(t, 400, "PUT", "/api/admin/categories/"+s(e.ids.Water), `{"slug":"water","name":"생수","ttl_seconds":43200,"product_type":"consumable","active":false}`)
	// 판매처
	a.must(t, 400, "POST", "/api/admin/sellers", `{"name":"x","domain":"not a domain"}`)
	a.must(t, 409, "POST", "/api/admin/sellers", `{"name":"중복","domain":"shop-a.example.test"}`)
	a.must(t, 400, "PUT", "/api/admin/sellers/"+s(e.ids.SellerA), `{"name":"A","domain":"changed.example.test"}`) // 판매 조건이 있어 도메인 변경 불가
}

func attrID(e *env, code string) int64 {
	var id int64
	e.db.Get(&id, `SELECT id FROM attribute_definitions WHERE code=$1`, code)
	return id
}

var _ = context.Background

// 서버 캐시가 데이터 변경 뒤에도 이전 결과를 내보내지 않는다: 규격·판매처·질문 조건·권한이 바뀌는 모든 경로.
func TestCacheInvalidationOnEveryDataChange(t *testing.T) {
	e := newEnv(t)
	a := e.admin()
	top := func(q string) string {
		totals, sellers := ranking(e.get(delivered + q).Body.String())
		if len(totals) == 0 {
			return "(없음)"
		}
		return sellers[0] + " " + totals[0]
	}
	if got := top("?min_l=24"); got != "가상몰 B 14,400" {
		t.Fatal(got) // 캐시에 올린다
	}
	// 1) 규격 변경: B 의 용량이 12L 가 되면 24L 를 한 묶음으로 못 채운다(A 두 묶음 23,000원 1위)
	vB := variantOf(e, e.ids.OfferB)
	a.must(t, 200, "PUT", "/api/admin/variants/"+s(vB), `{"label":"24L","attrs":{"pack_volume":{"Value":"12","Unit":"L"}}}`)
	if got := top("?min_l=24"); got == "가상몰 B 14,400" {
		t.Fatalf("규격 변경 뒤에도 이전 결과: %s", got)
	}
	a.must(t, 200, "PUT", "/api/admin/variants/"+s(vB), `{"label":"24L","attrs":{"pack_volume":{"Value":"24","Unit":"L"}}}`)
	if got := top("?min_l=24"); got != "가상몰 B 14,400" {
		t.Fatal(got)
	}
	// 2) 판매처 비활성
	a.must(t, 200, "PUT", "/api/admin/sellers/"+s(e.ids.SellerB), `{"name":"가상몰 B","domain":"shop-b.example.test","active":false}`)
	if got := top("?min_l=24"); strings.HasPrefix(got, "가상몰 B") {
		t.Fatalf("판매처 비활성 뒤에도 보임: %s", got)
	}
	a.must(t, 200, "PUT", "/api/admin/sellers/"+s(e.ids.SellerB), `{"name":"가상몰 B","domain":"shop-b.example.test","active":true}`)
	if got := top("?min_l=24"); got != "가상몰 B 14,400" {
		t.Fatal(got)
	}
	// 3) 상품 비활성
	var pidB int64
	e.db.Get(&pidB, `SELECT product_id FROM variants WHERE id=$1`, vB)
	a.must(t, 200, "PUT", "/api/admin/products/"+s(pidB), `{"name":"가상 생수","brand":"","active":false}`)
	if got := top("?min_l=24"); got == "(없음)" || strings.HasPrefix(got, "가상몰 B") || strings.HasPrefix(got, "가상몰 A") {
		// 같은 상품(가상 생수)의 두 규격이 모두 비활성이므로 후보가 없다.
		if got != "(없음)" {
			t.Fatalf("상품 비활성 뒤에도 보임: %s", got)
		}
	}
	a.must(t, 200, "PUT", "/api/admin/products/"+s(pidB), `{"name":"가상 생수","brand":"","active":true}`)
	if got := top("?min_l=24"); got != "가상몰 B 14,400" {
		t.Fatal(got)
	}
	// 4) 질문 조건 변경: 직접 선택 대상에서 B 규격을 빼면 사라진다.
	pg := a.must(t, 200, "GET", "/api/admin/pages/"+s(e.ids.PageDelivered), "")["page"].(map[string]any)
	pg["variant_ids"] = []any{float64(variantOf(e, e.ids.OfferA))}
	b, _ := json.Marshal(pg)
	a.must(t, 200, "PUT", "/api/admin/pages/"+s(e.ids.PageDelivered), string(b))
	if got := top("?min_l=24"); strings.HasPrefix(got, "가상몰 B") {
		t.Fatalf("질문 조건 변경 뒤에도 보임: %s", got)
	}
}
