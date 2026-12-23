package web

import (
	"encoding/json"
	"strings"
	"testing"
)

// 신규 상품군 확장 검증(지시서 8절 시나리오 A·B). 이 테스트는 Go 코드를 한 줄도 바꾸지 않고
// 관리자 API(= 운영자 설정)만으로 새 상품군을 등록하고 비교 페이지를 발행할 수 있음을 보인다.

func (a adm) attr(t *testing.T, body string) {
	t.Helper()
	a.must(t, 200, "POST", "/api/admin/attributes", body)
}

func (e *env) sellerPolicy(t *testing.T, a adm, seller int64, name string, perOrder int) int64 {
	t.Helper()
	m := a.must(t, 201, "POST", "/api/admin/shipping-policies", `{"seller_id":`+s(seller)+`,"name":"`+name+`","per_order":`+itoaInt(perOrder)+`,"per_unit":0,"per_box":0}`)
	return id64(m, "id")
}

func itoaInt(n int) string { return s(int64(n)) }

func TestNewCategoryToiletPaper(t *testing.T) {
	e := newEnv(t)
	a := e.admin()
	// 1) 속성 정의(코드 변경 없음): 묶음당 롤 수, 롤당 길이, 겹 수
	a.attr(t, `{"code":"rolls_per_pack","name":"롤 수","data_type":"int","dimension":"roll","allowed_units":["롤"],"min_value":1,"max_value":1000,"searchable":true,"comparable":true}`)
	a.attr(t, `{"code":"roll_length","name":"롤당 길이","data_type":"int","dimension":"length","allowed_units":["m","cm","mm"],"min_value":1,"searchable":true,"comparable":true}`)
	a.attr(t, `{"code":"ply","name":"겹 수","data_type":"int","dimension":"item","allowed_units":["개"],"min_value":1,"max_value":10,"searchable":true}`)
	// 2) 상품군과 속성 연결
	cid := id64(a.must(t, 201, "POST", "/api/admin/categories", `{"slug":"toilet-paper","name":"휴지","ttl_seconds":43200,"product_type":"consumable"}`), "id")
	a.must(t, 200, "PUT", "/api/admin/categories/"+s(cid)+"/attributes", `[{"code":"rolls_per_pack","required":true,"order":1},{"code":"roll_length","required":true,"order":2},{"code":"ply","required":true,"order":3},{"code":"brand","order":4}]`)
	// 3) 판매 조건 등록(기존 판매처·원천·배송 정책 재사용)
	reg := func(variant string, rolls, lengthM, ply int, seller, policy int64, price int, listing string) {
		r := a.post("/api/admin/offers", `{"category":"toilet-paper","product_name":"가상 휴지","variant_label":"`+variant+`","attrs":{"rolls_per_pack":{"Value":"`+itoaInt(rolls)+`","Unit":"롤"},`+
			`"roll_length":{"Value":"`+itoaInt(lengthM)+`","Unit":"m"},"ply":{"Value":"`+itoaInt(ply)+`","Unit":"개"}},"seller_id":`+s(seller)+`,"source_license_id":`+s(e.ids.License)+
			`,"shipping_policy_id":`+s(policy)+`,"url":"https://`+map[int64]string{e.ids.SellerA: "shop-a", e.ids.SellerB: "shop-b", e.ids.SellerC: "shop-c"}[seller]+`.example.test/`+listing+`","price":`+itoaInt(price)+
			`,"external_listing_id":"`+listing+`","costs":[{"kind":"option","amount":0,"required":true}]}`)
		if r.Code != 201 {
			t.Fatalf("%s: %d %s", variant, r.Code, r.Body.String())
		}
	}
	reg("3겹 30롤 x 30m", 30, 30, 3, e.ids.SellerA, e.ids.PolicyA, 20000, "tp1") // 900m, 20,000 + 배송 3,000
	reg("3겹 24롤 x 25m", 24, 25, 3, e.ids.SellerB, e.ids.PolicyB, 15000, "tp2") // 600m, 15,000 무료배송
	reg("2겹 60롤 x 30m", 60, 30, 2, e.ids.SellerB, e.ids.PolicyB, 10000, "tp3") // 1800m 이지만 2겹: 제외
	reg("3겹 10롤 x 20m", 10, 20, 3, e.ids.SellerC, e.ids.PolicyC, 5000, "tp4")  // 200m
	// 4) 질문: 3겹 휴지를 총길이 600m 이상 — 기존 min_requirement 계산 방식을 그대로 재사용
	pg := a.must(t, 201, "POST", "/api/admin/pages", `{"category_id":`+s(cid)+`,"path":"toilet-paper/total-length","question":"3겹 휴지를 총길이 600m 이상 사려면?","calculator":"min_requirement",`+
		`"selection":"attribute","title_template":"3겹 휴지를 총길이 {min_m}m 이상 사려면?","conditions":[{"attr":"ply","op":"eq","value":"3","unit":"개"}],`+
		`"params":{"target":{"param":"min_m","label":"최소 총길이(m)","unit":"m","default":600,"min":1,"max":100000,"presets":[600,1200]},"metric":["rolls_per_pack","roll_length"],"metric_unit":"m","max_sellers":2},"ads_allowed":true}`)
	a.must(t, 200, "POST", "/api/admin/pages/"+s(id64(pg, "id"))+"/publish", `{}`)

	h := e.get("/compare/toilet-paper/total-length").Body.String()
	totals, sellers := ranking(h)
	// B 24롤×25m = 600m, 15,000원(무료배송)이 1위. 10롤×20m 두 묶음(400m) 등으로는 600m 를 못 채우거나 더 비싸다.
	if sellers[0] != "가상몰 B" || totals[0] != "15,000" {
		t.Fatalf("1위 %v %v\n%s", sellers, totals, h)
	}
	if strings.Contains(h, "2겹") {
		t.Fatal("겹 수 조건에 맞지 않는 규격이 들어옴")
	}
	if !strings.Contains(h, "600m 이상") || !strings.Contains(h, "<h1>3겹 휴지를 총길이 600m 이상 사려면?</h1>") {
		t.Fatal("제목·결론")
	}
	// 입력을 바꾸면(숫자만) 같은 주소에서 다시 계산된다: 1200m 이상
	totals, _ = ranking(e.get("/compare/toilet-paper/total-length?min_m=1200").Body.String())
	if len(totals) == 0 {
		t.Fatal("1200m 결과 없음")
	}
	// 기존 상품군은 영향을 받지 않는다.
	if tt, _ := ranking(e.get(delivered + "?min_l=20").Body.String()); tt[0] != "13,000" {
		t.Fatal("생수 결과가 바뀜")
	}
	// 배송 정책 재사용: A 의 20,000원 + 배송 3,000원 = 23,000원
	if !strings.Contains(h, "23,000원") {
		t.Fatalf("배송 정책 재사용(A 순위)")
	}
}

