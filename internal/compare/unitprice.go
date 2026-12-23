package compare

import (
	"context"
)

// unitPrice 는 단위당 가격(총액 ÷ 지표량)이 낮은 순으로 비교한다.
// 각 판매 조건을 목표 지표량(Target)을 처음 넘는 수량(Target 이 0 이면 Quantity)만큼 산다고 보고
// 단위 가격은 분수로 정확히 비교한다. 표시용 반올림 값은 순위에 쓰지 않는다.
type unitPrice struct{}

func (unitPrice) Name() string { return "unit_price" }

func (unitPrice) Validate(c Cond) error {
	if c.Target < 0 || c.Target > MaxTarget {
		return ErrInvalidCondition
	}
	return validateCommon(c)
}

func (unitPrice) Calculate(ctx context.Context, in Input) (Result, error) {
	cond := in.Cond
	lim := cond.Limits.withDefaults()
	res := Result{Calculator: "unit_price"}
	ok, ex := Eligible(in.Items, cond, true, in.Now)
	res.Excluded = ex
	summarize(ok, in.Now, &res)

	kinds := costKindSet(cond.CostKinds)
	m := &meter{ctx: ctx, left: lim.MaxWork}
	used, over := map[int64]bool{}, map[int64]bool{}
	var combos []Combo
	for i := range ok {
		it := &ok[i]
		if err := m.spend(1); err != nil {
			return Result{}, err
		}
		units := cond.Quantity
		if cond.Target > 0 {
			units = ceilDiv(cond.Target, it.Metric)
		}
		if units <= 0 {
			units = 1
		}
		if units > MaxUnitsPerGroup || (it.Stock != nil && *it.Stock < units) {
			continue
		}
		o, good := singleOrder(it, kinds, units)
		if !good {
			continue
		}
		if cond.Budget != nil && o.Total > *cond.Budget {
			over[it.OfferID] = true
			continue
		}
		combos = append(combos, comboFromOrders([]Order{o}, cond.DisplayDiv))
	}
	less := func(a, b Combo) bool {
		if c := cmpFrac(a.Total, a.TotalMetric, b.Total, b.TotalMetric); c != 0 {
			return c < 0
		}
		return lessByTotal(a, b)
	}
	res.Work = lim.MaxWork - m.left
	finalize(&res, ok, combos, less, used, over, lim)
	return res, nil
}
