package feed_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jmoiron/sqlx"

	"searchproxy/internal/catalog"
	"searchproxy/internal/catalog/unit"
	"searchproxy/internal/core"
	"searchproxy/internal/integration/feed"
	"searchproxy/internal/offer"
	"searchproxy/internal/seed"
)

var t0 = time.Date(2026, 12, 23, 3, 0, 0, 0, time.UTC)

type fx struct {
	t   *testing.T
	db  *sqlx.DB
	ids seed.IDs
	p   feed.Pipeline
	src int64
	now time.Time
	vid int64 // 기존 20L 규격(브랜드·모델·GTIN 부여)
}

func setup(t *testing.T, autoCreate bool) *fx {
	t.Helper()
	db := core.NewTestDB(t)
	ctx := context.Background()
	ids, err := seed.Run(ctx, db, t0)
	if err != nil {
		t.Fatal(err)
	}
	u := unit.Default()
	// 상품군에 식별 속성을 연결하고 기존 20L 규격에 제조사·모델·GTIN 을 입력한다.
	err = catalog.SetCategoryAttrs(ctx, db, 0, ids.Water, []catalog.CategoryAttrInput{{Code: "pack_volume", Required: true, Order: 1}, {Code: "bottle_volume", Order: 2},
		{Code: "bottles_per_pack", Order: 3}, {Code: "brand", Order: 4}, {Code: "model_code", Order: 5}, {Code: "gtin", Order: 6}})
	if err != nil {
		t.Fatal(err)
	}
	var vid int64
	db.Get(&vid, `SELECT variant_id FROM offers WHERE id = $1`, ids.OfferA)
	err = catalog.UpdateVariant(ctx, db, u, 0, vid, catalog.VariantInput{Label: "20L", Attrs: map[string]catalog.RawValue{
		"pack_volume": {Value: "20", Unit: "L"}, "brand": {Value: "삼다수"}, "model_code": {Value: "SD-20"}, "gtin": {Value: "8801000000020"}}}, t0)
	if err != nil {
		t.Fatal(err)
	}
	src, err := feed.CreateSource(ctx, db, 0, feed.SourceInput{Name: "가상 피드", Kind: "json", SellerID: ids.SellerC, LicenseID: ids.License, ShippingPolicyID: &ids.PolicyC, AutoCreate: autoCreate})
	if err != nil {
		t.Fatal(err)
	}
	return &fx{t: t, db: db, ids: ids, p: feed.Pipeline{DB: db, Reg: offer.Registrar{Units: u}, Units: u}, src: src, now: t0.Add(time.Hour), vid: vid}
}

