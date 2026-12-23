package compare

import (
	"context"
	"math/rand"
	"testing"
	"time"
)

// 완전 탐색 정답 검증. 최적화된 계산 결과의 최적값을 모든 수량 벡터 탐색 결과와 대조한다.

func randomShipping(rng *rand.Rand) Shipping {
	s := Shipping{Known: true, PerOrder: int64(rng.Intn(4)) * 1000, PerUnit: int64(rng.Intn(3)) * 500}
	if rng.Intn(2) == 0 {
		s.BundlesPerBox, s.PerBox = int64(1+rng.Intn(3)), int64(rng.Intn(3))*700
	}
	if rng.Intn(2) == 0 {
		s.FreeOver = p(int64(5+rng.Intn(25)) * 1000)
	}
	if rng.Intn(4) == 0 {
		s.Surcharge = int64(rng.Intn(3)) * 1000
	}
	return s
}

// randomItems 는 판매처 1~3곳에 판매 조건을 1~2개씩 만든다(최대 4개). 일부는 같은 배송 그룹이다.
func randomItems(rng *rand.Rand) []Item {
	var items []Item
	id := int64(0)
	nSellers := 1 + rng.Intn(3)
	for s := int64(1); s <= int64(nSellers); s++ {
		ship := randomShipping(rng)
		ship.PolicyID = s
		grouped := rng.Intn(2) == 0
		n := 1 + rng.Intn(2)
		for k := 0; k < n && len(items) < 4; k++ {
			id++
			it := water(id, int64(3+rng.Intn(10))*1000, int64(2+rng.Intn(12))*1000, ship)
			it.SellerID, it.Seller = s, string(rune('A'+s-1))
			if grouped {
				it.GroupKey = "g"
			}
			basis := []string{BasisPerOrder, BasisPerUnit, BasisPerLine}[rng.Intn(3)]
			cost := Cost{Kind: "option", Basis: basis, Amount: p(int64(rng.Intn(3)) * 300), Required: true}
			if rng.Intn(4) == 0 {
				cost.WaiveOver = p(int64(4+rng.Intn(10)) * 1000)
			}
			it.Costs = []Cost{cost}
			items = append(items, it)
		}
	}
	return items
}

// bruteForce 는 모든 수량 벡터(품목당 0..maxN)를 시도한다. 판매처 수가 maxSellers 이하인 구성만 본다.
func bruteForce(items []Item, cond Cond, budgetMode bool, maxN int64) (metric, cost int64, found bool) {
	kinds := costKindSet(cond.CostKinds)
	groups := groupsOf(items, kinds)
	gq := make([][]int64, len(groups))
	for i, g := range groups {
		gq[i] = make([]int64, len(g.items))
	}
	limitSellers := maxSellers(cond)
	check := func() {
		sellers := map[int64]bool{}
		var c, m int64
		for i, g := range groups {
			gc, ok := evalGroup(g, gq[i], nil)
			if !ok {
				return
			}
			c += gc
			for k, it := range g.items {
				if gq[i][k] > 0 {
					sellers[g.sellerID] = true
					m += gq[i][k] * it.Metric
				}
			}
		}
		if len(sellers) == 0 || len(sellers) > limitSellers {
			return
		}
		if budgetMode {
			if c > *cond.Budget {
				return
			}
			if !found || m > metric || (m == metric && c < cost) {
				metric, cost, found = m, c, true
			}
			return
		}
		if m < cond.Target {
			return
		}
		if !found || c < cost {
			metric, cost, found = m, c, true
		}
	}
	var rec func(g, i int)
	rec = func(g, i int) {
		if g == len(groups) {
			check()
			return
		}
		if i == len(groups[g].items) {
			rec(g+1, 0)
			return
		}
		for n := int64(0); n <= maxN; n++ {
			gq[g][i] = n
			rec(g, i+1)
		}
		gq[g][i] = 0
	}
	rec(0, 0)
	return
}

