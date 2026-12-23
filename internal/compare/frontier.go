package compare

import (
	"context"
	"sort"
)

// plan 은 한 판매처(또는 주문 그룹)에서 (지표량, 비용) 쌍을 만드는 구매 계획이다.
// 병합된 계획은 자식 두 개를, 단일 주문 계획은 leaf 를 가진다.
type plan struct {
	metric, cost, units int64
	a, b                *plan
	leaf                *leaf
}

type leaf struct {
	g *group
	q []int64
}

func (p *plan) leaves(out []*leaf) []*leaf {
	if p == nil {
		return out
	}
	if p.leaf != nil {
		return append(out, p.leaf)
	}
	out = p.a.leaves(out)
	return p.b.leaves(out)
}

// meter 는 요청당 계산량 상한과 취소를 관리한다.
type meter struct {
	ctx  context.Context
	left int64
	tick int64
}

func (m *meter) spend(n int64) error {
	m.left -= n
	if m.left < 0 {
		return ErrTooComplex
	}
	m.tick += n
	if m.tick >= 1024 {
		m.tick = 0
		if err := m.ctx.Err(); err != nil {
			return err
		}
	}
	return nil
}

type mode int

const (
	modeMin    mode = iota // 최소 지표량을 채우는 최저 비용
	modeBudget             // 예산 안에서 최대 지표량
)

type enumParams struct {
	mode       mode
	target     int64 // modeMin: 지표량 상한(이 이상은 같은 것으로 본다)
	budget     int64 // 0 이면 없음. modeBudget 에서는 필수
	maxVectors int
}

// itemMax 는 한 판매 조건에서 열거할 최대 구매 수량이다.
// 무료배송·비용 면제 기준 때문에 필요량보다 더 사는 편이 쌀 수 있어 그 기준 수량까지 포함한다.
func itemMax(it *Item, costs []Cost, p enumParams) int64 {
	cap := MaxUnitsPerGroup
	if it.Stock != nil && *it.Stock < cap {
		cap = *it.Stock
	}
	var q int64
	if p.mode == modeMin {
		q = ceilDiv(p.target, it.Metric)
		if it.Shipping.FreeOver != nil && *it.Shipping.FreeOver > 0 {
			if t := ceilDiv(*it.Shipping.FreeOver, it.Price); t > q {
				q = t
			}
		}
		for _, c := range costs {
			if c.WaiveOver != nil {
				if t := ceilDiv(*c.WaiveOver, it.Price); t > q {
					q = t
				}
			}
		}
		if p.budget > 0 {
			if b := p.budget / it.Price; b < q {
				q = b
			}
		}
	} else {
		q = p.budget / it.Price
	}
	if q > cap {
		q = cap
	}
	return q
}

// enumGroup 은 한 주문 그룹의 모든 수량 조합(영 벡터 제외)을 열거해 파레토 프런티어로 줄인다.
// 조합 수가 상한을 넘으면 단가가 좋은 판매 조건만 남기고 truncated 를 알린다.
func enumGroup(g *group, p enumParams, m *meter) (front []*plan, truncated bool, err error) {
	// 상한 계산
	maxes := make([]int64, len(g.items))
	for i, it := range g.items {
		maxes[i] = itemMax(it, g.costs[i], p)
	}
	idx := make([]int, 0, len(g.items))
	for i, q := range maxes {
		if q > 0 {
			idx = append(idx, i)
		}
	}
	if len(idx) == 0 {
		return nil, false, nil
	}
	product := func(ix []int) float64 {
		v := 1.0
		for _, i := range ix {
			v *= float64(maxes[i] + 1)
		}
		return v
	}
	if product(idx) > float64(p.maxVectors) {
		// 단위 지표당 가격이 낮은 순으로 남긴다.
		sort.SliceStable(idx, func(a, b int) bool {
			ia, ib := g.items[idx[a]], g.items[idx[b]]
			return cmpFrac(ia.Price, ia.Metric, ib.Price, ib.Metric) < 0
		})
		for len(idx) > 1 && product(idx) > float64(p.maxVectors) {
			idx = idx[:len(idx)-1]
			truncated = true
		}
		if product(idx) > float64(p.maxVectors) {
			maxes[idx[0]] = int64(p.maxVectors) - 1
			truncated = true
		}
		sort.Ints(idx)
	}
	sub := &group{sellerID: g.sellerID, key: g.key}
	for _, i := range idx {
		sub.items = append(sub.items, g.items[i])
		sub.costs = append(sub.costs, g.costs[i])
	}
	k := len(idx)
	lim := make([]int64, k)
	for j, i := range idx {
		lim[j] = maxes[i]
	}

	type cand struct {
		metric, cost, units int64
		off                 int
	}
	var cands []cand
	var arena []int64
	q := make([]int64, k)
	var rec func(pos int, metric, units int64) error
	rec = func(pos int, metric, units int64) error {
		if pos == k {
			if units == 0 {
				return nil
			}
			if err := m.spend(1); err != nil {
				return err
			}
			cost, ok := evalGroup(sub, q, nil)
			if !ok {
				return nil
			}
			mt := metric
			if p.mode == modeMin && mt > p.target {
				mt = p.target
			}
			if p.budget > 0 && cost > p.budget {
				return nil
			}
			cands = append(cands, cand{mt, cost, units, len(arena)})
			arena = append(arena, q...)
			return nil
		}
		for n := int64(0); n <= lim[pos]; n++ {
			q[pos] = n
			mt, ok := mul(sub.items[pos].Metric, n)
			if !ok {
				break
			}
			tot, ok := add(metric, mt)
			if !ok {
				break
			}
			if p.mode == modeMin && tot > p.target {
				tot = p.target + 1 // 상한 초과 표시(정확한 값은 필요 없다)
			}
			if err := rec(pos+1, tot, units+n); err != nil {
				return err
			}
		}
		q[pos] = 0
		return nil
	}
	if err := rec(0, 0, 0); err != nil {
		return nil, truncated, err
	}
	// 파레토 프런티어
	order := make([]int, len(cands))
	for i := range order {
		order[i] = i
	}
	if p.mode == modeMin {
		sort.SliceStable(order, func(a, b int) bool {
			x, y := cands[order[a]], cands[order[b]]
			if x.metric != y.metric {
				return x.metric > y.metric
			}
			if x.cost != y.cost {
				return x.cost < y.cost
			}
			return x.units < y.units
		})
		minCost := int64(1<<63 - 1)
		for _, i := range order {
			c := cands[i]
			if c.cost < minCost {
				minCost = c.cost
				front = append(front, newLeafPlan(sub, c.metric, c.cost, c.units, arena[c.off:c.off+k]))
			}
		}
		reverse(front)
	} else {
		sort.SliceStable(order, func(a, b int) bool {
			x, y := cands[order[a]], cands[order[b]]
			if x.cost != y.cost {
				return x.cost < y.cost
			}
			if x.metric != y.metric {
				return x.metric > y.metric
			}
			return x.units < y.units
		})
		maxMetric := int64(-1)
		for _, i := range order {
			c := cands[i]
			if c.metric > maxMetric {
				maxMetric = c.metric
				front = append(front, newLeafPlan(sub, c.metric, c.cost, c.units, arena[c.off:c.off+k]))
			}
		}
	}
	return front, truncated, nil
}