func (f *fx) process(b feed.Batch) feed.Result {
	f.t.Helper()
	r, err := f.p.Process(context.Background(), 0, f.src, b, f.now)
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

func water(listing string, price int64, extra func(*feed.Item)) feed.Item {
	it := feed.Item{ListingID: listing, Category: "water", ProductName: "p" + strings.ToLower(listing) + "x", VariantLabel: "20L", Attrs: map[string]catalog.RawValue{"pack_volume": {Value: "20", Unit: "L"}},
		URL: "https://shop-c.example.test/" + listing, Price: price, Costs: map[string]*int64{"option": i64(0)}}
	if extra != nil {
		extra(&it)
	}
	return it
}

func i64(v int64) *int64 { return &v }

func (f *fx) offerOf(listing string) (id int64, status string, price int64) {
	f.t.Helper()
	err := f.db.QueryRow(`SELECT o.id, o.status, o.price FROM offers o JOIN offer_feed_links l ON l.offer_id = o.id WHERE l.listing_id = $1`, listing).Scan(&id, &status, &price)
	if err != nil {
		return 0, "", 0
	}
	return
}

func count(f *fx, q string, args ...any) int {
	var n int
	f.db.Get(&n, q, args...)
	return n
}

func TestFeedMatchReviewAndIdempotency(t *testing.T) {
	f := setup(t, false)
	gtinItem := water("L1", 9000, func(i *feed.Item) { i.GTIN = "8801000000020"; i.ProductName = "완전히 다른 표기" })
	unknown := water("L2", 7000, func(i *feed.Item) { i.Brand = "신규"; i.Model = "NEW-1" })
	bad := water("L3", 0, nil)
	b := feed.Batch{Kind: "full", Complete: true, Items: []feed.Item{gtinItem, unknown, bad}}
	r := f.process(b)
	if r.Applied != 1 || r.Review != 1 || r.Invalid != 1 || r.Status != "partial" {
		t.Fatalf("1차 %+v", r)
	}
	id, st, price := f.offerOf("L1")
	if id == 0 || st != "active" || price != 9000 {
		t.Fatalf("GTIN 일치 항목이 기존 규격 아래 등록되어야 함: %d %s %d", id, st, price)
	}
	var vid int64
	f.db.Get(&vid, `SELECT variant_id FROM offers WHERE id = $1`, id)
	if vid != f.vid {
		t.Fatalf("규격 %d (기존 %d)", vid, f.vid)
	}
	if n := count(f, `SELECT count(*) FROM products WHERE name = 'pl2x'`); n != 0 {
		t.Fatal("검토 대기 항목이 상품으로 등록됨")
	}
	// 같은 배치를 다시 받아도 아무것도 하지 않는다.
	r2 := f.process(b)
	if !r2.Duplicate || r2.BatchID != r.BatchID {
		t.Fatalf("중복 배치 %+v", r2)
	}
	if n := count(f, `SELECT count(*) FROM offers`); n != 8 {
		t.Fatalf("판매 조건 수 %d", n)
	}
	// 검토 대기열 → 새 상품으로 등록
	q, err := feed.ListReview(context.Background(), f.db, core.PageReq{})
	if err != nil || q.Total != 1 || q.Items[0].Item.ListingID != "L2" {
		t.Fatalf("검토 대기 %v %+v", err, q)
	}
	if err := f.p.Resolve(context.Background(), 0, q.Items[0].ID, feed.ResolveCreate, 0, f.now); err != nil {
		t.Fatal(err)
	}
	if id, _, _ := f.offerOf("L2"); id == 0 {
		t.Fatal("검토 후 판매 조건이 등록되어야 함")
	}
	if err := f.p.Resolve(context.Background(), 0, q.Items[0].ID, feed.ResolveCreate, 0, f.now); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("두 번 처리 %v", err)
	}
	// 거부한 항목은 다시 와도 검토 대기열에 오르지 않는다.
	f.now = f.now.Add(time.Hour)
	r3 := f.process(feed.Batch{Kind: "delta", Items: []feed.Item{water("L9", 5000, func(i *feed.Item) { i.Model = "X-9"; i.Brand = "B" })}})
	if r3.Review != 1 {
		t.Fatalf("%+v", r3)
	}
	q, _ = feed.ListReview(context.Background(), f.db, core.PageReq{})
	f.p.Resolve(context.Background(), 0, q.Items[0].ID, feed.ResolveReject, 0, f.now)
	f.now = f.now.Add(time.Hour)
	r4 := f.process(feed.Batch{Kind: "delta", Items: []feed.Item{water("L9", 5001, func(i *feed.Item) { i.Model = "X-9"; i.Brand = "B" })}})
	if r4.Rejected != 1 || r4.Review != 0 {
		t.Fatalf("거부한 항목 %+v", r4)
	}
	// 같은 규격 아래 새 판매처 항목을 운영자가 확정(match)한다.
	f.now = f.now.Add(time.Hour)
	f.process(feed.Batch{Kind: "delta", Items: []feed.Item{water("L10", 6000, func(i *feed.Item) { i.ProductName = "가상 생수 대용량" })}})
	q, _ = feed.ListReview(context.Background(), f.db, core.PageReq{})
	if len(q.Items) != 1 || len(q.Items[0].Cands) == 0 {
		t.Fatalf("이름이 비슷한 항목은 후보와 함께 검토 대기 %+v", q.Items)
	}
	if err := f.p.Resolve(context.Background(), 0, q.Items[0].ID, feed.ResolveMatch, 999999, f.now); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("없는 규격 %v", err)
	}
	if err := f.p.Resolve(context.Background(), 0, q.Items[0].ID, feed.ResolveMatch, f.vid, f.now); err != nil {
		t.Fatal(err)
	}
}

