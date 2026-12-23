// Package seed 는 개발·테스트용 가상 데이터를 넣는다. 실제 원천 데이터가 아니다.
// 운영 환경(APP_ENV=production)에서는 호출하지 않는다(cmd/server 가 차단한다).
package seed

import (
	"context"
	"time"

	"github.com/jmoiron/sqlx"

	"searchproxy/internal/catalog"
	"searchproxy/internal/catalog/unit"
	"searchproxy/internal/offer"
	"searchproxy/internal/pages"
)

// IDs 는 테스트가 참조하는 시드 식별자다.
type IDs struct {
	OfferA, OfferB                               int64 // 20L / 24L 생수
	PageDelivered, PageSmall, PageBudget         int64
	PageInstalled, PageReplacement, PageStacking int64
	WasherOffers                                 []int64
	SellerA, SellerB, SellerC                    int64
	License                                      int64
	WasherVariant, DryerVariant                  int64
	PolicyA, PolicyB, PolicyC                    int64
	Water, Washer                                int64 // 상품군 ID
}

// LinkCategoryAttrs 는 상품군에 속성(코드 목록)을 연결한다. required 에 있는 코드는 필수다.
func LinkCategoryAttrs(ctx context.Context, db sqlx.ExecerContext, categoryID int64, codes []string, required map[string]bool) error {
	for i, c := range codes {
		if _, err := db.ExecContext(ctx, `INSERT INTO category_attributes (category_id, attribute_id, required, display_order)
			SELECT $1, id, $3, $4 FROM attribute_definitions WHERE code = $2 ON CONFLICT DO NOTHING`, categoryID, c, required[c], i+1); err != nil {
			return err
		}
	}
	return nil
}

func ptr(v int64) *int64 { return &v }