func TestNewCategorySSD(t *testing.T) {
	e := newEnv(t)
	a := e.admin()
	a.attr(t, `{"code":"storage_capacity","name":"저장 용량","data_type":"int","dimension":"data_decimal","allowed_units":["GB","TB"],"min_value":1,"searchable":true,"comparable":true,"sortable":true}`)
	a.attr(t, `{"code":"interface","name":"인터페이스","data_type":"enum","enum_values":["NVMe","SATA"],"searchable":true,"comparable":true}`)
	a.attr(t, `{"code":"form_factor","name":"폼팩터","data_type":"enum","enum_values":["M.2","2.5in"],"searchable":true,"comparable":true}`)
	cid := id64(a.must(t, 201, "POST", "/api/admin/categories", `{"slug":"ssd","name":"SSD","ttl_seconds":21600,"product_type":"component"}`), "id")
	a.must(t, 200, "PUT", "/api/admin/categories/"+s(cid)+"/attributes", `[{"code":"brand","required":true,"order":1},{"code":"model_code","required":true,"order":2},{"code":"storage_capacity","required":true,"order":3},{"code":"interface","required":true,"order":4},{"code":"form_factor","required":true,"order":5}]`)
	polB := e.sellerPolicy(t, a, e.ids.SellerB, "SSD 배송", 5000)
	reg := func(model string, cap, unit, iface, form string, seller, policy int64, price int, listing string, extra string) int64 {
		dom := map[int64]string{e.ids.SellerA: "shop-a", e.ids.SellerB: "shop-b", e.ids.SellerC: "shop-c"}[seller]
		r := a.post("/api/admin/offers", `{"category":"ssd","product_name":"`+model+`","variant_label":"`+cap+unit+`","attrs":{"brand":{"Value":"X"},"model_code":{"Value":"`+model+`-`+cap+unit+`"},`+
			`"storage_capacity":{"Value":"`+cap+`","Unit":"`+unit+`"},"interface":{"Value":"`+iface+`"},"form_factor":{"Value":"`+form+`"}},"seller_id":`+s(seller)+`,"source_license_id":`+s(e.ids.License)+
			`,"shipping_policy_id":`+s(policy)+`,"url":"https://`+dom+`.example.test/`+listing+`","price":`+itoaInt(price)+`,"external_listing_id":"`+listing+`","costs":[{"kind":"option","amount":0,"required":true}`+extra+`]}`)
		if r.Code != 201 {
			t.Fatalf("%s: %d %s", model, r.Code, r.Body.String())
		}
		var id int64
		e.db.Get(&id, `SELECT max(id) FROM offers`)
		return id
	}
	// 같은 모델 2TB: A 150,000 + 배송 3,000 (설치비 항목이 붙어 있어도 질문이 고르지 않으면 계산하지 않는다), B 147,000 + 배송 5,000
	reg("S990", "2", "TB", "NVMe", "M.2", e.ids.SellerA, e.ids.PolicyA, 150000, "ssd-a", `,{"kind":"install","amount":30000}`)
	reg("S990", "2", "TB", "NVMe", "M.2", e.ids.SellerB, polB, 147000, "ssd-b", ``)
	reg("S990", "1", "TB", "NVMe", "M.2", e.ids.SellerC, e.ids.PolicyC, 70000, "ssd-c", ``)    // 용량 미달
	reg("S870", "4", "TB", "SATA", "2.5in", e.ids.SellerC, e.ids.PolicyC, 280000, "ssd-d", ``) // 인터페이스·폼팩터 불일치
	reg("S990", "4", "TB", "NVMe", "M.2", e.ids.SellerC, e.ids.PolicyC, 300000, "ssd-e", ``)   // 2TB 이상 충족
	pg := a.must(t, 201, "POST", "/api/admin/pages", `{"category_id":`+s(cid)+`,"path":"ssd/nvme-2tb","question":"2TB 이상 NVMe M.2 SSD 중 배송비 포함 최저가는?","calculator":"lowest_total","selection":"attribute",`+
		`"conditions":[{"attr":"storage_capacity","op":"gte","value":"2","unit":"TB"},{"attr":"interface","op":"eq","value":"NVMe"},{"attr":"form_factor","op":"eq","value":"M.2"}],"params":{"max_sellers":1},"ads_allowed":true}`)
	a.must(t, 200, "POST", "/api/admin/pages/"+s(id64(pg, "id"))+"/publish", `{}`)
	h := e.get("/compare/ssd/nvme-2tb").Body.String()
	totals, sellers := ranking(h)
	// B: 147,000+5,000=152,000 / A: 150,000+3,000=153,000(설치비 미적용) / 4TB: 300,000(2만 원 이상 무료배송)
	if len(totals) != 3 || sellers[0] != "가상몰 B" || totals[0] != "152,000" || totals[1] != "153,000" || totals[2] != "300,000" {
		t.Fatalf("SSD 순위 %v %v", sellers, totals)
	}
	if strings.Contains(h, "설치비") || strings.Contains(h, "수거비") {
		t.Fatal("가전 설치비 계산이 SSD 에 적용됨")
	}
	for _, bad := range []string{"1TB", "SATA", "2.5in"} {
		if strings.Contains(h, bad) {
			t.Fatalf("조건에 맞지 않는 규격(%s)이 포함됨", bad)
		}
	}
	// 동일 모델 최저가 방식은 세탁기와 같은 계산기를 공유한다.
	var calc string
	e.db.Get(&calc, `SELECT calculator FROM compare_pages WHERE path='ssd/nvme-2tb'`)
	var calc2 string
	e.db.Get(&calc2, `SELECT calculator FROM compare_pages WHERE path='washer/installed'`)
	if calc != calc2 || calc != "lowest_total" {
		t.Fatalf("계산기 공유 %s %s", calc, calc2)
	}
	// 규격 단위 표시: 2TB (기본 단위 바이트로 저장되어도 읽기 쉬운 단위로 표시)
	vs := a.must(t, 200, "GET", "/api/admin/products/"+s(productOf(e, "S990"))+"/variants", "")["items"].([]any)
	if !strings.Contains(s2(vs), "2TB") {
		t.Fatalf("표시 단위 %v", vs)
	}
	// 기존 질문은 영향을 받지 않는다.
	if tt, _ := ranking(e.get("/compare/washer/installed").Body.String()); tt[0] != "533,000" {
		t.Fatal("세탁기 결과가 바뀜")
	}
}

func productOf(e *env, name string) int64 {
	var id int64
	e.db.Get(&id, `SELECT id FROM products WHERE name = $1`, name)
	return id
}

func s2(v any) string { return strings.ReplaceAll(strings.ReplaceAll(toJSON(v), `\"`, `"`), " ", "") }

func toJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
