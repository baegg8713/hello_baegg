package compare

import (
	"sort"
)

// buildCombo 는 계획 트리의 잎(주문 그룹별 수량)으로 순위표 행을 만든다.
func buildCombo(p *plan, divisor int64) (Combo, bool) {
	var cb Combo
	for _, lf := range p.leaves(nil) {
		var o Order
		if _, ok := evalGroup(lf.g, lf.q, &o); !ok {
			return Combo{}, false
		}
		cb.Orders = append(cb.Orders, o)
	}
	return finishCombo(cb, divisor), true
}

func comboFromOrders(orders []Order, divisor int64) Combo {
	return finishCombo(Combo{Orders: orders}, divisor)
}

func finishCombo(cb Combo, divisor int64) Combo {
	sort.SliceStable(cb.Orders, func(i, j int) bool {
		a, b := cb.Orders[i], cb.Orders[j]
		if a.SellerID != b.SellerID {
			return a.SellerID < b.SellerID
		}
		if a.GroupKey != b.GroupKey {
			return a.GroupKey < b.GroupKey
		}
		return a.Lines[0].OfferID < b.Lines[0].OfferID
	})
	for _, o := range cb.Orders {
		cb.Total += o.Total
		cb.Goods += o.Goods
		cb.Shipping += o.Shipping
		cb.CostTotal += o.CostTotal
		for _, l := range o.Lines {
			cb.TotalMetric += l.Metric
			if cb.OldestVerified.IsZero() || l.VerifiedAt.Before(cb.OldestVerified) {
				cb.OldestVerified = l.VerifiedAt
			}
		}
	}
	if cb.TotalMetric > 0 {
		if divisor <= 0 {
			divisor = 1
		}
		cb.UnitPrice = roundDiv(cb.Total, divisor, cb.TotalMetric)
	}
	return cb
}

func firstOfferIDs(c Combo) []int64 {
	var ids []int64
	for _, l := range c.Lines() {
		ids = append(ids, l.OfferID)
	}
	return ids
}

// tieBreak 은 총액·판매처 수 비교 뒤의 공통 동률 규칙이다: 가장 오래된 확인 시각이 최근인 순 → 판매 조건 ID.
func tieBreak(a, b Combo) bool {
	if !a.OldestVerified.Equal(b.OldestVerified) {
		return a.OldestVerified.After(b.OldestVerified)
	}
	x, y := firstOfferIDs(a), firstOfferIDs(b)
	for k := 0; k < len(x) && k < len(y); k++ {
		if x[k] != y[k] {
			return x[k] < y[k]
		}
	}
	return len(x) < len(y)
}

// lessByTotal 은 총액이 낮은 순, 판매처가 적은 순, 확인 시각이 최근인 순, ID 순이다.
func lessByTotal(a, b Combo) bool {
	if a.Total != b.Total {
		return a.Total < b.Total
	}
	if a.Sellers() != b.Sellers() {
		return a.Sellers() < b.Sellers()
	}
	return tieBreak(a, b)
}

// lessByMetric 은 지표량이 큰 순, 총액이 낮은 순, 판매처가 적은 순이다.
func lessByMetric(a, b Combo) bool {
	if a.TotalMetric != b.TotalMetric {
		return a.TotalMetric > b.TotalMetric
	}
	return lessByTotal(a, b)
}

// finalize 는 정렬, 순위 부여, 결과 수 제한, 제외 사유 보정을 한다.
// used 는 어떤 구성에든 쓰일 수 있었던 판매 조건이고, over 는 예산을 넘긴 판매 조건이다.
func finalize(res *Result, ok []Item, combos []Combo, less func(a, b Combo) bool, used, over map[int64]bool, lim Limits) {
	sort.SliceStable(combos, func(i, j int) bool { return less(combos[i], combos[j]) })
	for _, cb := range combos {
		for _, l := range cb.Lines() {
			used[l.OfferID] = true
		}
	}
	for _, it := range ok {
		if used[it.OfferID] {
			continue
		}
		r := ReasonStock
		if over[it.OfferID] {
			r = ReasonOverBudget
		}
		res.Excluded = append(res.Excluded, Exclusion{OfferID: it.OfferID, Seller: it.Seller, Name: it.Name, Reason: r})
	}
	if len(combos) > lim.MaxResults {
		combos = combos[:lim.MaxResults]
	}
	kinds := map[string]bool{}
	for i := range combos {
		combos[i].Rank = i + 1
		for _, l := range combos[i].Lines() {
			for _, c := range l.Costs {
				kinds[c.Kind] = true
			}
		}
	}
	for k := range kinds {
		res.CostKinds = append(res.CostKinds, k)
	}
	sort.Slice(res.CostKinds, func(i, j int) bool { return kindRank(res.CostKinds[i]) < kindRank(res.CostKinds[j]) })
	res.Ranked = combos
}