// Run 은 빈 DB 에 가상 데이터를 넣는다. 이미 상품군이 있으면 아무것도 하지 않는다.
func Run(ctx context.Context, db *sqlx.DB, now time.Time) (IDs, error) {
	var ids IDs
	var n int
	if err := db.GetContext(ctx, &n, `SELECT count(*) FROM categories`); err != nil {
		return ids, err
	}
	if n > 0 {
		return ids, nil
	}
	var err error
	one := func(q string, args ...any) (id int64) {
		if err == nil {
			err = db.GetContext(ctx, &id, q, args...)
		}
		return
	}
	ids.Water = one(`INSERT INTO categories (slug, name, ttl_seconds, product_type) VALUES ('water','생수',43200,'consumable') RETURNING id`)
	ids.Washer = one(`INSERT INTO categories (slug, name, ttl_seconds, product_type, required_policies) VALUES ('washer','세탁기',43200,'appliance','{shipping,installation}') RETURNING id`)
	if err != nil {
		return ids, err
	}
	if err = LinkCategoryAttrs(ctx, db, ids.Water, []string{"pack_volume", "bottle_volume", "bottles_per_pack"}, map[string]bool{"pack_volume": true}); err != nil {
		return ids, err
	}
	if err = LinkCategoryAttrs(ctx, db, ids.Washer, []string{"model_code", "brand"}, map[string]bool{"model_code": true}); err != nil {
		return ids, err
	}
	ids.License, err = offer.CreateLicense(ctx, db, 0, offer.LicenseInput{
		Name: "가상 데이터", AllowStore: true, AllowRepublish: true, AllowRerank: true, AllowAds: true, TTLSeconds: 86400,
		Attribution: "가상 데이터(개발용)", Evidence: "개발용 가상 데이터. 실제 원천 아님", ConfirmedOn: &now,
	}, now)
	if err != nil {
		return ids, err
	}
	ids.SellerA = one(`INSERT INTO sellers (name, domain) VALUES ('가상몰 A','shop-a.example.test') RETURNING id`)
	ids.SellerB = one(`INSERT INTO sellers (name, domain) VALUES ('가상몰 B','shop-b.example.test') RETURNING id`)
	ids.SellerC = one(`INSERT INTO sellers (name, domain) VALUES ('가상몰 C','shop-c.example.test') RETURNING id`)
	if err != nil {
		return ids, err
	}
	pol := func(seller int64, name string, perOrder int64, freeOver *int64) int64 {
		if err != nil {
			return 0
		}
		var p offer.Policy
		p, err = offer.CreatePolicy(ctx, db, 0, offer.PolicyInput{SellerID: seller, Name: name, PerOrder: ptr(perOrder), PerUnit: ptr(0), PerBox: ptr(0),
			FreeOver: freeOver, Evidence: "가상 정책"}, now)
		return p.ID
	}
	ids.PolicyA = pol(ids.SellerA, "기본 배송", 3000, nil)
	ids.PolicyB = pol(ids.SellerB, "무료 배송", 0, nil)
	ids.PolicyC = pol(ids.SellerC, "2만 원 이상 무료", 2500, ptr(20000))
	if err != nil {
		return ids, err
	}

	reg := offer.Registrar{Units: unit.Default()}
	opt0 := offer.CostInput{Kind: "option", Amount: ptr(0), Required: true}
	register := func(in offer.NewOffer) int64 {
		if err != nil {
			return 0
		}
		in.SourceLicenseID = ids.License
		in.Costs = append([]offer.CostInput{opt0}, in.Costs...)
		var id int64
		id, err = reg.Register(ctx, db, 0, in, now)
		return id
	}
	water := func(label string, attrs map[string]catalog.RawValue, seller, policy int64, path string, price int64) int64 {
		return register(offer.NewOffer{CategorySlug: "water", ProductName: "가상 생수", VariantLabel: label, Attrs: attrs,
			SellerID: seller, ShippingPolicyID: ptr(policy), URL: "https://" + path, Price: price, ExternalListingID: path})
	}
	vol := func(v string) catalog.RawValue { return catalog.RawValue{Value: v, Unit: "L"} }
	ids.OfferA = water("20L", map[string]catalog.RawValue{"pack_volume": vol("20")}, ids.SellerA, ids.PolicyA, "shop-a.example.test/water20", 10000)
	ids.OfferB = water("24L", map[string]catalog.RawValue{"pack_volume": vol("24")}, ids.SellerB, ids.PolicyB, "shop-b.example.test/water24", 14400)

	small := func(label string, bottles string, seller, policy int64, path string, price int64) int64 {
		return register(offer.NewOffer{CategorySlug: "water", ProductName: "가상 휴대용 생수 500mL", VariantLabel: label,
			Attrs: map[string]catalog.RawValue{
				"bottle_volume": {Value: "500", Unit: "mL"}, "bottles_per_pack": {Value: bottles, Unit: "병"},
				"pack_volume": {Value: bottlesToLiters(bottles), Unit: "L"}},
			SellerID: seller, ShippingPolicyID: ptr(policy), URL: "https://" + path, Price: price, ExternalListingID: path})
	}
	small("500mL x 40병", "40", ids.SellerA, ids.PolicyA, "shop-a.example.test/small40", 9800)
	small("500mL x 20병", "20", ids.SellerB, ids.PolicyB, "shop-b.example.test/small20", 5600)
	small("500mL x 40병", "40", ids.SellerC, ids.PolicyC, "shop-c.example.test/small40", 9500)

	washer := func(seller, policy int64, path string, price, install, removal int64) int64 {
		return register(offer.NewOffer{CategorySlug: "washer", ProductName: "가상 세탁기", VariantLabel: "WX-100",
			Attrs:    map[string]catalog.RawValue{"model_code": {Value: "WX-100"}},
			SellerID: seller, ShippingPolicyID: ptr(policy), URL: "https://" + path, Price: price, ExternalListingID: path,
			Costs: []offer.CostInput{{Kind: "install", Amount: ptr(install)}, {Kind: "removal", Amount: ptr(removal)}}})
	}
	w1 := washer(ids.SellerA, ids.PolicyA, "shop-a.example.test/wx100", 500000, 30000, 20000)
	w2 := washer(ids.SellerB, ids.PolicyB, "shop-b.example.test/wx100", 520000, 20000, 15000)
	ids.WasherOffers = []int64{w1, w2}
	if err != nil {
		return ids, err
	}
	// 건조기 규격(직렬 설치 호환 조건의 상대). 판매 조건은 없다.
	var prod int64
	prod = one(`INSERT INTO products (category_id, name) VALUES ($1,'가상 건조기') RETURNING id`, ids.Washer)
	ids.DryerVariant = one(`INSERT INTO variants (product_id, label) VALUES ($1,'DX-200') RETURNING id`, prod)
	if err == nil {
		err = db.GetContext(ctx, &ids.WasherVariant, `SELECT v.id FROM variants v WHERE v.label = 'WX-100'`)
	}
	if err == nil {
		_, err = db.ExecContext(ctx, `INSERT INTO variant_attributes (variant_id, attribute_id, str_value) SELECT $1, id, 'DX-200' FROM attribute_definitions WHERE code = 'model_code'`, ids.DryerVariant)
	}
	if err != nil {
		return ids, err
	}

	e := pages.Engine{Units: unit.Default()}
	var waterVariants, smallVariants, washerVariants []int64
	db.SelectContext(ctx, &waterVariants, `SELECT v.id FROM variants v JOIN products p ON p.id=v.product_id WHERE p.name = '가상 생수' ORDER BY v.id`)
	db.SelectContext(ctx, &smallVariants, `SELECT v.id FROM variants v JOIN products p ON p.id=v.product_id WHERE p.name = '가상 휴대용 생수 500mL' ORDER BY v.id`)
	washerVariants = []int64{ids.WasherVariant}
	_ = smallVariants

	money := func(label, param string, def int64) *pages.InputSpec {
		return &pages.InputSpec{Param: param, Label: label, Unit: "원", Default: def, Min: 1, Max: 1_000_000_000}
	}
	page := func(path, question, calc string, cat int64, pr pages.Params, conds []catalog.Condition, title string, variants []int64, selection string) int64 {
		if err != nil {
			return 0
		}
		var id int64
		id, err = e.Create(ctx, db, 0, pages.PageInput{CategoryID: cat, Path: path, Question: question, Calculator: calc, Params: pr, Conditions: conds,
			Selection: selection, TitleTemplate: title, AdsAllowed: true, VariantIDs: variants}, now)
		return id
	}
	ids.PageDelivered = page("water/delivered-price", "20L 이상을 배송비까지 가장 적게 내고 사려면?", "min_requirement", ids.Water, pages.Params{
		Target: &pages.InputSpec{Param: "min_l", Label: "최소 용량(L)", Unit: "L", Default: 20, Min: 1, Max: 1000, Presets: []int64{20, 24, 40}},
		Cap:    money("총액 상한(원, 선택)", "max_won", 0), Metric: []string{"pack_volume"}, MetricUnit: "L", MaxSellers: 2,
	}, nil, "{min_l}L 이상을 배송비까지 가장 적게 내고 사려면?", waterVariants, pages.SelectExplicit)
	ids.PageSmall = page("water/small-bottles", "휴대용 500mL 생수 40병 이상을 사려면?", "min_requirement", ids.Water, pages.Params{
		Target: &pages.InputSpec{Param: "bottles", Label: "최소 병 수", Unit: "병", Default: 40, Min: 40, Max: 100000},
		Cap:    money("총액 상한(원, 선택)", "max_won", 0), Metric: []string{"bottles_per_pack"}, MetricUnit: "병", MaxSellers: 2,
	}, []catalog.Condition{{Attr: "bottle_volume", Op: catalog.OpEq, Value: "500", Unit: "mL"}}, "휴대용 500mL 생수 {bottles}병 이상을 사려면?", nil, pages.SelectAttribute)
	ids.PageBudget = page("water/budget", "2만 원 안에서 생수를 가장 많이 사려면?", "budget_max", ids.Water, pages.Params{
		Budget: money("예산(원)", "budget_won", 20000), Metric: []string{"pack_volume"}, MetricUnit: "L", MaxSellers: 2,
	}, nil, "{budget_won}원 안에서 생수를 가장 많이 사려면?", waterVariants, pages.SelectExplicit)
	model := []catalog.Condition{{Attr: "model_code", Op: catalog.OpEq, Value: "WX-100"}}
	ids.PageInstalled = page("washer/installed", "지정 모델을 기본 설치까지 포함해 사려면?", "lowest_total", ids.Washer,
		pages.Params{CostKinds: []string{"install"}, MaxSellers: 1}, model, "", washerVariants, pages.SelectExplicit)
	ids.PageReplacement = page("washer/replacement", "기존 세탁기 수거까지 맡기면 어디가 저렴한가?", "lowest_total", ids.Washer,
		pages.Params{CostKinds: []string{"install", "removal"}, MaxSellers: 1}, model, "", washerVariants, pages.SelectExplicit)
	// 직렬 설치는 호환 근거와 키트 가격이 없으면 공개하지 않는다.
	ids.PageStacking = page("washer/stacking", "지정 건조기와 직렬 설치할 때 총액은 얼마인가?", "lowest_total", ids.Washer,
		pages.Params{CostKinds: []string{"install", "kit", "extra_work"}, MaxSellers: 1,
			Compat: &offer.Compat{Relation: "stack", Attr: "model_code", Value: "DX-200"}}, model, "", washerVariants, pages.SelectExplicit)
	if err != nil {
		return ids, err
	}
	for _, id := range []int64{ids.PageDelivered, ids.PageSmall, ids.PageBudget, ids.PageInstalled, ids.PageReplacement} {
		if err = e.SetPublished(ctx, db, 0, id, true, now); err != nil {
			return ids, err
		}
	}
	return ids, nil
}

func bottlesToLiters(bottles string) string {
	switch bottles {
	case "40":
		return "20"
	case "20":
		return "10"
	}
	return "1"
}
