package core

import (
	"context"
	"fmt"
	"os"
	"testing"
	"testing/fstest"
	"time"

	"searchproxy/migrations"
)

// v0.5 스키마(0001)에 만든 데이터가 0002 이후 마이그레이션으로 손실 없이 새 구조로 변환되는지 확인한다.
func TestUpgradeFromV05KeepsData(t *testing.T) {
	ctx := context.Background()
	base, err := Open(ctx, DSN())
	if err != nil {
		if os.Getenv("REQUIRE_DB") == "1" {
			t.Fatal(err)
		}
		t.Skip(err)
	}
	defer base.Close()
	name := fmt.Sprintf("test_up_%d", time.Now().UnixNano())
	if _, err := base.Exec("CREATE DATABASE " + name); err != nil {
		t.Fatal(err)
	}
	defer base.Exec("DROP DATABASE IF EXISTS " + name + " WITH (FORCE)")
	up, err := Open(ctx, replaceDB(DSN(), name))
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()

	init, err := migrations.FS.ReadFile("0001_init.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, up, fstest.MapFS{"0001_init.sql": &fstest.MapFile{Data: init}}); err != nil {
		t.Fatal(err)
	}
	// v0.5 방식의 데이터
	up.MustExec(`INSERT INTO categories (id, slug, name, ttl_seconds) VALUES (1,'water','생수',43200), (2,'washer','세탁기',43200)`)
	up.MustExec(`INSERT INTO products (id, category_id, name) VALUES (1,1,'생수'), (2,1,'소형 생수'), (3,2,'세탁기')`)
	up.MustExec(`INSERT INTO variants (id, product_id, label, bundle_ml, model_code) VALUES (1,1,'20L',20000,NULL), (2,2,'500mL x 40병',20000,NULL), (3,3,'WX-100',NULL,'WX-100'), (4,3,'DX-200',NULL,'DX-200')`)
	up.MustExec(`INSERT INTO sellers (id, name, domain) VALUES (1,'A','a.example.test')`)
	up.MustExec(`INSERT INTO source_licenses (id, name, allow_store, allow_republish, allow_rerank, allow_ads, ttl_seconds) VALUES (1,'L',true,true,true,true,86400)`)
	up.MustExec(`INSERT INTO shipping_policies (id, seller_id, version, per_order, per_bundle, per_box, bundles_per_box) VALUES (1,1,1,3000,0,0,0)`)
	up.MustExec(`INSERT INTO offers (id, variant_id, seller_id, source_license_id, shipping_policy_id, url, price, option_fee, option_per_bundle, install_fee, removal_fee, verified_at) VALUES
		(1,1,1,1,1,'https://a.example.test/1',10000,0,false,NULL,NULL,now()),
		(2,3,1,1,1,'https://a.example.test/2',500000,500,true,30000,NULL,now())`)
	up.MustExec(`INSERT INTO compare_pages (id, category_id, path, question, mode, config, published) VALUES
		(1,1,'water/delivered-price','q','water_min','{"default_min_l":20,"min_l_options":[20,24]}',true),
		(2,1,'water/small-bottles','q','water_small','{"bottle_ml":500,"default_bottles":40,"min_bottles":40}',true),
		(3,1,'water/budget','q','water_budget','{"default_budget":20000}',true),
		(4,2,'washer/stacking','q','appliance_stacking','{"model":"WX-100","dryer":"DX-200","kit_price":25000,"work_fee":15000,"stack_evidence":"호환표"}',false)`)
	up.MustExec(`INSERT INTO compare_page_variants (page_id, variant_id) VALUES (1,1),(2,2),(3,1),(4,3)`)

	if err := Migrate(ctx, up, migrations.FS); err != nil {
		t.Fatalf("업그레이드: %v", err)
	}
	// 다시 적용해도 변화가 없다(멱등).
	if err := Migrate(ctx, up, migrations.FS); err != nil {
		t.Fatal(err)
	}
	get := func(q string, args ...any) string {
		var s string
		if err := up.Get(&s, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return s
	}
	if got := get(`SELECT int_value::text FROM variant_attributes va JOIN attribute_definitions a ON a.id=va.attribute_id WHERE a.code='pack_volume' AND va.variant_id=1`); got != "20000" {
		t.Fatalf("bundle_ml → pack_volume: %s", got)
	}
	if got := get(`SELECT int_value::text FROM variant_attributes va JOIN attribute_definitions a ON a.id=va.attribute_id WHERE a.code='bottles_per_pack' AND va.variant_id=2`); got != "40" {
		t.Fatalf("라벨 → 병 수: %s", got)
	}
	if got := get(`SELECT str_value FROM variant_attributes va JOIN attribute_definitions a ON a.id=va.attribute_id WHERE a.code='model_code' AND va.variant_id=3`); got != "WX-100" {
		t.Fatalf("model_code: %s", got)
	}
	// 비용: option(주문당/묶음당), install 이관, NULL 은 행을 만들지 않음
	if got := get(`SELECT basis||':'||amount FROM offer_costs WHERE offer_id=2 AND kind='option'`); got != "per_unit:500" {
		t.Fatalf("option 이관: %s", got)
	}
	if got := get(`SELECT amount::text FROM offer_costs WHERE offer_id=2 AND kind='install'`); got != "30000" {
		t.Fatalf("install 이관: %s", got)
	}
	if got := get(`SELECT count(*)::text FROM offer_costs WHERE offer_id=2 AND kind='removal'`); got != "0" {
		t.Fatalf("미확인 수거비는 행 없음: %s", got)
	}
	// 질문: 모드 → 계산 방식·입력·조건
	if got := get(`SELECT calculator FROM compare_pages WHERE id=1`); got != "min_requirement" {
		t.Fatal(got)
	}
	if got := get(`SELECT params->'target'->>'default' FROM compare_pages WHERE id=1`); got != "20" {
		t.Fatal(got)
	}
	if got := get(`SELECT conditions->0->>'attr' || '=' || (conditions->0->>'value') FROM compare_pages WHERE id=2`); got != "bottle_volume=500" {
		t.Fatal(got)
	}
	if got := get(`SELECT calculator FROM compare_pages WHERE id=3`); got != "budget_max" {
		t.Fatal(got)
	}
	// 직렬 설치: 질문 고정값이던 키트·작업비가 판매 조건별 비용으로, 호환 근거가 규격 관계로 옮겨졌다.
	if got := get(`SELECT amount::text FROM offer_costs WHERE offer_id=2 AND kind='kit'`); got != "25000" {
		t.Fatalf("kit 이관: %s", got)
	}
	if got := get(`SELECT evidence FROM variant_compat WHERE variant_id=3 AND other_variant_id=4`); got != "호환표" {
		t.Fatalf("호환 근거: %s", got)
	}
	// 기존 정책 행은 버전 이력의 일부로 그대로 있고 판매 조건 참조가 유지된다.
	if got := get(`SELECT policy_key||':'||version FROM shipping_policies WHERE id=1`); got != "p1:1" {
		t.Fatal(got)
	}
	// 다른 판매처의 정책을 연결하는 것은 DB 가 막는다.
	up.MustExec(`INSERT INTO sellers (id, name, domain) VALUES (2,'B','b.example.test')`)
	if _, err := up.Exec(`UPDATE offers SET seller_id = 2 WHERE id = 1`); err == nil {
		t.Fatal("정책 소유 관계가 DB 에서 검증되어야 함")
	}
}
