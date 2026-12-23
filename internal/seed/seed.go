// Package seed 는 개발·테스트용 가상 데이터를 넣는다. 실제 원천 데이터가 아니다.
package seed

import (
	"context"
	"time"

	"github.com/jmoiron/sqlx"
)

// IDs 는 테스트가 참조하는 시드 식별자다.
type IDs struct {
	OfferA, OfferB                               int64 // 20L / 24L 생수
	PageDelivered, PageSmall, PageBudget         int64
	PageInstalled, PageReplacement, PageStacking int64
	WasherOffers                                 []int64
}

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
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return ids, err
	}
	defer tx.Rollback()
	one := func(q string, args ...any) (id int64) {
		if err == nil {
			err = tx.GetContext(ctx, &id, q, args...)
		}
		return
	}
	exec := func(q string, args ...any) {
		if err == nil {
			_, err = tx.ExecContext(ctx, q, args...)
		}
	}

	water := one(`INSERT INTO categories (slug, name, ttl_seconds) VALUES ('water','생수',43200) RETURNING id`)
	washer := one(`INSERT INTO categories (slug, name, ttl_seconds) VALUES ('washer','세탁기',43200) RETURNING id`)
	lic := one(`INSERT INTO source_licenses (name, allow_store, allow_republish, allow_rerank, allow_ads, ttl_seconds, attribution, evidence, confirmed_on)
		VALUES ('가상 데이터', true, true, true, true, 86400, '가상 데이터(개발용)', '개발용 가상 데이터. 실제 원천 아님', $1) RETURNING id`, now)
	sa := one(`INSERT INTO sellers (name, domain) VALUES ('가상몰 A','shop-a.example.test') RETURNING id`)
	sb := one(`INSERT INTO sellers (name, domain) VALUES ('가상몰 B','shop-b.example.test') RETURNING id`)
	sc := one(`INSERT INTO sellers (name, domain) VALUES ('가상몰 C','shop-c.example.test') RETURNING id`)

	pol := func(seller int64, perOrder, perBundle, perBox int64, perBoxN int, freeOver any) int64 {
		return one(`INSERT INTO shipping_policies (seller_id, version, per_order, per_bundle, per_box, bundles_per_box, free_over, evidence)
			VALUES ($1,1,$2,$3,$4,$5,$6,'가상 정책') RETURNING id`, seller, perOrder, perBundle, perBox, perBoxN, freeOver)
	}
	polA := pol(sa, 3000, 0, 0, 0, nil)
	polB := pol(sb, 0, 0, 0, 0, nil)
	polC := pol(sc, 2500, 0, 0, 0, 20000)

	product := func(cat int64, name string) int64 {
		return one(`INSERT INTO products (category_id, name) VALUES ($1,$2) RETURNING id`, cat, name)
	}
	variant := func(prod int64, label string, ml any, model any) int64 {
		return one(`INSERT INTO variants (product_id, label, bundle_ml, model_code) VALUES ($1,$2,$3,$4) RETURNING id`, prod, label, ml, model)
	}
	offer := func(v, s, pl int64, url string, price int64, optionFee, install, removal any) int64 {
		return one(`INSERT INTO offers (variant_id, seller_id, source_license_id, shipping_policy_id, external_listing_id, url, price, option_fee, install_fee, removal_fee, verified_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) RETURNING id`, v, s, lic, pl, url, "https://"+url, price, optionFee, install, removal, now)
	}

	wp := product(water, "가상 생수")
	v20 := variant(wp, "20L", 20000, nil)
	v24 := variant(wp, "24L", 24000, nil)
	ids.OfferA = offer(v20, sa, polA, "shop-a.example.test/water20", 10000, 0, nil, nil)
	ids.OfferB = offer(v24, sb, polB, "shop-b.example.test/water24", 14400, 0, nil, nil)

	sp := product(water, "가상 휴대용 생수 500mL")
	v40 := variant(sp, "500mL x 40병", 20000, nil)
	v20b := variant(sp, "500mL x 20병", 10000, nil)
	offer(v40, sa, polA, "shop-a.example.test/small40", 9800, 0, nil, nil)
	offer(v20b, sb, polB, "shop-b.example.test/small20", 5600, 0, nil, nil)
	offer(v40, sc, polC, "shop-c.example.test/small40", 9500, 0, nil, nil)

	wsp := product(washer, "가상 세탁기")
	vw := variant(wsp, "WX-100", nil, "WX-100")
	w1 := offer(vw, sa, polA, "shop-a.example.test/wx100", 500000, 0, 30000, 20000)
	w2 := offer(vw, sb, polB, "shop-b.example.test/wx100", 520000, 0, 20000, 15000)
	ids.WasherOffers = []int64{w1, w2}

	page := func(cat int64, path, question, mode, config string, published bool, variants ...int64) int64 {
		id := one(`INSERT INTO compare_pages (category_id, path, question, mode, config, published) VALUES ($1,$2,$3,$4,$5::jsonb,$6) RETURNING id`,
			cat, path, question, mode, config, published)
		for _, v := range variants {
			exec(`INSERT INTO compare_page_variants (page_id, variant_id) VALUES ($1,$2)`, id, v)
		}
		return id
	}
	ids.PageDelivered = page(water, "water/delivered-price", "20L 이상을 배송비까지 가장 적게 내고 사려면?", "water_min",
		`{"default_min_l": 20, "min_l_options": [20, 24, 40], "unit_label": "L"}`, true, v20, v24)
	ids.PageSmall = page(water, "water/small-bottles", "휴대용 500mL 생수 40병 이상을 사려면?", "water_small",
		`{"bottle_ml": 500, "default_bottles": 40, "min_bottles": 40}`, true, v40, v20b)
	ids.PageBudget = page(water, "water/budget", "2만 원 안에서 생수를 가장 많이 사려면?", "water_budget",
		`{"default_budget": 20000}`, true, v20, v24)
	ids.PageInstalled = page(washer, "washer/installed", "지정 모델을 기본 설치까지 포함해 사려면?", "appliance_install",
		`{"model": "WX-100", "region": "서울"}`, true, vw)
	ids.PageReplacement = page(washer, "washer/replacement", "기존 세탁기 수거까지 맡기면 어디가 저렴한가?", "appliance_removal",
		`{"model": "WX-100", "region": "서울"}`, true, vw)
	// 직렬 설치는 호환 근거와 키트 가격이 없으면 공개하지 않는다.
	ids.PageStacking = page(washer, "washer/stacking", "지정 건조기와 직렬 설치할 때 총액은 얼마인가?", "appliance_stacking",
		`{"model": "WX-100", "dryer": "DX-200"}`, false, vw)

	if err != nil {
		return ids, err
	}
	return ids, tx.Commit()
}
