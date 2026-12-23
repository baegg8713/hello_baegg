package compare

import (
	"context"
	"errors"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

func p(v int64) *int64 { return &v }

func freeShip() Shipping { return Shipping{Known: true} }

// opt 는 확인된 필수 옵션비다.
func opt(amount int64, basis string) Cost {
	return Cost{Kind: "option", Basis: basis, Amount: p(amount), Required: true}
}

// water 는 테스트용 생수 판매 조건이다. 한 판매 조건이 한 판매처다.
func water(id, ml, price int64, s Shipping) Item {
	return Item{
		OfferID: id, SellerID: id, Seller: string(rune('A' + id - 1)), Name: "생수",
		Metric: ml, Price: price, Shipping: s, Costs: []Cost{opt(0, BasisPerOrder)},
		VerifiedAt: t0.Add(-time.Hour), TTL: 12 * time.Hour, Licensed: true, AdsAllowed: true,
	}
}

func minReq(t *testing.T, items []Item, c Cond) Result {
	t.Helper()
	if c.DisplayDiv == 0 {
		c.DisplayDiv = 1000
	}
	r, err := Calculate(context.Background(), "min_requirement", Input{Items: items, Cond: c, Now: t0})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func budgetMaxRun(t *testing.T, items []Item, budget int64) Result {
	t.Helper()
	r, err := Calculate(context.Background(), "budget_max", Input{Items: items, Cond: Cond{Budget: &budget, DisplayDiv: 1000}, Now: t0})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func firstIDs(r Result) []int64 {
	var out []int64
	for _, c := range r.Ranked {
		out = append(out, c.Lines()[0].OfferID)
	}
	return out
}

func TestWaterRanking(t *testing.T) {
	A := water(1, 20_000, 10_000, Shipping{Known: true, PerOrder: 3000})
	B := water(2, 24_000, 14_400, freeShip())

	t.Run("최소 20L 에서 A 가 1위", func(t *testing.T) {
		r := minReq(t, []Item{A, B}, Cond{Target: 20_000})
		if r.Ranked[0].Lines()[0].OfferID != 1 || r.Ranked[0].Total != 13_000 {
			t.Fatalf("1위=%+v", r.Ranked[0])
		}
		if r.Ranked[0].UnitPrice != 650 || r.Ranked[1].UnitPrice != 600 {
			t.Fatalf("L당 가격 A=%d B=%d", r.Ranked[0].UnitPrice, r.Ranked[1].UnitPrice)
		}
	})
	t.Run("최소 24L 에서 B 가 1위, A 는 두 묶음 23,000원", func(t *testing.T) {
		r := minReq(t, []Item{A, B}, Cond{Target: 24_000})
		if r.Ranked[0].Lines()[0].OfferID != 2 || r.Ranked[0].Total != 14_400 {
			t.Fatalf("1위=%+v", r.Ranked[0])
		}
		a := r.Ranked[1]
		if a.Lines()[0].OfferID != 1 || a.Lines()[0].Units != 2 || a.Total != 23_000 {
			t.Fatalf("A=%+v", a)
		}
	})
	t.Run("묶음당 배송비 3,000원이면 A 두 묶음은 26,000원", func(t *testing.T) {
		a := water(1, 20_000, 10_000, Shipping{Known: true, PerUnit: 3000})
		r := minReq(t, []Item{a}, Cond{Target: 24_000})
		if r.Ranked[0].Total != 26_000 {
			t.Fatalf("total=%d", r.Ranked[0].Total)
		}
	})
	t.Run("예산 14,399원이면 결과 없음, 14,400원이면 B 포함", func(t *testing.T) {
		r := minReq(t, []Item{A, B}, Cond{Target: 24_000, Budget: p(14_399)})
		if len(r.Ranked) != 0 {
			t.Fatalf("결과가 있으면 안 됨: %+v", r.Ranked)
		}
		for _, e := range r.Excluded {
			if e.Reason != ReasonOverBudget {
				t.Fatalf("제외 사유=%s", e.Reason)
			}
		}
		r = minReq(t, []Item{A, B}, Cond{Target: 24_000, Budget: p(14_400)})
		if len(r.Ranked) != 1 || r.Ranked[0].Lines()[0].OfferID != 2 {
			t.Fatalf("ranked=%+v", r.Ranked)
		}
	})
	t.Run("결과에 정책·확인 시각·다음 만료 시각이 담긴다", func(t *testing.T) {
		a := A
		a.Shipping.PolicyID, a.Shipping.PolicyVersion = 7, 3
		r := minReq(t, []Item{a, B}, Cond{Target: 20_000})
		o := r.Ranked[0].Orders[0]
		if o.PolicyID != 7 || o.PolicyVersion != 3 || o.Shipping != 3000 || o.Goods != 10_000 {
			t.Fatalf("%+v", o)
		}
		if !r.Ranked[0].OldestVerified.Equal(t0.Add(-time.Hour)) || !r.NextExpiry.Equal(t0.Add(11*time.Hour)) {
			t.Fatalf("확인=%v 만료=%v", r.Ranked[0].OldestVerified, r.NextExpiry)
		}
	})
}

func TestShippingRules(t *testing.T) {
	t.Run("2만 원 이상 무료배송", func(t *testing.T) {
		c := water(1, 10_000, 10_000, Shipping{Known: true, PerOrder: 3000, FreeOver: p(20_000)})
		r := minReq(t, []Item{c}, Cond{Target: 20_000})
		if got := r.Ranked[0]; got.Total != 20_000 || got.Orders[0].Shipping != 0 {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("무료배송 기준을 채우려고 더 사는 편이 쌀 때", func(t *testing.T) {
		c := water(1, 10_000, 9_000, Shipping{Known: true, PerOrder: 10_000, FreeOver: p(18_000)})
		r := minReq(t, []Item{c}, Cond{Target: 10_000})
		if got := r.Ranked[0]; got.Total != 18_000 || got.Lines()[0].Units != 2 {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("상자당 두 묶음, 세 묶음 주문, 상자당 3,000원", func(t *testing.T) {
		c := water(1, 10_000, 1_000, Shipping{Known: true, BundlesPerBox: 2, PerBox: 3000})
		r := minReq(t, []Item{c}, Cond{Target: 30_000})
		if got := r.Ranked[0]; got.Lines()[0].Units != 3 || got.Orders[0].Shipping != 6000 {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("무게 기준 배송비는 단계당 올림", func(t *testing.T) {
		c := water(1, 10_000, 1_000, Shipping{Known: true, PerWeight: 500, WeightStepG: 1000})
		c.WeightG = 1_500
		r := minReq(t, []Item{c}, Cond{Target: 20_000}) // 2묶음 = 3,000g → 3단계
		if got := r.Ranked[0].Orders[0].Shipping; got != 1500 {
			t.Fatalf("무게 배송비=%d", got)
		}
		c.WeightG = 0
		r = minReq(t, []Item{c}, Cond{Target: 20_000})
		if len(r.Ranked) != 0 || r.Excluded[0].Reason != ReasonWeightUnknown {
			t.Fatalf("무게 미확인은 제외: %+v", r.Excluded)
		}
	})
	t.Run("지역 추가 배송비는 무료배송이어도 부과", func(t *testing.T) {
		c := water(1, 10_000, 10_000, Shipping{Known: true, PerOrder: 3000, FreeOver: p(10_000), Surcharge: 4000})
		r := minReq(t, []Item{c}, Cond{Target: 10_000})
		if got := r.Ranked[0]; got.Total != 14_000 || got.Orders[0].Surcharge != 4000 {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("부가 비용: 주문당은 한 번, 단위당은 수량만큼, 판매 조건당은 한 번", func(t *testing.T) {
		for _, tc := range []struct {
			basis string
			want  int64
		}{{BasisPerOrder, 500}, {BasisPerUnit, 1500}, {BasisPerLine, 500}} {
			c := water(1, 10_000, 1_000, freeShip())
			c.Costs = []Cost{opt(500, tc.basis)}
			r := minReq(t, []Item{c}, Cond{Target: 30_000})
			if got := r.Ranked[0].Lines()[0].CostTotal; got != tc.want {
				t.Fatalf("%s: %d want %d", tc.basis, got, tc.want)
			}
		}
	})
	t.Run("비용 면제 기준", func(t *testing.T) {
		c := water(1, 10_000, 5_000, freeShip())
		c.Costs = []Cost{{Kind: "option", Basis: BasisPerOrder, Amount: p(2000), Required: true, WaiveOver: p(10_000)}}
		if got := minReq(t, []Item{c}, Cond{Target: 10_000}).Ranked[0]; got.CostTotal != 2000 && got.Total != 7000 {
			t.Fatalf("1개: %+v", got)
		}
		// 2개(10,000원)면 면제되므로 2개를 사는 편이 1개(7,000)보다 싼 경우: 10,000 > 7,000 이라 1개 유지
		if got := minReq(t, []Item{c}, Cond{Target: 20_000}).Ranked[0]; got.Total != 10_000 || got.CostTotal != 0 {
			t.Fatalf("2개: %+v", got)
		}
	})
}

func TestTwoSellerCombination(t *testing.T) {
	X := water(1, 12_000, 6_000, freeShip())
	Y := water(2, 8_000, 4_500, freeShip())
	r := minReq(t, []Item{X, Y}, Cond{Target: 20_000})
	top := r.Ranked[0]
	if top.Total != 10_500 || len(top.Orders) != 2 || top.Sellers() != 2 {
		t.Fatalf("top=%+v", top)
	}
	for _, l := range top.Lines() {
		if l.Units != 1 {
			t.Fatalf("묶음=%d", l.Units)
		}
	}
	// 판매처 수 상한 1 이면 조합하지 않는다.
	r = minReq(t, []Item{X, Y}, Cond{Target: 20_000, MaxSellers: 1})
	if r.Ranked[0].Sellers() != 1 || r.Ranked[0].Total == 10_500 {
		t.Fatalf("상한 1: %+v", r.Ranked[0])
	}
	for _, bad := range []int{3, -1} {
		if _, err := Calculate(context.Background(), "min_requirement", Input{Items: []Item{X}, Cond: Cond{Target: 1000, MaxSellers: bad}, Now: t0}); !errors.Is(err, ErrInvalidCondition) {
			t.Fatalf("MaxSellers %d 는 오류: %v", bad, err)
		}
	}
}

// TASK-24: 같은 판매처·같은 배송 그룹의 상품은 주문당 고정비를 한 번만 적용한다.
func TestSameSellerBundledShipping(t *testing.T) {
	ship := Shipping{Known: true, PerOrder: 3000, PolicyID: 1}
	a12 := Item{OfferID: 1, SellerID: 1, Seller: "A", Name: "12L", GroupKey: "g1", Price: 6000, Metric: 12_000, Shipping: ship,
		Costs: []Cost{opt(0, BasisPerOrder)}, VerifiedAt: t0, TTL: time.Hour * 12, Licensed: true}
	a8 := a12
	a8.OfferID, a8.Name, a8.Price, a8.Metric = 2, "8L", 3500, 8_000
	b20 := water(3, 20_000, 13_000, freeShip())
	b20.SellerID, b20.Seller = 2, "B"
	r := minReq(t, []Item{a12, a8, b20}, Cond{Target: 20_000})
	top := r.Ranked[0]
	if top.Total != 12_500 || top.Orders[0].Seller != "A" || len(top.Orders) != 1 || len(top.Orders[0].Lines) != 2 {
		t.Fatalf("A 가 12,500원으로 1위여야 함: %+v", top)
	}
	if top.Orders[0].Shipping != 3000 {
		t.Fatalf("주문당 배송비는 한 번: %d", top.Orders[0].Shipping)
	}
	if r.Ranked[1].Total != 13_000 {
		t.Fatalf("B 13,000: %+v", r.Ranked[1])
	}

	// 배송 그룹이 다르면(또는 그룹이 없으면) 배송비를 따로 계산한다: 9,500 + 3,000 + 3,000
	// 재고를 1개씩으로 제한해 두 판매 조건을 모두 사야 하는 상황을 만든다.
	a12.Stock, a8.Stock = p(1), p(1)
	a12.GroupKey, a8.GroupKey = "g1", "g2"
	r = minReq(t, []Item{a12, a8}, Cond{Target: 20_000})
	if top := r.Ranked[0]; top.Total != 15_500 || len(top.Orders) != 2 {
		t.Fatalf("그룹이 다르면 배송비 2회: %+v", top)
	}
	a12.GroupKey, a8.GroupKey = "", ""
	r = minReq(t, []Item{a12, a8}, Cond{Target: 20_000})
	if top := r.Ranked[0]; top.Total != 15_500 {
		t.Fatalf("그룹이 없으면 독립 주문: %+v", top)
	}
	// 판매처 수 상한은 판매처 단위이므로, 한 판매처의 두 주문은 상한 1 에서도 허용된다.
	r = minReq(t, []Item{a12, a8}, Cond{Target: 20_000, MaxSellers: 1})
	if len(r.Ranked) != 1 || r.Ranked[0].Total != 15_500 || r.Ranked[0].Sellers() != 1 {
		t.Fatalf("%+v", r.Ranked)
	}
}

func TestMixedGroupCosts(t *testing.T) {
	ship := Shipping{Known: true, PerUnit: 100, FreeOver: p(10_000)}
	a := Item{OfferID: 1, SellerID: 1, Seller: "A", Name: "a", GroupKey: "g", Price: 4000, Metric: 1, Shipping: ship,
		Costs: []Cost{opt(300, BasisPerOrder)}, VerifiedAt: t0, TTL: time.Hour, Licensed: true}
	a.Stock = p(1)
	b := a
	b.OfferID, b.Name, b.Price = 2, "b", 6000
	b.Costs = []Cost{opt(500, BasisPerOrder)}
	r := minReq(t, []Item{a, b}, Cond{Target: 2, DisplayDiv: 1})
	top := r.Ranked[0]
	// a+b = 10,000 → 무료배송, 주문당 옵션비는 큰 쪽 500 한 번
	if top.Total != 10_500 || top.Orders[0].Shipping != 0 || top.Orders[0].CostTotal != 500 {
		t.Fatalf("%+v", top)
	}
}

func TestAppliance(t *testing.T) {
	wm := Item{
		OfferID: 1, SellerID: 1, Seller: "A", Name: "세탁기", Price: 500_000,
		Shipping: freeShip(), VerifiedAt: t0, TTL: time.Hour, Licensed: true,
		Costs: []Cost{opt(0, BasisPerOrder),
			{Kind: "install", Basis: BasisPerUnit, Amount: p(30_000)},
			{Kind: "removal", Basis: BasisPerUnit, Amount: p(20_000)}},
	}
	calc := func(it Item, kinds ...string) Result {
		r, err := Calculate(context.Background(), "lowest_total", Input{Items: []Item{it}, Cond: Cond{CostKinds: kinds}, Now: t0.Add(time.Minute)})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if got := calc(wm).Ranked[0].Total; got != 500_000 {
		t.Fatalf("본체=%d", got)
	}
	if got := calc(wm, "install").Ranked[0].Total; got != 530_000 {
		t.Fatalf("설치=%d", got)
	}
	r := calc(wm, "install", "removal")
	if got := r.Ranked[0].Total; got != 550_000 {
		t.Fatalf("수거=%d", got)
	}
	if k := r.CostKinds; len(k) != 3 || k[0] != "option" || k[1] != "install" || k[2] != "removal" {
		t.Fatalf("비용 종류 순서 %v", k)
	}
	// 수거비 미확인 → 수거 질문에서 제외, 설치 질문에는 남는다.
	noRemoval := wm
	noRemoval.Costs = []Cost{opt(0, BasisPerOrder), {Kind: "install", Basis: BasisPerUnit, Amount: p(30_000)}, {Kind: "removal", Basis: BasisPerUnit}}
	if r := calc(noRemoval, "install", "removal"); len(r.Ranked) != 0 || r.Excluded[0].Reason != ReasonCostUnknown("removal") {
		t.Fatalf("수거비 미확인은 제외: %+v", r)
	}
	// 수거 비용 행 자체가 없는 경우도 미확인이다.
	noRow := wm
	noRow.Costs = []Cost{opt(0, BasisPerOrder), {Kind: "install", Basis: BasisPerUnit, Amount: p(30_000)}}
	if r := calc(noRow, "install", "removal"); len(r.Ranked) != 0 || r.Excluded[0].Reason != "수거비 미확인" {
		t.Fatalf("행 없음 = 미확인: %+v", r.Excluded)
	}
	if len(calc(noRemoval, "install").Ranked) != 1 {
		t.Fatal("설치 질문에서는 수거비 미확인이어도 포함")
	}
	// 필수 표시된 비용은 질문이 고르지 않아도 항상 포함하고, 미확인이면 제외한다.
	kit := wm
	kit.Costs = append([]Cost{}, wm.Costs...)
	kit.Costs = append(kit.Costs, Cost{Kind: "kit", Basis: BasisPerUnit, Amount: p(25_000), Required: true})
	if got := calc(kit).Ranked[0].Total; got != 525_000 {
		t.Fatalf("필수 키트=%d", got)
	}
	kit.Costs[len(kit.Costs)-1].Amount = nil
	if r := calc(kit); len(r.Ranked) != 0 || r.Excluded[0].Reason != "호환 키트 비용 미확인" {
		t.Fatalf("필수 키트 미확인: %+v", r.Excluded)
	}
	// 0(무료로 확인)과 nil(미확인)은 다르다.
	free := wm
	free.Costs = []Cost{opt(0, BasisPerOrder), {Kind: "install", Basis: BasisPerUnit, Amount: p(0)}}
	if got := calc(free, "install").Ranked[0].Total; got != 500_000 {
		t.Fatalf("무료 설치=%d", got)
	}
}

func TestExclusions(t *testing.T) {
	A := water(1, 20_000, 10_000, freeShip())
	B := water(2, 20_000, 9_000, freeShip())

	t.Run("정확히 유효 시간이 지나면 제외, 후보 하나면 단독 후보", func(t *testing.T) {
		B := B
		B.VerifiedAt, B.TTL = t0.Add(-time.Hour), time.Hour
		r := minReq(t, []Item{A, B}, Cond{Target: 20_000})
		if len(r.Ranked) != 1 || r.Ranked[0].Lines()[0].OfferID != 1 || r.Eligible != 1 {
			t.Fatalf("%+v", r)
		}
		if r.Excluded[0].Reason != ReasonExpired {
			t.Fatalf("사유=%s", r.Excluded[0].Reason)
		}
	})
	t.Run("유효 시간 직전에는 포함", func(t *testing.T) {
		B := B
		B.VerifiedAt, B.TTL = t0.Add(-time.Hour), time.Hour+time.Nanosecond
		if r := minReq(t, []Item{B}, Cond{Target: 20_000}); len(r.Ranked) != 1 {
			t.Fatal("포함되어야 함")
		}
	})
	t.Run("품절", func(t *testing.T) {
		B := B
		B.SoldOut = true
		r := minReq(t, []Item{A, B}, Cond{Target: 20_000})
		if len(r.Ranked) != 1 || r.Excluded[0].Reason != ReasonSoldOut {
			t.Fatalf("%+v", r)
		}
		B.SoldOut, B.Stock = false, p(0)
		if r := minReq(t, []Item{B}, Cond{Target: 20_000}); r.Excluded[0].Reason != ReasonSoldOut {
			t.Fatal("재고 0 은 품절")
		}
	})
	t.Run("미확인 비용은 무료로 처리하지 않는다", func(t *testing.T) {
		B := B
		B.Shipping.Known = false
		r := minReq(t, []Item{A, B}, Cond{Target: 20_000})
		if r.Excluded[0].Reason != ReasonShippingUnknown {
			t.Fatalf("%+v", r.Excluded)
		}
		B = water(2, 20_000, 9_000, freeShip())
		B.Costs = []Cost{{Kind: "option", Basis: BasisPerOrder, Required: true}}
		r = minReq(t, []Item{A, B}, Cond{Target: 20_000})
		if r.Excluded[0].Reason != "필수 옵션비 미확인" {
			t.Fatalf("%+v", r.Excluded)
		}
	})
	t.Run("권한 철회", func(t *testing.T) {
		B := B
		B.Licensed = false
		r := minReq(t, []Item{A, B}, Cond{Target: 20_000})
		if len(r.Ranked) != 1 || r.Excluded[0].Reason != ReasonRevoked {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("조건 불일치 사유는 그대로 전달", func(t *testing.T) {
		B := B
		B.Mismatch = "모델 불일치"
		r := minReq(t, []Item{A, B}, Cond{Target: 20_000})
		if r.Excluded[0].Reason != "모델 불일치" {
			t.Fatalf("%+v", r.Excluded)
		}
	})
	t.Run("지표 없음", func(t *testing.T) {
		B := B
		B.Metric = 0
		if r := minReq(t, []Item{B}, Cond{Target: 20_000}); r.Excluded[0].Reason != ReasonNoMetric {
			t.Fatalf("%+v", r.Excluded)
		}
	})
	t.Run("재고가 모자라면 해당 수량 구성에서 제외", func(t *testing.T) {
		B := B
		B.Stock = p(1)
		r := minReq(t, []Item{B}, Cond{Target: 40_000})
		if len(r.Ranked) != 0 || r.Excluded[0].Reason != ReasonStock {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("광고 불허 데이터가 있으면 광고 끔", func(t *testing.T) {
		B := B
		B.AdsAllowed = false
		if r := minReq(t, []Item{A, B}, Cond{Target: 20_000}); r.AdsAllowed {
			t.Fatal("광고가 꺼져야 함")
		}
		if r := minReq(t, []Item{A}, Cond{Target: 20_000}); !r.AdsAllowed {
			t.Fatal("광고가 허용되어야 함")
		}
	})
}

func TestTieBreak(t *testing.T) {
	a := water(7, 20_000, 10_000, freeShip())
	b := water(3, 20_000, 10_000, freeShip())
	if got := firstIDs(minReq(t, []Item{a, b}, Cond{Target: 20_000})); got[0] != 3 {
		t.Fatalf("동률은 ID 순: %v", got)
	}
	a.VerifiedAt = t0.Add(-10 * time.Minute) // 더 최근 확인
	if got := firstIDs(minReq(t, []Item{a, b}, Cond{Target: 20_000})); got[0] != 7 {
		t.Fatalf("최근 확인 우선: %v", got)
	}
	x := water(1, 12_000, 6_000, freeShip())
	y := water(2, 8_000, 4_000, freeShip())
	z := water(3, 20_000, 10_000, freeShip())
	r := minReq(t, []Item{x, y, z}, Cond{Target: 20_000})
	if r.Ranked[0].Sellers() != 1 {
		t.Fatalf("총액이 같으면 판매처가 적은 구성이 먼저: %+v", r.Ranked[0])
	}
}

func TestCommissionIsNotAnInput(t *testing.T) {
	// Item 에는 제휴 여부와 수수료 필드가 없다. 순위는 가격만으로 결정된다.
	a := water(1, 20_000, 10_000, freeShip())
	b := water(2, 20_000, 11_000, freeShip())
	if got := firstIDs(minReq(t, []Item{b, a}, Cond{Target: 20_000})); got[0] != 1 {
		t.Fatal(got)
	}
}

func TestInvalidInputs(t *testing.T) {
	a := water(1, 20_000, 10_000, freeShip())
	run := func(name string, c Cond) error {
		_, err := Calculate(context.Background(), name, Input{Items: []Item{a}, Cond: c, Now: t0})
		return err
	}
	for _, c := range []Cond{{Target: 0}, {Target: -1}, {Target: MaxTarget + 1},
		{Target: 1000, Budget: p(0)}, {Target: 1000, Budget: p(-5)}, {Target: 1000, Budget: p(MaxBudgetWon + 1)}, {Target: 1000, Quantity: -1}, {Target: 1000, Quantity: MaxQuantity + 1}} {
		if err := run("min_requirement", c); !errors.Is(err, ErrInvalidCondition) {
			t.Errorf("%+v: err=%v", c, err)
		}
	}
	if err := run("budget_max", Cond{}); !errors.Is(err, ErrInvalidCondition) {
		t.Errorf("예산 없음: %v", err)
	}
	if err := run("nope", Cond{}); !errors.Is(err, ErrUnknownCalculator) {
		t.Errorf("알 수 없는 방식: %v", err)
	}
	if err := run("unit_price", Cond{Target: -1}); !errors.Is(err, ErrInvalidCondition) {
		t.Errorf("unit_price: %v", err)
	}
}

func TestOverflowIsExcludedNotWrapped(t *testing.T) {
	huge := water(1, 1_000, int64(1<<62), freeShip())
	if r := minReq(t, []Item{huge}, Cond{Target: 10_000}); len(r.Ranked) != 0 {
		t.Fatalf("오버플로 후보는 순위에 없어야 함: %+v", r.Ranked)
	}
	ok := water(2, 1_000, 100, freeShip())
	r := minReq(t, []Item{huge, ok}, Cond{Target: 10_000})
	if len(r.Ranked) != 1 || r.Ranked[0].Total != 1000 {
		t.Fatalf("%+v", r.Ranked)
	}
	// 배송비·옵션비 합산 오버플로
	c := water(3, 1_000, 100, Shipping{Known: true, PerOrder: 1<<63 - 1})
	c.Costs = []Cost{opt(10, BasisPerOrder)}
	if r := minReq(t, []Item{c}, Cond{Target: 1000}); len(r.Ranked) != 0 {
		t.Fatalf("합산 오버플로: %+v", r.Ranked)
	}
}

func TestEffectiveTTL(t *testing.T) {
	if EffectiveTTL(time.Hour, 2*time.Hour) != time.Hour || EffectiveTTL(3*time.Hour, 2*time.Hour) != 2*time.Hour {
		t.Fatal("짧은 쪽이어야 함")
	}
}

func TestLowestTotalAndUnitPrice(t *testing.T) {
	mk := func(id, price int64, metric int64, ship int64) Item {
		it := water(id, metric, price, Shipping{Known: true, PerOrder: ship})
		return it
	}
	// SSD 2TB: A 150,000 + 배송 3,000, B 148,000 + 배송 5,000, C 149,000 무료
	items := []Item{mk(1, 150_000, 2_000, 3000), mk(2, 148_000, 2_000, 5000), mk(3, 149_000, 2_000, 0)}
	r, err := Calculate(context.Background(), "lowest_total", Input{Items: items, Cond: Cond{}, Now: t0})
	if err != nil {
		t.Fatal(err)
	}
	if ids := firstIDs(r); ids[0] != 3 || ids[1] != 1 || ids[2] != 2 {
		t.Fatalf("lowest_total 순서 %v", ids)
	}
	// 수량 2: C 298,000, A 306,000(배송 3,000 한 번), B 301,000
	r, _ = Calculate(context.Background(), "lowest_total", Input{Items: items, Cond: Cond{Quantity: 2}, Now: t0})
	if r.Ranked[0].Total != 298_000 || r.Ranked[0].Lines()[0].Units != 2 {
		t.Fatalf("수량 2: %+v", r.Ranked[0])
	}
	// 예산 상한
	r, _ = Calculate(context.Background(), "lowest_total", Input{Items: items, Cond: Cond{Budget: p(150_000)}, Now: t0})
	if len(r.Ranked) != 1 || r.Excluded[0].Reason != ReasonOverBudget {
		t.Fatalf("예산 상한: %+v", r)
	}
	// 단위 가격: 분수로 정확히 비교한다. 3,334원/1단위 vs 10,001원/3단위 (3,334 > 3,333.67)
	a := water(1, 1, 3334, freeShip())
	b := water(2, 3, 10_001, freeShip())
	r, err = Calculate(context.Background(), "unit_price", Input{Items: []Item{a, b}, Cond: Cond{Target: 3, DisplayDiv: 1}, Now: t0})
	if err != nil {
		t.Fatal(err)
	}
	// a 는 3개 → 10,002원(3,334/단위), b 는 1묶음 10,001원(3,333.67/단위): b 가 1위
	if ids := firstIDs(r); ids[0] != 2 {
		t.Fatalf("단위 가격 순위 %v %+v", ids, r.Ranked)
	}
	if r.Ranked[0].UnitPrice != 3334 || r.Ranked[1].UnitPrice != 3334 {
		t.Fatalf("표시용 반올림은 같을 수 있다: %d %d", r.Ranked[0].UnitPrice, r.Ranked[1].UnitPrice)
	}
}

func TestRegistry(t *testing.T) {
	want := []string{"budget_max", "lowest_total", "min_requirement", "unit_price"}
	got := Names()
	if len(got) < len(want) {
		t.Fatal(got)
	}
	for _, w := range want {
		if _, ok := Get(w); !ok {
			t.Fatalf("%s 미등록", w)
		}
	}
	defer func() {
		if recover() == nil {
			t.Fatal("중복 등록은 panic")
		}
	}()
	Register(minRequirement{})
}

func TestContextCancelAndLimits(t *testing.T) {
	var items []Item
	for i := int64(1); i <= 40; i++ {
		items = append(items, water(i, 1_000+i, 900+i, Shipping{Known: true, PerOrder: 100, FreeOver: p(50_000)}))
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Calculate(ctx, "min_requirement", Input{Items: items, Cond: Cond{Target: 3_000_000, Limits: Limits{MaxWork: 1 << 40}}, Now: t0})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("취소: %v", err)
	}
	_, err = Calculate(context.Background(), "min_requirement", Input{Items: items, Cond: Cond{Target: 3_000_000, Limits: Limits{MaxWork: 10}}, Now: t0})
	if !errors.Is(err, ErrTooComplex) {
		t.Fatalf("작업량 상한: %v", err)
	}
	_, err = Calculate(context.Background(), "min_requirement", Input{Items: items, Cond: Cond{Target: 1000, Limits: Limits{MaxItems: 10}}, Now: t0})
	if !errors.Is(err, ErrTooComplex) {
		t.Fatalf("후보 수 상한: %v", err)
	}
	r, err := Calculate(context.Background(), "min_requirement", Input{Items: items, Cond: Cond{Target: 3000, Limits: Limits{MaxResults: 5}}, Now: t0})
	if err != nil || len(r.Ranked) != 5 || r.Ranked[4].Rank != 5 {
		t.Fatalf("결과 수 제한: %v %d", err, len(r.Ranked))
	}
}

func TestGroupEnumerationLimitSetsTruncated(t *testing.T) {
	ship := Shipping{Known: true, PerOrder: 100}
	var items []Item
	for i := int64(1); i <= 6; i++ {
		items = append(items, Item{OfferID: i, SellerID: 1, Seller: "A", Name: "x", GroupKey: "g", Price: 100 * i, Metric: i, Shipping: ship,
			Costs: []Cost{opt(0, BasisPerOrder)}, VerifiedAt: t0, TTL: time.Hour, Licensed: true})
	}
	r, err := Calculate(context.Background(), "min_requirement", Input{Items: items, Cond: Cond{Target: 60, DisplayDiv: 1, Limits: Limits{MaxVectors: 200}}, Now: t0.Add(time.Minute)})
	if err != nil || !r.Truncated || len(r.Ranked) == 0 {
		t.Fatalf("truncated=%v err=%v", r.Truncated, err)
	}
	r2, err := Calculate(context.Background(), "min_requirement", Input{Items: items, Cond: Cond{Target: 6, DisplayDiv: 1}, Now: t0.Add(time.Minute)})
	if err != nil || r2.Truncated {
		t.Fatalf("상한 안에서는 truncated 아님: %v %v", r2.Truncated, err)
	}
}
