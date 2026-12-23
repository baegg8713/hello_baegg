package compare

import (
	"sort"
	"time"
)

// CalculateBudget 는 예산 안에서 총 용량이 가장 큰 구성을 찾는다. 동률이면 총액이 낮은 쪽이 앞선다.
// 최대 두 판매처까지 조합하며, 무료배송 기준 때문에 총액이 수량에 대해 단조롭지 않아 모든 수량을 탐색한다.
func CalculateBudget(cands []Candidate, budget int64, now time.Time) (Result, error) {
	cond := Cond{BudgetWon: &budget}
	if budget <= 0 || budget > MaxBudgetWon {
		return Result{}, ErrInvalidCondition
	}
	ok, ex := Eligible(cands, cond, false, now)
	res := Result{Eligible: len(ok), Excluded: ex}
	if len(ok) > 0 {
		res.AdsAllowed = true
		for _, c := range ok {
			res.AdsAllowed = res.AdsAllowed && c.AdsAllowed
		}
	}

	// lines[i][n] 은 i 번째 후보를 n 묶음 사 예산 안에 드는 구매 내역이다(없으면 nil).
	lines := make([][]*Line, len(ok))
	for i, c := range ok {
		maxN := bundleCap(c)
		if q := budget / c.Price; q < maxN {
			maxN = q
		}
		lines[i] = make([]*Line, maxN+1)
		for n := int64(1); n <= maxN; n++ {
			if l, good := lineFor(c, cond, n); good && l.Total <= budget {
				l := l
				lines[i][n] = &l
			}
		}
	}

	better := func(a, b Combo) bool { // a 가 b 보다 나은가
		if a.TotalML != b.TotalML {
			return a.TotalML > b.TotalML
		}
		return a.Total < b.Total
	}
	best := make([]*Combo, len(ok))
	for i := range ok {
		for _, l := range lines[i] {
			if l == nil {
				continue
			}
			cb := newCombo(*l)
			if best[i] == nil || better(cb, *best[i]) {
				cb := cb
				best[i] = &cb
			}
		}
	}
	var combos []Combo
	for i := range ok {
		if best[i] != nil {
			combos = append(combos, *best[i])
		}
	}
	for i := 0; i < len(ok); i++ {
		for j := i + 1; j < len(ok); j++ {
			if ok[i].SellerID == ok[j].SellerID {
				continue
			}
			var pb *Combo
			for _, la := range lines[i] {
				if la == nil {
					continue
				}
				for _, lb := range lines[j] {
					if lb == nil || la.Total+lb.Total > budget {
						continue
					}
					cb := newCombo(*la, *lb)
					if pb == nil || better(cb, *pb) {
						cb := cb
						pb = &cb
					}
				}
			}
			if pb == nil {
				continue
			}
			if (best[i] != nil && !better(*pb, *best[i])) || (best[j] != nil && !better(*pb, *best[j])) {
				continue
			}
			combos = append(combos, *pb)
		}
	}

	sort.SliceStable(combos, func(i, j int) bool {
		a, b := combos[i], combos[j]
		if a.TotalML != b.TotalML {
			return a.TotalML > b.TotalML
		}
		if a.Total != b.Total {
			return a.Total < b.Total
		}
		if len(a.Lines) != len(b.Lines) {
			return len(a.Lines) < len(b.Lines)
		}
		if !a.OldestVerified.Equal(b.OldestVerified) {
			return a.OldestVerified.After(b.OldestVerified)
		}
		for k := range a.Lines {
			if a.Lines[k].OfferID != b.Lines[k].OfferID {
				return a.Lines[k].OfferID < b.Lines[k].OfferID
			}
		}
		return false
	})
	used := map[int64]bool{}
	for i := range combos {
		combos[i].Rank = i + 1
		for _, l := range combos[i].Lines {
			used[l.OfferID] = true
		}
	}
	for _, c := range ok {
		if !used[c.OfferID] {
			res.Excluded = append(res.Excluded, Exclusion{OfferID: c.OfferID, Seller: c.Seller, Name: c.Name, Reason: ReasonOverBudget})
		}
	}
	res.Ranked = combos
	return res, nil
}
