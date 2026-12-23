package compare

import (
	"context"
	"sort"
)

// budgetMax 는 "예산 안에서 가장 많이 살 수 있는 구성" 계산기다. 동률이면 총액이 낮은 쪽이 앞선다.
// 무료배송 기준 때문에 총액이 수량에 대해 단조롭지 않아 수량을 모두 열거하되, 판매처마다
// 파레토 프런티어로 줄이고 판매처 쌍은 이진 탐색으로 맞춘다.
type budgetMax struct{}

func (budgetMax) Name() string { return "budget_max" }

func (budgetMax) Validate(c Cond) error {
	if c.Budget == nil {
		return ErrInvalidCondition
	}
	return validateCommon(c)
}

func (budgetMax) Calculate(ctx context.Context, in Input) (Result, error) {
	cond := in.Cond
	lim := cond.Limits.withDefaults()
	budget := *cond.Budget
	res := Result{Calculator: "budget_max"}
	ok, ex := Eligible(in.Items, cond, true, in.Now)
	res.Excluded = ex
	summarize(ok, in.Now, &res)

	kinds := costKindSet(cond.CostKinds)
	ids, groupsBy := bySeller(groupsOf(ok, kinds))
	m := &meter{ctx: ctx, left: lim.MaxWork}
	p := enumParams{mode: modeBudget, budget: budget, maxVectors: lim.MaxVectors}

	sps := make([]*sellerPlan, 0, len(ids))
	for _, id := range ids {
		front, tr, err := sellerFrontier(groupsBy[id], p, lim, m)
		if err != nil {
			return Result{}, err
		}
		res.Truncated = res.Truncated || tr
		sp := &sellerPlan{id: id, front: front}
		if last := front[len(front)-1]; last.metric > 0 {
			sp.single = last
		}
		sps = append(sps, sp)
	}

	better := func(metricA, costA, metricB, costB int64) bool {
		if metricA != metricB {
			return metricA > metricB
		}
		return costA < costB
	}
	var combos []Combo
	for _, sp := range sps {
		if sp.single == nil {
			continue
		}
		if cb, good := buildCombo(sp.single, cond.DisplayDiv); good {
			combos = append(combos, cb)
		}
	}
	if maxSellers(cond) >= 2 {
		for i := 0; i < len(sps); i++ {
			for j := i + 1; j < len(sps); j++ {
				if err := m.spend(int64(len(sps[i].front)) + 1); err != nil {
					return Result{}, err
				}
				best := bestBudgetPair(sps[i], sps[j], budget)
				if best == nil {
					continue
				}
				if (sps[i].single != nil && !better(best.metric, best.cost, sps[i].single.metric, sps[i].single.cost)) ||
					(sps[j].single != nil && !better(best.metric, best.cost, sps[j].single.metric, sps[j].single.cost)) {
					continue
				}
				if cb, good := buildCombo(best, cond.DisplayDiv); good {
					combos = append(combos, cb)
				}
			}
		}
	}
	used, over := map[int64]bool{}, map[int64]bool{}
	for _, it := range ok {
		over[it.OfferID] = true // 예산 안에서 하나도 못 사는 판매 조건의 사유
	}
	res.Work = lim.MaxWork - m.left
	finalize(&res, ok, combos, lessByMetric, used, over, lim)
	return res, nil
}

// bestBudgetPair 는 두 판매처가 각각 1 이상을 사서 예산 안에서 지표량이 가장 큰 조합이다.
func bestBudgetPair(a, b *sellerPlan, budget int64) *plan {
	var best *plan
	for _, p := range a.front {
		if p.metric <= 0 {
			continue
		}
		rem := budget - p.cost
		// b.front 는 비용 오름차순·지표량 오름차순: 남은 예산 이하 중 마지막 계획이 지표량 최대다.
		k := sort.Search(len(b.front), func(i int) bool { return b.front[i].cost > rem }) - 1
		if k < 0 || b.front[k].metric <= 0 {
			continue
		}
		q := b.front[k]
		metric, ok1 := add(p.metric, q.metric)
		cost, ok2 := add(p.cost, q.cost)
		if !ok1 || !ok2 {
			continue
		}
		if best == nil || metric > best.metric || (metric == best.metric && cost < best.cost) {
			best = &plan{metric: metric, cost: cost, units: p.units + q.units, a: p, b: q}
		}
	}
	return best
}
