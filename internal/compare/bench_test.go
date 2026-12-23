package compare

import (
	"context"
	"fmt"
	"math/rand"
	"testing"
	"time"

	"searchproxy/internal/compare/legacy"
)

// benchItems 는 판매처 n 곳이 판매 조건을 하나씩 가진 현실적인 생수 데이터를 만든다.
func benchItems(n int, seed int64) []Item {
	rng := rand.New(rand.NewSource(seed))
	items := make([]Item, n)
	for i := range items {
		s := Shipping{Known: true, PerOrder: int64(rng.Intn(4)) * 1000, PerUnit: int64(rng.Intn(2)) * 300}
		if rng.Intn(2) == 0 {
			s.FreeOver = p(int64(10+rng.Intn(30)) * 1000)
		}
		ml := int64(5+rng.Intn(20)) * 1000
		items[i] = Item{
			OfferID: int64(i + 1), SellerID: int64(i + 1), Seller: fmt.Sprintf("S%d", i), Name: "생수",
			Metric: ml, Price: ml/1000*int64(400+rng.Intn(300)) + 500, Shipping: s,
			Costs:      []Cost{opt(0, BasisPerOrder)},
			VerifiedAt: t0.Add(-time.Hour), TTL: 12 * time.Hour, Licensed: true, AdsAllowed: true,
		}
	}
	return items
}

func toLegacy(items []Item) []legacy.Candidate {
	out := make([]legacy.Candidate, len(items))
	for i, it := range items {
		sh := it.Shipping
		out[i] = legacy.Candidate{
			OfferID: it.OfferID, SellerID: it.SellerID, Seller: it.Seller, Name: it.Name,
			BundleML: it.Metric, Price: it.Price,
			Shipping:   legacy.Shipping{Known: true, PerOrder: sh.PerOrder, PerBundle: sh.PerUnit, PerBox: sh.PerBox, BundlesPerBox: sh.BundlesPerBox, FreeOver: sh.FreeOver},
			OptionFee:  p(0),
			VerifiedAt: it.VerifiedAt, TTL: it.TTL, Licensed: true, AdsAllowed: true,
		}
	}
	return out
}

var benchSizes = []int{10, 30, 60, 100, 500}

func BenchmarkMinRequirement(b *testing.B) {
	for _, n := range benchSizes {
		items := benchItems(n, 1)
		leg := toLegacy(items)
		in := Input{Items: items, Cond: Cond{Target: 40_000, DisplayDiv: 1000}, Now: t0}
		b.Run(fmt.Sprintf("new/n=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := Calculate(context.Background(), "min_requirement", in); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(fmt.Sprintf("legacy/n=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := legacy.Calculate(leg, legacy.Cond{MinML: 40_000}, false, t0); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkBudgetMax(b *testing.B) {
	for _, n := range benchSizes {
		items := benchItems(n, 2)
		leg := toLegacy(items)
		budget := int64(60_000)
		in := Input{Items: items, Cond: Cond{Budget: &budget, DisplayDiv: 1000}, Now: t0}
		b.Run(fmt.Sprintf("new/n=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := Calculate(context.Background(), "budget_max", in); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(fmt.Sprintf("legacy/n=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := legacy.CalculateBudget(leg, budget, t0); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// 허용되는 최대 입력: 큰 예산·큰 목표량. 새 구현은 상한을 넘으면 ErrTooComplex 로 거절한다.
func BenchmarkMaxInput(b *testing.B) {
	for _, n := range []int{10, 30, 60, 100, 500} {
		items := benchItems(n, 3)
		big := int64(5_000_000)
		for _, tc := range []struct {
			name string
			calc string
			cond Cond
		}{
			{"budget_5M", "budget_max", Cond{Budget: &big, DisplayDiv: 1000}},
			{"min_1000L", "min_requirement", Cond{Target: 1_000_000, DisplayDiv: 1000}},
		} {
			in := Input{Items: items, Cond: tc.cond, Now: t0}
			b.Run(fmt.Sprintf("%s/n=%d", tc.name, n), func(b *testing.B) {
				b.ReportAllocs()
				rejected := 0
				for i := 0; i < b.N; i++ {
					if _, err := Calculate(context.Background(), tc.calc, in); err != nil {
						if err != ErrTooComplex {
							b.Fatal(err)
						}
						rejected++
					}
				}
				if rejected > 0 {
					b.ReportMetric(1, "rejected")
				}
			})
		}
	}
}

// 새 구현과 이전 구현이 같은 최적값을 내는지(벤치마크 입력에서) 확인한다.
func TestBenchInputsAgreeWithLegacy(t *testing.T) {
	for _, n := range []int{10, 30, 60} {
		items := benchItems(n, 1)
		leg := toLegacy(items)
		got, err := Calculate(context.Background(), "min_requirement", Input{Items: items, Cond: Cond{Target: 40_000, DisplayDiv: 1000}, Now: t0})
		if err != nil {
			t.Fatal(err)
		}
		want, _ := legacy.Calculate(leg, legacy.Cond{MinML: 40_000}, false, t0)
		if len(got.Ranked) == 0 || got.Ranked[0].Total != want.Ranked[0].Total {
			t.Fatalf("n=%d min: new=%d legacy=%d", n, got.Ranked[0].Total, want.Ranked[0].Total)
		}
		budget := int64(60_000)
		gb, _ := Calculate(context.Background(), "budget_max", Input{Items: benchItems(n, 2), Cond: Cond{Budget: &budget, DisplayDiv: 1000}, Now: t0})
		wb, _ := legacy.CalculateBudget(toLegacy(benchItems(n, 2)), budget, t0)
		if len(gb.Ranked) == 0 || gb.Ranked[0].TotalMetric != wb.Ranked[0].TotalML || gb.Ranked[0].Total != wb.Ranked[0].Total {
			t.Fatalf("n=%d budget: new=%+v legacy=%+v", n, gb.Ranked[0].Total, wb.Ranked[0].Total)
		}
	}
}