func newLeafPlan(g *group, metric, cost, units int64, q []int64) *plan {
	qq := make([]int64, len(q))
	copy(qq, q)
	return &plan{metric: metric, cost: cost, units: units, leaf: &leaf{g: g, q: qq}}
}

func reverse(p []*plan) {
	for i, j := 0, len(p)-1; i < j; i, j = i+1, j-1 {
		p[i], p[j] = p[j], p[i]
	}
}

// prune 은 지배되는 계획을 제거한다. modeMin 은 지표량 오름차순·비용 오름차순,
// modeBudget 은 비용 오름차순·지표량 오름차순의 엄격한 프런티어를 반환한다.
func prune(plans []*plan, md mode, target, budget int64) []*plan {
	out := make([]*plan, 0, len(plans))
	if md == modeMin {
		sort.SliceStable(plans, func(a, b int) bool {
			x, y := plans[a], plans[b]
			if x.metric != y.metric {
				return x.metric > y.metric
			}
			if x.cost != y.cost {
				return x.cost < y.cost
			}
			return x.units < y.units
		})
		minCost := int64(1<<63 - 1)
		for _, p := range plans {
			if p.cost < minCost {
				minCost = p.cost
				out = append(out, p)
			}
		}
		reverse(out)
		return out
	}
	sort.SliceStable(plans, func(a, b int) bool {
		x, y := plans[a], plans[b]
		if x.cost != y.cost {
			return x.cost < y.cost
		}
		if x.metric != y.metric {
			return x.metric > y.metric
		}
		return x.units < y.units
	})
	maxMetric := int64(-1)
	for _, p := range plans {
		if budget > 0 && p.cost > budget {
			continue
		}
		if p.metric > maxMetric {
			maxMetric = p.metric
			out = append(out, p)
		}
	}
	return out
}

// combine 은 두 프런티어의 모든 쌍을 합치고(어느 한쪽만 쓰는 경우 포함) 다시 프런티어로 줄인다.
func combine(a, b []*plan, md mode, target, budget int64, lim Limits, m *meter) ([]*plan, error) {
	if len(a)*len(b) > 4_000_000 {
		return nil, ErrTooComplex
	}
	res := make([]*plan, 0, len(a)+len(b)+len(a)*len(b))
	res = append(res, a...)
	res = append(res, b...)
	for _, x := range a {
		if err := m.spend(int64(len(b)) + 1); err != nil {
			return nil, err
		}
		for _, y := range b {
			cost, ok := add(x.cost, y.cost)
			if !ok || (budget > 0 && cost > budget) {
				continue
			}
			metric, ok := add(x.metric, y.metric)
			if !ok {
				continue
			}
			if md == modeMin && metric > target {
				metric = target
			}
			res = append(res, &plan{metric: metric, cost: cost, units: x.units + y.units, a: x, b: y})
		}
	}
	out := prune(res, md, target, budget)
	if len(out) > lim.MaxFrontier {
		return nil, ErrTooComplex
	}
	return out, nil
}
