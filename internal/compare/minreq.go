package compare

import (
	"context"
	"sort"
)

// minRequirement 는 "최소 요구량(지표량)을 채우는 최저 결제 금액" 계산기다.
// 생수 용량, 휴지 총길이, SSD 총 저장 용량처럼 합산할 수 있는 지표에 쓴다.
type minRequirement struct{}

func (minRequirement) Name() string { return "min_requirement" }

func (minRequirement) Validate(c Cond) error {
	if c.Target <= 0 || c.Target > MaxTarget {
		return ErrInvalidCondition
	}
	return validateCommon(c)
}

func validateCommon(c Cond) error {
	if c.Budget != nil && (*c.Budget <= 0 || *c.Budget > MaxBudgetWon) {
		return ErrInvalidCondition
	}
	if c.MaxSellers < 0 || c.MaxSellers > 2 {
		return ErrInvalidCondition
	}
	if c.Quantity < 0 || c.Quantity > MaxQuantity {
		return ErrInvalidCondition
	}
	return nil
}

func maxSellers(c Cond) int {
	if c.MaxSellers <= 0 {
		return DefaultMaxSellers
	}
	return c.MaxSellers
}

// sellerPlan 은 한 판매처의 프런티어다.
type sellerPlan struct {
	id     int64
	items  []*Item
	front  []*plan
	single *plan // 목표를 채우는 가장 싼 계획(없으면 nil)
}

func bySeller(groups []*group) (ids []int64, m map[int64][]*group) {
	m = map[int64][]*group{}
	for _, g := range groups {
		if _, ok := m[g.sellerID]; !ok {
			ids = append(ids, g.sellerID)
		}
		m[g.sellerID] = append(m[g.sellerID], g)
	}
	return
}

func sellerFrontier(gs []*group, p enumParams, lim Limits, m *meter) (front []*plan, truncated bool, err error) {
	front = []*plan{{}} // 아무것도 사지 않는 계획
	for _, g := range gs {
		gf, tr, err := enumGroup(g, p, m)
		if err != nil {
			return nil, false, err
		}
		truncated = truncated || tr
		if len(gf) == 0 {
			continue
		}
		if front, err = combine(front, gf, p.mode, p.target, p.budget, lim, m); err != nil {
			return nil, false, err
		}
	}
	return front, truncated, nil
}

func (minRequirement) Calculate(ctx context.Context, in Input) (Result, error) {
	cond := in.Cond
	lim := cond.Limits.withDefaults()
	res := Result{Calculator: "min_requirement"}
	ok, ex := Eligible(in.Items, cond, true, in.Now)
	res.Excluded = ex
	summarize(ok, in.Now, &res)

	kinds := costKindSet(cond.CostKinds)
	ids, groupsBy := bySeller(groupsOf(ok, kinds))
	m := &meter{ctx: ctx, left: lim.MaxWork}
	p := enumParams{mode: modeMin, target: cond.Target, maxVectors: lim.MaxVectors}

	sps := make([]*sellerPlan, 0, len(ids))
	for _, id := range ids {
		front, tr, err := sellerFrontier(groupsBy[id], p, lim, m)
		if err != nil {
			return Result{}, err
		}
		res.Truncated = res.Truncated || tr
		sp := &sellerPlan{id: id, front: front}
		if last := front[len(front)-1]; last.metric >= cond.Target {
			sp.single = last
		}
		sps = append(sps, sp)
	}

	within := func(total int64) bool { return cond.Budget == nil || total <= *cond.Budget }
	used, over := map[int64]bool{}, map[int64]bool{}
	var combos []Combo
	add1 := func(pl *plan) error {
		cb, good := buildCombo(pl, cond.DisplayDiv)
		if good {
			combos = append(combos, cb)
		}
		return nil
	}
	for _, sp := range sps {
		if sp.single == nil {
			continue
		}
		if !within(sp.single.cost) {
			for _, g := range groupsBy[sp.id] {
				for _, it := range g.items {
					over[it.OfferID] = true
				}
			}
			continue
		}
		add1(sp.single)
	}

	if maxSellers(cond) >= 2 {
		for i := 0; i < len(sps); i++ {
			for j := i + 1; j < len(sps); j++ {
				if err := m.spend(int64(len(sps[i].front)) + 1); err != nil {
					return Result{}, err
				}
				best := bestPair(sps[i], sps[j], cond.Target)
				if best == nil || !within(best.cost) {
					continue
				}
				if (sps[i].single != nil && best.cost >= sps[i].single.cost) || (sps[j].single != nil && best.cost >= sps[j].single.cost) {
					continue // 단독 구매보다 싸지 않은 조합은 넣지 않는다
				}
				add1(best)
			}
		}
	}
	res.Work = lim.MaxWork - m.left
	finalize(&res, ok, combos, lessByTotal, used, over, lim)
	return res, nil
}

// bestPair 는 두 판매처가 각각 지표량 1 이상을 사서 목표를 채우는 가장 싼 조합이다.
// 프런티어가 지표량·비용 오름차순이므로 필요한 지표량 이상 중 첫 계획이 가장 싸다.
func bestPair(a, b *sellerPlan, target int64) *plan {
	var best *plan
	for _, p := range a.front {
		if p.metric <= 0 || p.metric >= target {
			continue
		}
		need := target - p.metric
		k := sort.Search(len(b.front), func(i int) bool { return b.front[i].metric >= need })
		if k == len(b.front) || b.front[k].metric <= 0 {
			continue
		}
		q := b.front[k]
		cost, ok := add(p.cost, q.cost)
		if !ok {
			continue
		}
		if best == nil || cost < best.cost || (cost == best.cost && p.units+q.units < best.units) {
			best = &plan{metric: target, cost: cost, units: p.units + q.units, a: p, b: q}
		}
	}
	return best
}
