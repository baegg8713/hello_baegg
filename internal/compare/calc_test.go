package compare

import (
	"errors"
	"math/rand"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

func p(v int64) *int64 { return &v }

func freeShip() Shipping { return Shipping{Known: true} }

// water 는 테스트용 생수 후보를 만든다.
func water(id int64, ml, price int64, s Shipping) Candidate {
	return Candidate{
		OfferID: id, SellerID: id, Seller: string(rune('A' + id - 1)), Name: "생수",
		BundleML: ml, Price: price, Shipping: s, OptionFee: p(0),
		VerifiedAt: t0.Add(-time.Hour), TTL: 12 * time.Hour, Licensed: true, AdsAllowed: true,
	}
}

func run(t *testing.T, cands []Candidate, cond Cond) Result {
	t.Helper()
	r, err := Calculate(cands, cond, false, t0)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func ids(r Result) []int64 {
	var out []int64
	for _, c := range r.Ranked {
		out = append(out, c.Lines[0].OfferID)
	}
	return out
}

func TestWaterRanking(t *testing.T) {
	A := water(1, 20_000, 10_000, Shipping{Known: true, PerOrder: 3000})
	B := water(2, 24_000, 14_400, freeShip())

	t.Run("최소 20L 에서 A 가 1위", func(t *testing.T) {
		r := run(t, []Candidate{A, B}, Cond{MinML: 20_000})
		if r.Ranked[0].Lines[0].OfferID != 1 || r.Ranked[0].Total != 13_000 {
			t.Fatalf("1위=%+v", r.Ranked[0])
		}
		if r.Ranked[0].UnitPerL != 650 || r.Ranked[1].UnitPerL != 600 {
			t.Fatalf("L당 가격 A=%d B=%d", r.Ranked[0].UnitPerL, r.Ranked[1].UnitPerL)
		}
	})
	t.Run("최소 24L 에서 B 가 1위, A 는 두 묶음 23,000원", func(t *testing.T) {
		r := run(t, []Candidate{A, B}, Cond{MinML: 24_000})
		if r.Ranked[0].Lines[0].OfferID != 2 || r.Ranked[0].Total != 14_400 {
			t.Fatalf("1위=%+v", r.Ranked[0])
		}
		a := r.Ranked[1]
		if a.Lines[0].OfferID != 1 || a.Lines[0].Bundles != 2 || a.Total != 23_000 {
			t.Fatalf("A=%+v", a)
		}
	})
	t.Run("묶음당 배송비 3,000원이면 A 두 묶음은 26,000원", func(t *testing.T) {
		a := water(1, 20_000, 10_000, Shipping{Known: true, PerBundle: 3000})
		r := run(t, []Candidate{a}, Cond{MinML: 24_000})
		if r.Ranked[0].Total != 26_000 {
			t.Fatalf("total=%d", r.Ranked[0].Total)
		}
	})
	t.Run("예산 14,399원이면 결과 없음, 14,400원이면 B 포함", func(t *testing.T) {
		r := run(t, []Candidate{A, B}, Cond{MinML: 24_000, BudgetWon: p(14_399)})
		if len(r.Ranked) != 0 {
			t.Fatalf("결과가 있으면 안 됨: %+v", r.Ranked)
		}
		for _, e := range r.Excluded {
			if e.Reason != ReasonOverBudget {
				t.Fatalf("제외 사유=%s", e.Reason)
			}
		}
		r = run(t, []Candidate{A, B}, Cond{MinML: 24_000, BudgetWon: p(14_400)})
		if len(r.Ranked) != 1 || r.Ranked[0].Lines[0].OfferID != 2 {
			t.Fatalf("ranked=%+v", r.Ranked)
		}
	})
}

func TestShippingRules(t *testing.T) {
	t.Run("2만 원 이상 무료배송", func(t *testing.T) {
		c := water(1, 10_000, 10_000, Shipping{Known: true, PerOrder: 3000, FreeOver: p(20_000)})
		r := run(t, []Candidate{c}, Cond{MinML: 20_000})
		if got := r.Ranked[0]; got.Total != 20_000 || got.Lines[0].Shipping != 0 {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("무료배송 기준을 채우려고 더 사는 편이 쌀 때", func(t *testing.T) {
		c := water(1, 10_000, 9_000, Shipping{Known: true, PerOrder: 10_000, FreeOver: p(18_000)})
		r := run(t, []Candidate{c}, Cond{MinML: 10_000})
		if got := r.Ranked[0]; got.Total != 18_000 || got.Lines[0].Bundles != 2 {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("상자당 두 묶음, 세 묶음 주문, 상자당 3,000원", func(t *testing.T) {
		c := water(1, 10_000, 1_000, Shipping{Known: true, BundlesPerBox: 2, PerBox: 3000})
		r := run(t, []Candidate{c}, Cond{MinML: 30_000})
		if got := r.Ranked[0].Lines[0]; got.Bundles != 3 || got.Shipping != 6000 {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("주문당 옵션비는 한 번, 묶음당 옵션비는 수량만큼", func(t *testing.T) {
		c := water(1, 10_000, 1_000, freeShip())
		c.OptionFee = p(500)
		r := run(t, []Candidate{c}, Cond{MinML: 30_000})
		if got := r.Ranked[0].Lines[0].Option; got != 500 {
			t.Fatalf("주문당 옵션=%d", got)
		}
		c.OptionPerBundle = true
		r = run(t, []Candidate{c}, Cond{MinML: 30_000})
		if got := r.Ranked[0].Lines[0].Option; got != 1500 {
			t.Fatalf("묶음당 옵션=%d", got)
		}
	})
}

func TestTwoSellerCombination(t *testing.T) {
	X := water(1, 12_000, 6_000, freeShip())
	Y := water(2, 8_000, 4_500, freeShip())
	r := run(t, []Candidate{X, Y}, Cond{MinML: 20_000})
	top := r.Ranked[0]
	if top.Total != 10_500 || len(top.Lines) != 2 {
		t.Fatalf("top=%+v", top)
	}
	for _, l := range top.Lines {
		if l.Bundles != 1 {
			t.Fatalf("묶음=%d", l.Bundles)
		}
	}
}

func TestAppliance(t *testing.T) {
	wm := Candidate{
		OfferID: 1, SellerID: 1, Seller: "A", Appliance: true, Price: 500_000,
		Shipping: freeShip(), OptionFee: p(0), Install: p(30_000), Removal: p(20_000),
		VerifiedAt: t0, TTL: time.Hour, Licensed: true,
	}
	calc := func(c Candidate, cond Cond) Result {
		r, err := Calculate([]Candidate{c}, cond, true, t0.Add(time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if got := calc(wm, Cond{Install: true}).Ranked[0].Total; got != 530_000 {
		t.Fatalf("설치=%d", got)
	}
	if got := calc(wm, Cond{Removal: true}).Ranked[0].Total; got != 550_000 {
		t.Fatalf("수거=%d", got)
	}
	noRemoval := wm
	noRemoval.Removal = nil
	r := calc(noRemoval, Cond{Removal: true})
	if len(r.Ranked) != 0 || r.Excluded[0].Reason != ReasonRemovalUnknown {
		t.Fatalf("수거비 미확인은 제외: %+v", r)
	}
	if len(calc(noRemoval, Cond{Install: true}).Ranked) != 1 {
		t.Fatal("설치 질문에서는 수거비 미확인이어도 포함")
	}
}

func TestExclusions(t *testing.T) {
	A := water(1, 20_000, 10_000, freeShip())
	B := water(2, 20_000, 9_000, freeShip())

	t.Run("정확히 유효 시간이 지나면 제외, 후보 하나면 단독 후보", func(t *testing.T) {
		B := B
		B.VerifiedAt, B.TTL = t0.Add(-time.Hour), time.Hour
		r := run(t, []Candidate{A, B}, Cond{MinML: 20_000})
		if len(r.Ranked) != 1 || r.Ranked[0].Lines[0].OfferID != 1 || r.Eligible != 1 {
			t.Fatalf("%+v", r)
		}
		if r.Excluded[0].Reason != ReasonExpired {
			t.Fatalf("사유=%s", r.Excluded[0].Reason)
		}
	})
	t.Run("유효 시간 직전에는 포함", func(t *testing.T) {
		B := B
		B.VerifiedAt, B.TTL = t0.Add(-time.Hour), time.Hour+time.Nanosecond
		if r := run(t, []Candidate{B}, Cond{MinML: 20_000}); len(r.Ranked) != 1 {
			t.Fatal("포함되어야 함")
		}
	})
	t.Run("품절", func(t *testing.T) {
		B := B
		B.SoldOut = true
		r := run(t, []Candidate{A, B}, Cond{MinML: 20_000})
		if len(r.Ranked) != 1 || r.Excluded[0].Reason != ReasonSoldOut {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("미확인 비용은 무료로 처리하지 않는다", func(t *testing.T) {
		B := B
		B.Shipping.Known = false
		r := run(t, []Candidate{A, B}, Cond{MinML: 20_000})
		if r.Excluded[0].Reason != ReasonShippingUnknown {
			t.Fatalf("%+v", r.Excluded)
		}
		B = water(2, 20_000, 9_000, freeShip())
		B.OptionFee = nil
		r = run(t, []Candidate{A, B}, Cond{MinML: 20_000})
		if r.Excluded[0].Reason != ReasonOptionUnknown {
			t.Fatalf("%+v", r.Excluded)
		}
	})
	t.Run("권한 철회", func(t *testing.T) {
		B := B
		B.Licensed = false
		r := run(t, []Candidate{A, B}, Cond{MinML: 20_000})
		if len(r.Ranked) != 1 || r.Excluded[0].Reason != ReasonRevoked {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("재고가 모자라면 해당 수량 구성에서 제외", func(t *testing.T) {
		B := B
		B.Stock = p(1)
		r := run(t, []Candidate{B}, Cond{MinML: 40_000})
		if len(r.Ranked) != 0 || r.Excluded[0].Reason != ReasonStock {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("광고 불허 데이터가 있으면 광고 끔", func(t *testing.T) {
		B := B
		B.AdsAllowed = false
		if r := run(t, []Candidate{A, B}, Cond{MinML: 20_000}); r.AdsAllowed {
			t.Fatal("광고가 꺼져야 함")
		}
		if r := run(t, []Candidate{A}, Cond{MinML: 20_000}); !r.AdsAllowed {
			t.Fatal("광고가 허용되어야 함")
		}
	})
}

func TestTieBreak(t *testing.T) {
	a := water(7, 20_000, 10_000, freeShip())
	b := water(3, 20_000, 10_000, freeShip())
	if got := ids(run(t, []Candidate{a, b}, Cond{MinML: 20_000})); got[0] != 3 {
		t.Fatalf("동률은 ID 순: %v", got)
	}
	a.VerifiedAt = t0.Add(-10 * time.Minute) // 더 최근 확인
	if got := ids(run(t, []Candidate{a, b}, Cond{MinML: 20_000})); got[0] != 7 {
		t.Fatalf("최근 확인 우선: %v", got)
	}
	// 총액이 같으면 판매처가 적은 구성이 먼저
	x := water(1, 12_000, 6_000, freeShip())
	y := water(2, 8_000, 4_000, freeShip())
	z := water(3, 20_000, 10_000, freeShip())
	r := run(t, []Candidate{x, y, z}, Cond{MinML: 20_000})
	if len(r.Ranked[0].Lines) != 1 {
		t.Fatalf("%+v", r.Ranked[0])
	}
}

func TestCommissionDoesNotChangeRanking(t *testing.T) {
	// Candidate 에는 제휴 여부와 수수료 필드가 없다. 입력에서 제외되어 있음을 컴파일 타임에 고정한다.
	a := water(1, 20_000, 10_000, freeShip())
	b := water(2, 20_000, 11_000, freeShip())
	if got := ids(run(t, []Candidate{b, a}, Cond{MinML: 20_000})); got[0] != 1 {
		t.Fatal(got)
	}
}

func TestInvalidInputs(t *testing.T) {
	a := water(1, 20_000, 10_000, freeShip())
	bad := []Cond{
		{MinML: 0}, {MinML: -1}, {MinML: MaxMinML + 1},
		{MinML: 1000, BudgetWon: p(0)}, {MinML: 1000, BudgetWon: p(-5)}, {MinML: 1000, BudgetWon: p(MaxBudgetWon + 1)},
	}
	for _, c := range bad {
		if _, err := Calculate([]Candidate{a}, c, false, t0); !errors.Is(err, ErrInvalidCondition) {
			t.Errorf("%+v: err=%v", c, err)
		}
	}
	if _, err := Calculate(nil, Cond{MinML: 1000}, true, t0); !errors.Is(err, ErrInvalidCondition) {
		t.Errorf("가전에 용량 조건이 있으면 오류: %v", err)
	}
}

func TestOverflowIsExcludedNotWrapped(t *testing.T) {
	huge := water(1, 1_000, int64(1<<62), freeShip())
	r := run(t, []Candidate{huge}, Cond{MinML: 10_000})
	if len(r.Ranked) != 0 {
		t.Fatalf("오버플로 후보는 순위에 없어야 함: %+v", r.Ranked)
	}
	ok := water(2, 1_000, 100, freeShip())
	r = run(t, []Candidate{huge, ok}, Cond{MinML: 10_000})
	if len(r.Ranked) != 1 || r.Ranked[0].Total != 1000 {
		t.Fatalf("%+v", r.Ranked)
	}
}

func TestEffectiveTTL(t *testing.T) {
	if EffectiveTTL(time.Hour, 2*time.Hour) != time.Hour || EffectiveTTL(3*time.Hour, 2*time.Hour) != 2*time.Hour {
		t.Fatal("짧은 쪽이어야 함")
	}
}

// 무작위 소규모 데이터에서 계산 결과의 최저 총액을 완전 탐색과 대조한다.
func TestAgainstBruteForce(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	for iter := 0; iter < 600; iter++ {
		n := 1 + rng.Intn(3)
		var cands []Candidate
		for i := 0; i < n; i++ {
			s := Shipping{Known: true, PerOrder: int64(rng.Intn(4)) * 1000, PerBundle: int64(rng.Intn(3)) * 500}
			if rng.Intn(2) == 0 {
				s.BundlesPerBox, s.PerBox = int64(1+rng.Intn(3)), int64(rng.Intn(3))*700
			}
			if rng.Intn(2) == 0 {
				s.FreeOver = p(int64(5+rng.Intn(25)) * 1000)
			}
			c := water(int64(i+1), int64(3+rng.Intn(10))*1000, int64(2+rng.Intn(12))*1000, s)
			c.OptionFee = p(int64(rng.Intn(3)) * 300)
			c.OptionPerBundle = rng.Intn(2) == 0
			cands = append(cands, c)
		}
		minML := int64(1+rng.Intn(40)) * 1000
		cond := Cond{MinML: minML}
		got := run(t, cands, cond)
		want, ok := bruteForce(cands, cond)
		if !ok {
			t.Fatalf("iter %d: 완전 탐색 결과 없음", iter)
		}
		if len(got.Ranked) == 0 || got.Ranked[0].Total != want {
			t.Fatalf("iter %d: got=%v want=%d cands=%+v min=%d", iter, got.Ranked, want, cands, minML)
		}
		for _, c := range got.Ranked {
			if c.TotalML < minML {
				t.Fatalf("iter %d: 용량 부족 %+v", iter, c)
			}
		}
	}
}

// bruteForce 는 최대 두 판매처, 판매처당 0~60묶음을 모두 시도한 최저 총액이다.
func bruteForce(cands []Candidate, cond Cond) (int64, bool) {
	const maxN = 60
	best, found := int64(0), false
	consider := func(total int64) {
		if !found || total < best {
			best, found = total, true
		}
	}
	lines := func(c Candidate) [maxN + 1]*Line {
		var out [maxN + 1]*Line
		for n := int64(1); n <= maxN; n++ {
			if l, ok := lineFor(c, cond, n); ok {
				l := l
				out[n] = &l
			}
		}
		return out
	}
	all := make([][maxN + 1]*Line, len(cands))
	for i, c := range cands {
		all[i] = lines(c)
	}
	for i := range cands {
		for a := 1; a <= maxN; a++ {
			la := all[i][a]
			if la != nil && la.ML >= cond.MinML {
				consider(la.Total)
			}
			for j := i + 1; j < len(cands); j++ {
				for b := 1; b <= maxN; b++ {
					lb := all[j][b]
					if la != nil && lb != nil && la.ML+lb.ML >= cond.MinML {
						consider(la.Total + lb.Total)
					}
				}
			}
		}
	}
	return best, found
}
