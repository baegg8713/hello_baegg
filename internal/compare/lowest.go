package compare

import "context"

// lowestTotal 은 판매 조건 하나를 정해진 수량만큼 사는 최저 결제 금액 계산기다.
// 동일 모델·특정 규격 비교, 설치비·키트 같은 필수 부가 비용 포함 비교에 쓴다.
// 판매 조건끼리는 합치지 않고 서로 대체 후보로 비교한다.
type lowestTotal struct{}

func (lowestTotal) Name() string { return "lowest_total" }

func (lowestTotal) Validate(c Cond) error { return validateCommon(c) }

func (lowestTotal) Calculate(ctx context.Context, in Input) (Result, error) {
	cond := in.Cond
	lim := cond.Limits.withDefaults()
	res := Result{Calculator: "lowest_total"}
	ok, ex := Eligible(in.Items, cond, false, in.Now)
	res.Excluded = ex
	summarize(ok, in.Now, &res)

	qty := cond.Quantity
	if qty <= 0 {
		qty = 1
	}
	kinds := costKindSet(cond.CostKinds)
	m := &meter{ctx: ctx, left: lim.MaxWork}
	used, over := map[int64]bool{}, map[int64]bool{}
	var combos []Combo
	for i := range ok {
		it := &ok[i]
		if err := m.spend(1); err != nil {
			return Result{}, err
		}
		if it.Stock != nil && *it.Stock < qty {
			continue
		}
		o, good := singleOrder(it, kinds, qty)
		if !good {
			continue
		}
		if cond.Budget != nil && o.Total > *cond.Budget {
			over[it.OfferID] = true
			continue
		}
		combos = append(combos, comboFromOrders([]Order{o}, cond.DisplayDiv))
	}
	res.Work = lim.MaxWork - m.left
	finalize(&res, ok, combos, lessByTotal, used, over, lim)
	return res, nil
}