func TestFeedSyncSemantics(t *testing.T) {
	f := setup(t, true)
	mk := func(listing string, price int64) feed.Item { return water(listing, price, nil) }
	full := feed.Batch{Kind: "full", Complete: true, Items: []feed.Item{mk("A", 1000), mk("B", 2000), mk("C", 3000), mk("D", 4000)}}
	r := f.process(full)
	if r.Applied != 4 || r.Status != "applied" {
		t.Fatalf("%+v", r)
	}
	idA, _, _ := f.offerOf("A")

	// 가격 변경(변경분): 변경 이력이 남고, 나머지는 건드리지 않는다.
	f.now = f.now.Add(time.Hour)
	r = f.process(feed.Batch{Kind: "delta", Items: []feed.Item{mk("A", 1100)}})
	if r.Applied != 1 {
		t.Fatalf("%+v", r)
	}
	if _, _, p := f.offerOf("A"); p != 1100 {
		t.Fatal("가격 반영")
	}
	if n := count(f, `SELECT count(*) FROM audit_logs WHERE action = 'offer.verify' AND entity_id = $1`, idA); n != 1 {
		t.Fatalf("변경 이력 %d", n)
	}
	// 같은 값으로 다시(관측 시각 1분 이내): 변경 없음, 이력 추가 없음
	r = f.process(feed.Batch{Kind: "delta", Items: []feed.Item{mk("A", 1100)}, Key: "k2"})
	if r.Unchanged != 1 || r.Applied != 0 {
		t.Fatalf("변경 없음 %+v", r)
	}
	// 순서가 뒤바뀐 오래된 변경분은 무시한다.
	old := f.now.Add(-5 * time.Hour)
	r = f.process(feed.Batch{Kind: "delta", Items: []feed.Item{water("A", 777, func(i *feed.Item) { i.ObservedAt = &old })}})
	if r.Stale != 1 {
		t.Fatalf("오래된 관측 %+v", r)
	}
	if _, _, p := f.offerOf("A"); p != 1100 {
		t.Fatalf("오래된 값이 반영됨 %d", p)
	}
	// 재고 0 → 품절, 재고 복구 → 판매 중
	f.now = f.now.Add(time.Hour)
	f.process(feed.Batch{Kind: "delta", Items: []feed.Item{water("B", 2000, func(i *feed.Item) { i.Stock = i64(0) })}})
	if _, st, _ := f.offerOf("B"); st != "sold_out" {
		t.Fatalf("품절 %s", st)
	}
	f.now = f.now.Add(time.Hour)
	f.process(feed.Batch{Kind: "delta", Items: []feed.Item{water("B", 2000, func(i *feed.Item) { i.Stock = i64(5) })}})
	if _, st, _ := f.offerOf("B"); st != "active" {
		t.Fatalf("재고 복구 %s", st)
	}
	// 옵션·비용 변경(미확인으로도 바꿀 수 있다)
	f.now = f.now.Add(time.Hour)
	f.process(feed.Batch{Kind: "delta", Items: []feed.Item{water("B", 2000, func(i *feed.Item) { i.Costs = map[string]*int64{"option": nil} })}})
	idB, _, _ := f.offerOf("B")
	var amt *int64
	f.db.Get(&amt, `SELECT amount FROM offer_costs WHERE offer_id = $1 AND kind = 'option'`, idB)
	if amt != nil {
		t.Fatal("옵션비가 미확인(NULL)이 되어야 함")
	}

	// 판매 종료(delete) → 판매 중지(기록 유지) → 재판매로 되살림
	f.now = f.now.Add(time.Hour)
	r = f.process(feed.Batch{Kind: "delta", Items: []feed.Item{{ListingID: "C", Op: "delete"}}})
	if r.Ended != 1 {
		t.Fatalf("%+v", r)
	}
	idC, st, _ := f.offerOf("C")
	if st != "suspended" || count(f, `SELECT count(*) FROM offer_observations WHERE offer_id = $1`, idC) < 2 {
		t.Fatalf("판매 종료는 기록을 유지한 채 중지: %s", st)
	}
	f.now = f.now.Add(time.Hour)
	f.process(feed.Batch{Kind: "delta", Items: []feed.Item{mk("C", 3100)}})
	if _, st, p := f.offerOf("C"); st != "active" || p != 3100 {
		t.Fatalf("재판매 %s %d", st, p)
	}
	// 운영자가 직접 중지한 판매 조건은 피드가 되살리지 않는다.
	idD, _, _ := f.offerOf("D")
	susp := "suspended"
	offer.Verify(context.Background(), f.db, 0, idD, offer.Change{Status: &susp}, f.now)
	f.now = f.now.Add(time.Hour)
	r = f.process(feed.Batch{Kind: "delta", Items: []feed.Item{mk("D", 4000)}})
	if _, st, _ := f.offerOf("D"); st != "suspended" || r.Unchanged != 1 {
		t.Fatalf("운영자 중지 존중 %s %+v", st, r)
	}
	f.db.MustExec(`UPDATE offers SET status = 'active' WHERE id = $1`, idD) // 이후 시험을 위해 되돌린다

	// ---- 전체 목록 ----
	// 1) 끝까지 수신되지 않은 목록은 판매 종료로 처리하지 않는다.
	f.now = f.now.Add(time.Hour)
	r = f.process(feed.Batch{Kind: "full", Complete: false, Items: []feed.Item{mk("A", 1100), mk("B", 2000)}})
	if r.Ended != 0 || r.Status != "partial" {
		t.Fatalf("불완전 목록 %+v", r)
	}
	for _, l := range []string{"C", "D"} {
		if _, st, _ := f.offerOf(l); st != "active" {
			t.Fatalf("불완전 목록으로 %s 가 종료됨", l)
		}
	}
	// 2) 예상 개수와 다르면 처리하지 않는다.
	f.now = f.now.Add(time.Hour)
	r = f.process(feed.Batch{Kind: "full", Complete: true, ExpectedCount: intp(10), Items: []feed.Item{mk("A", 1100), mk("B", 2000), mk("C", 3100)}})
	if r.Ended != 0 {
		t.Fatalf("개수 불일치 %+v", r)
	}
	// 3) 검증 실패 항목이 많으면 불완전 목록으로 본다.
	f.now = f.now.Add(time.Hour)
	r = f.process(feed.Batch{Kind: "full", Complete: true, Items: []feed.Item{mk("A", 1100), water("X1", 0, nil), water("X2", 0, nil)}})
	if r.Ended != 0 {
		t.Fatalf("검증 실패 다수 %+v", r)
	}
	// 4) 빈 목록은 종료 처리 안 함
	f.now = f.now.Add(time.Hour)
	if r = f.process(feed.Batch{Kind: "full", Complete: true, Items: nil}); r.Ended != 0 {
		t.Fatalf("빈 목록 %+v", r)
	}
	// 5) 한 번에 절반 넘게 사라지면 데이터 이상으로 보고 처리하지 않는다.
	f.now = f.now.Add(time.Hour)
	r = f.process(feed.Batch{Kind: "full", Complete: true, Items: []feed.Item{mk("A", 1100)}})
	if r.Ended != 0 || r.Status != "partial" {
		t.Fatalf("대량 소실 %+v", r)
	}
	// 6) 정상적인 전체 목록: 하나만 빠짐(D) → 판매 중지
	f.now = f.now.Add(time.Hour)
	r = f.process(feed.Batch{Kind: "full", Complete: true, ExpectedCount: intp(3), Items: []feed.Item{mk("A", 1100), mk("B", 2000), mk("C", 3100)}})
	if r.Ended != 1 || r.Status != "applied" {
		t.Fatalf("정상 전체 목록 %+v", r)
	}
	if _, st, _ := f.offerOf("D"); st != "suspended" {
		t.Fatalf("D %s", st)
	}
	// 판매 중지한 판매 조건은 삭제되지 않았다.
	if n := count(f, `SELECT count(*) FROM offers WHERE external_listing_id = 'D'`); n != 1 {
		t.Fatal("판매 조건 삭제됨")
	}
}

