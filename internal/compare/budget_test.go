package compare

import "testing"

func TestBudgetMaximizesVolume(t *testing.T) {
	// A: 20L 10,000원 + 주문당 3,000원, B: 24L 14,400원 무료. 예산 2만 원.
	A := water(1, 20_000, 10_000, Shipping{Known: true, PerOrder: 3000})
	B := water(2, 24_000, 14_400, freeShip())
	r, err := CalculateBudget([]Candidate{A, B}, 20_000, t0)
	if err != nil {
		t.Fatal(err)
	}
	// B 한 묶음(24L, 14,400) + A 한 묶음(20L, 13,000)은 27,400 으로 초과. 단독 중 24L 가 최대.
	if top := r.Ranked[0]; top.TotalML != 24_000 || top.Total != 14_400 {
		t.Fatalf("top=%+v", top)
	}
}

func TestBudgetTwoSellers(t *testing.T) {
	X := water(1, 12_000, 6_000, freeShip())
	Y := water(2, 8_000, 4_500, freeShip())
	r, _ := CalculateBudget([]Candidate{X, Y}, 10_500, t0)
	top := r.Ranked[0]
	if top.TotalML != 20_000 || top.Total != 10_500 || len(top.Lines) != 2 {
		t.Fatalf("top=%+v", top)
	}
}

func TestBudgetTieMinimizesTotal(t *testing.T) {
	a := water(1, 10_000, 5_000, freeShip())
	b := water(2, 10_000, 4_000, freeShip())
	r, _ := CalculateBudget([]Candidate{a, b}, 5_000, t0)
	if top := r.Ranked[0]; top.Lines[0].OfferID != 2 || top.Total != 4_000 {
		t.Fatalf("%+v", top)
	}
}

func TestBudgetNothingFits(t *testing.T) {
	a := water(1, 10_000, 5_000, freeShip())
	r, _ := CalculateBudget([]Candidate{a}, 4_999, t0)
	if len(r.Ranked) != 0 || r.Excluded[0].Reason != ReasonOverBudget {
		t.Fatalf("%+v", r)
	}
	if _, err := CalculateBudget([]Candidate{a}, 0, t0); err == nil {
		t.Fatal("0 원 예산은 오류")
	}
}

func TestBudgetAgainstBruteForce(t *testing.T) {
	cands := []Candidate{
		water(1, 7_000, 3_000, Shipping{Known: true, PerOrder: 2500, FreeOver: p(9_000)}),
		water(2, 5_000, 2_200, Shipping{Known: true, PerBundle: 300}),
		water(3, 18_000, 7_900, Shipping{Known: true, PerOrder: 1000}),
	}
	for budget := int64(1_000); budget <= 40_000; budget += 700 {
		r, err := CalculateBudget(cands, budget, t0)
		if err != nil {
			t.Fatal(err)
		}
		var wantML, wantTotal int64
		cond := Cond{BudgetWon: &budget}
		const maxN = 20
		for i := range cands {
			for a := int64(0); a <= maxN; a++ {
				for j := i; j < len(cands); j++ {
					for b := int64(0); b <= maxN; b++ {
						if i == j && b > 0 {
							continue
						}
						var ml, total int64
						okAll := a+b > 0
						for _, x := range []struct {
							c Candidate
							n int64
						}{{cands[i], a}, {cands[j], b}} {
							if x.n == 0 {
								continue
							}
							l, good := lineFor(x.c, cond, x.n)
							if !good {
								okAll = false
								break
							}
							ml += l.ML
							total += l.Total
						}
						if !okAll || total > budget {
							continue
						}
						if ml > wantML || (ml == wantML && total < wantTotal) {
							wantML, wantTotal = ml, total
						}
					}
				}
			}
		}
		if wantML == 0 {
			if len(r.Ranked) != 0 {
				t.Fatalf("budget %d: 결과가 없어야 함 %+v", budget, r.Ranked[0])
			}
			continue
		}
		if r.Ranked[0].TotalML != wantML || r.Ranked[0].Total != wantTotal {
			t.Fatalf("budget %d: got ml=%d total=%d want ml=%d total=%d", budget, r.Ranked[0].TotalML, r.Ranked[0].Total, wantML, wantTotal)
		}
	}
}
