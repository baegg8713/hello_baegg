package pages_test

import (
	"context"
	"net/url"
	"testing"
	"time"

	"searchproxy/internal/catalog/unit"
	"searchproxy/internal/core"
	"searchproxy/internal/pages"
	"searchproxy/internal/seed"
)

var now = time.Date(2026, 12, 23, 3, 0, 0, 0, time.UTC)

func setup(t *testing.T) (pages.Engine, seed.IDs, func(path string, q string) pages.View) {
	t.Helper()
	db := core.NewTestDB(t)
	ids, err := seed.Run(context.Background(), db, now)
	if err != nil {
		t.Fatal(err)
	}
	e := pages.Engine{Units: unit.Default()}
	eval := func(path, q string) pages.View {
		t.Helper()
		p, err := pages.PageByPath(context.Background(), db, path, true)
		if err != nil {
			t.Fatal(err)
		}
		vals, _ := url.ParseQuery(q)
		in, err := pages.ParseInput(p, vals)
		if err != nil {
			t.Fatal(err)
		}
		v, err := e.Evaluate(context.Background(), db, p, in, now)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	return e, ids, eval
}

func TestSeededPages(t *testing.T) {
	_, ids, eval := setup(t)
	v := eval("water/delivered-price", "min_l=20")
	if top := v.Result.Ranked[0]; top.Total != 13_000 || top.Orders[0].Seller != "가상몰 A" {
		t.Fatalf("20L: %+v", top)
	}
	v = eval("water/delivered-price", "min_l=24")
	if top := v.Result.Ranked[0]; top.Total != 14_400 || top.Orders[0].Seller != "가상몰 B" {
		t.Fatalf("24L: %+v", top)
	}
	if got := pages.Title(v.Page, v.Input); got != "24L 이상을 배송비까지 가장 적게 내고 사려면?" {
		t.Fatalf("제목: %q", got)
	}
	// 속성 조건 선택: 병당 500mL 만. 병당 용량이 다른 규격은 후보에 들어오지 않는다.
	v = eval("water/small-bottles", "")
	if top := v.Result.Ranked[0]; top.Total != 11_200 {
		t.Fatalf("소형: %+v", top)
	}
	v = eval("water/budget", "")
	if top := v.Result.Ranked[0]; top.Total != 14_400 || top.TotalMetric != 24_000 {
		t.Fatalf("예산: %+v", top)
	}
	v = eval("washer/installed", "")
	if top := v.Result.Ranked[0]; top.Total != 533_000 || len(v.Result.Ranked) != 2 {
		t.Fatalf("설치: %+v", top)
	}
	v = eval("washer/replacement", "")
	if top := v.Result.Ranked[0]; top.Total != 553_000 {
		t.Fatalf("수거: %+v", top)
	}
	// 직렬 설치: 호환 근거·키트 비용이 없으므로 후보가 없다.
	v = eval("washer/stacking", "")
	if len(v.Result.Ranked) != 0 {
		t.Fatalf("근거 없는 직렬 설치: %+v", v.Result.Ranked)
	}
	_ = ids
}

func TestParseInputNormalizes(t *testing.T) {
	_, _, eval := setup(t)
	v := eval("water/delivered-price", "min_l=20&junk=1&utm_source=x")
	w := eval("water/delivered-price", "")
	if v.Input.CanonicalQuery() != w.Input.CanonicalQuery() || v.Input.CanonicalQuery() != "min_l=20" {
		t.Fatalf("정규화: %q %q", v.Input.CanonicalQuery(), w.Input.CanonicalQuery())
	}
}