func intp(n int) *int { return &n }

func TestFeedLicenseAndFailureHandling(t *testing.T) {
	f := setup(t, true)
	ctx := context.Background()
	// 저장이 금지된 원천으로는 피드 원천을 만들 수 없다.
	var forbid int64
	f.db.Get(&forbid, `INSERT INTO source_licenses (name, allow_store, allow_republish, allow_rerank, allow_ads, ttl_seconds) VALUES ('저장 금지', false, false, false, false, 3600) RETURNING id`)
	if _, err := feed.CreateSource(ctx, f.db, 0, feed.SourceInput{Name: "x", Kind: "csv", SellerID: f.ids.SellerC, LicenseID: forbid}); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("저장 금지 원천 %v", err)
	}
	if _, err := feed.CreateSource(ctx, f.db, 0, feed.SourceInput{Name: "y", Kind: "csv", SellerID: f.ids.SellerC, LicenseID: f.ids.License, ShippingPolicyID: &f.ids.PolicyA}); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("다른 판매처의 배송 정책 %v", err)
	}
	if _, err := feed.CreateSource(ctx, f.db, 0, feed.SourceInput{Name: "가상 피드", Kind: "json", SellerID: f.ids.SellerC, LicenseID: f.ids.License}); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("이름 중복 %v", err)
	}
	// 권한이 철회되면 배치 전체가 실패하고 아무것도 반영되지 않는다. 복구 뒤 같은 배치를 다시 처리할 수 있다.
	if err := offer.RevokeLicense(ctx, f.db, 0, f.ids.License, "계약 해지", f.now); err != nil {
		t.Fatal(err)
	}
	b := feed.Batch{Kind: "delta", Items: []feed.Item{water("Z1", 1000, nil)}}
	r := f.process(b)
	if r.Status != "failed" || r.Applied != 0 {
		t.Fatalf("권한 철회 %+v", r)
	}
	if id, _, _ := f.offerOf("Z1"); id != 0 {
		t.Fatal("철회된 원천의 데이터가 반영됨")
	}
	if err := offer.RestoreLicense(ctx, f.db, 0, f.ids.License, "재계약", f.now); err != nil {
		t.Fatal(err)
	}
	r = f.process(b)
	if r.Duplicate || r.Status != "applied" || r.Applied != 1 {
		t.Fatalf("복구 뒤 재처리 %+v", r)
	}
	// 잘못된 배치
	if _, err := f.p.Process(ctx, 0, f.src, feed.Batch{Kind: "weird"}, f.now); !errors.Is(err, core.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := f.p.Process(ctx, 0, f.src, feed.Batch{Kind: "delta"}, f.now); !errors.Is(err, core.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := f.p.Process(ctx, 0, 99999, b, f.now); !errors.Is(err, core.ErrNotFound) {
		t.Fatal(err)
	}
	// 항목 검증: 중복, 도메인, 속성, 알 수 없는 상품군
	f.now = f.now.Add(time.Hour)
	r = f.process(feed.Batch{Kind: "delta", Items: []feed.Item{
		water("V1", 1000, nil), water("V1", 2000, nil),
		water("V2", 1000, func(i *feed.Item) { i.URL = "https://evil.example.org/x" }),
		water("V3", 1000, func(i *feed.Item) { i.Attrs = map[string]catalog.RawValue{"pack_volume": {Value: "20", Unit: "kg"}} }),
		water("V4", 1000, func(i *feed.Item) { i.Category = "nope" }),
		water("V5", 1000, func(i *feed.Item) { i.Costs = map[string]*int64{"option": i64(-1)} }),
		{ListingID: "", Price: 1},
	}})
	if r.Applied != 1 || r.Invalid != 6 {
		t.Fatalf("검증 %+v", r)
	}
	// 피드로 등록한 판매 조건은 질문에 연결하지 않으면 비교에 나타나지 않지만 등록은 정상이고 옵션비는 미확인이 아니라 0 으로 확인된 상태다.
	id, _, _ := f.offerOf("V1")
	var amt *int64
	f.db.Get(&amt, `SELECT amount FROM offer_costs WHERE offer_id = $1 AND kind = 'option'`, id)
	if amt == nil || *amt != 0 {
		t.Fatal("옵션비 0 확인")
	}
}

func TestParseCSV(t *testing.T) {
	text := "\ufefflisting_id,option_id,op,observed_at,category,brand,product_name,model,gtin,variant_label,url,price,stock,attrs,costs,shipping_policy_id\n" +
		"A1,,,2026-12-23T00:00:00Z,water,삼다수,삼다수 생수,SD-20,8801000000020,20L,https://shop-c.example.test/a1,\"9,000\",5,pack_volume=20 L;brand=삼다수,option=0;install=,7\n" +
		"A2,,delete,,,,,,,,https://shop-c.example.test/a2,x,,,,\n" +
		"A3,o1,,,water,,,,,,https://shop-c.example.test/a3,100,abc,,,\n"
	items, rejects, err := feed.ParseCSV(strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || len(rejects) != 2 {
		t.Fatalf("items=%d rejects=%v", len(items), rejects)
	}
	it := items[0]
	if it.Price != 9000 || *it.Stock != 5 || it.Attrs["pack_volume"].Unit != "L" || it.Attrs["pack_volume"].Value != "20" ||
		it.Costs["option"] == nil || *it.Costs["option"] != 0 || it.Costs["install"] != nil || *it.ShippingPolicyID != 7 || it.ObservedAt == nil {
		t.Fatalf("%+v", it)
	}
	if _, _, err := feed.ParseCSV(strings.NewReader("listing_id,price\n1,2\n")); !errors.Is(err, core.ErrInvalid) {
		t.Fatal("필수 열 누락")
	}
}