func TestMinRequirementAgainstBruteForce(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	for iter := 0; iter < 400; iter++ {
		items := randomItems(rng)
		cond := Cond{Target: int64(1+rng.Intn(40)) * 1000, DisplayDiv: 1000}
		if rng.Intn(3) == 0 {
			cond.MaxSellers = 1
		}
		got, err := Calculate(context.Background(), "min_requirement", Input{Items: items, Cond: cond, Now: t0})
		if err != nil {
			t.Fatal(err)
		}
		_, want, ok := bruteForce(items, cond, false, 15)
		if !ok {
			if len(got.Ranked) != 0 {
				t.Fatalf("iter %d: 정답은 없는데 결과가 있음", iter)
			}
			continue
		}
		if len(got.Ranked) == 0 || got.Ranked[0].Total != want {
			var tot int64 = -1
			if len(got.Ranked) > 0 {
				tot = got.Ranked[0].Total
			}
			t.Fatalf("iter %d: got=%d want=%d items=%+v cond=%+v", iter, tot, want, items, cond)
		}
		for _, c := range got.Ranked {
			if c.TotalMetric < cond.Target {
				t.Fatalf("iter %d: 지표량 부족 %+v", iter, c)
			}
			if c.Sellers() > maxSellers(cond) {
				t.Fatalf("iter %d: 판매처 수 초과", iter)
			}
			var sum int64
			for _, o := range c.Orders {
				sum += o.Total
			}
			if sum != c.Total {
				t.Fatalf("iter %d: 주문 합계와 총액 불일치", iter)
			}
		}
	}
}

func TestBudgetMaxAgainstBruteForce(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	for iter := 0; iter < 300; iter++ {
		items := randomItems(rng)
		budget := int64(3+rng.Intn(28)) * 1000
		cond := Cond{Budget: &budget, DisplayDiv: 1000}
		if rng.Intn(3) == 0 {
			cond.MaxSellers = 1
		}
		got, err := Calculate(context.Background(), "budget_max", Input{Items: items, Cond: cond, Now: t0})
		if err != nil {
			t.Fatal(err)
		}
		wantM, wantC, ok := bruteForce(items, cond, true, 15)
		if !ok {
			if len(got.Ranked) != 0 {
				t.Fatalf("iter %d: 정답이 없는데 결과가 있음 %+v", iter, got.Ranked[0])
			}
			continue
		}
		if len(got.Ranked) == 0 || got.Ranked[0].TotalMetric != wantM || got.Ranked[0].Total != wantC {
			t.Fatalf("iter %d: got=%+v want metric=%d cost=%d budget=%d items=%+v", iter, got.Ranked, wantM, wantC, budget, items)
		}
		for _, c := range got.Ranked {
			if c.Total > budget {
				t.Fatalf("iter %d: 예산 초과 %+v", iter, c)
			}
		}
	}
}

func TestBudgetMaxExamples(t *testing.T) {
	A := water(1, 20_000, 10_000, Shipping{Known: true, PerOrder: 3000})
	B := water(2, 24_000, 14_400, freeShip())
	r := budgetMaxRun(t, []Item{A, B}, 20_000)
	if top := r.Ranked[0]; top.TotalMetric != 24_000 || top.Total != 14_400 {
		t.Fatalf("top=%+v", top)
	}
	X := water(1, 12_000, 6_000, freeShip())
	Y := water(2, 8_000, 4_500, freeShip())
	r = budgetMaxRun(t, []Item{X, Y}, 10_500)
	if top := r.Ranked[0]; top.TotalMetric != 20_000 || top.Total != 10_500 || len(top.Orders) != 2 {
		t.Fatalf("top=%+v", top)
	}
	// 동률이면 총액이 낮은 쪽
	a := water(1, 10_000, 5_000, freeShip())
	b := water(2, 10_000, 4_000, freeShip())
	r = budgetMaxRun(t, []Item{a, b}, 5_000)
	if top := r.Ranked[0]; top.Lines()[0].OfferID != 2 || top.Total != 4_000 {
		t.Fatalf("%+v", top)
	}
	// 예산 경계값
	r = budgetMaxRun(t, []Item{a}, 4_999)
	if len(r.Ranked) != 0 || r.Excluded[0].Reason != ReasonOverBudget {
		t.Fatalf("%+v", r)
	}
	if r = budgetMaxRun(t, []Item{a}, 5_000); len(r.Ranked) != 1 {
		t.Fatal("정확히 예산이면 포함")
	}
}

// 계산 시각만 바뀌어도 같은 입력에는 같은 결과가 나와야 한다(결정성).
func TestDeterministic(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	items := randomItems(rng)
	a := minReq(t, items, Cond{Target: 20_000})
	for i := 0; i < 5; i++ {
		b := minReq(t, items, Cond{Target: 20_000})
		if len(a.Ranked) != len(b.Ranked) {
			t.Fatal("결과 수가 다름")
		}
		for k := range a.Ranked {
			if a.Ranked[k].Total != b.Ranked[k].Total || a.Ranked[k].Lines()[0].OfferID != b.Ranked[k].Lines()[0].OfferID {
				t.Fatal("순서가 다름")
			}
		}
	}
	_ = time.Now
}
