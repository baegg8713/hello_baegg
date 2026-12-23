package compare

import (
	"errors"
	"math/big"
	"sort"
	"time"
)

// ErrInvalidCondition 은 입력 조건이 범위를 벗어났을 때 반환한다. HTTP 400 으로 매핑한다.
var ErrInvalidCondition = errors.New("조건이 올바르지 않습니다")

// Validate 는 조건의 범위를 검사한다. appliance 이면 용량 조건이 없어야 한다.
func (c Cond) Validate(appliance bool) error {
	if c.BudgetWon != nil && (*c.BudgetWon <= 0 || *c.BudgetWon > MaxBudgetWon) {
		return ErrInvalidCondition
	}
	if appliance {
		if c.MinML != 0 {
			return ErrInvalidCondition
		}
		return nil
	}
	if c.MinML <= 0 || c.MinML > MaxMinML {
		return ErrInvalidCondition
	}
	return nil
}

// --- 안전한 정수 연산 -------------------------------------------------

func mul(a, b int64) (int64, bool) {
	if a == 0 || b == 0 {
		return 0, true
	}
	if a < 0 || b < 0 {
		return 0, false
	}
	if a > (1<<63-1)/b {
		return 0, false
	}
	return a * b, true
}

func add(a, b int64) (int64, bool) {
	if a < 0 || b < 0 || a > (1<<63-1)-b {
		return 0, false
	}
	return a + b, true
}

func ceilDiv(a, b int64) int64 { return (a + b - 1) / b }

func sum(vals ...int64) (int64, bool) {
	var t int64
	for _, v := range vals {
		var ok bool
		if t, ok = add(t, v); !ok {
			return 0, false
		}
	}
	return t, true
}

// --- 적격성 검사 -------------------------------------------------------

// Eligible 은 계산에 넣을 후보와 제외 사유를 나눈다.
// 확인 후 유효 시간이 정확히 지난 시각(now == ExpiresAt)에도 제외한다.
func Eligible(cands []Candidate, cond Cond, appliance bool, now time.Time) ([]Candidate, []Exclusion) {
	var ok []Candidate
	var ex []Exclusion
	for _, c := range cands {
		if r := reason(c, cond, appliance, now); r != "" {
			ex = append(ex, Exclusion{OfferID: c.OfferID, Seller: c.Seller, Name: c.Name, Reason: r})
			continue
		}
		ok = append(ok, c)
	}
	return ok, ex
}

func reason(c Candidate, cond Cond, appliance bool, now time.Time) string {
	switch {
	case !c.Licensed:
		return ReasonRevoked
	case c.Mismatch || c.Appliance != appliance:
		return ReasonMismatch
	case !appliance && (c.BundleML <= 0 || c.Price <= 0):
		return ReasonMismatch
	case c.SoldOut || (c.Stock != nil && *c.Stock <= 0):
		return ReasonSoldOut
	case !now.Before(c.ExpiresAt()):
		return ReasonExpired
	case !c.Shipping.Known:
		return ReasonShippingUnknown
	case c.OptionFee == nil:
		return ReasonOptionUnknown
	case appliance && (cond.Install || cond.Removal) && c.Install == nil:
		return ReasonInstallUnknown
	case appliance && cond.Removal && c.Removal == nil:
		return ReasonRemovalUnknown
	}
	return ""
}

// --- 비용 계산 ---------------------------------------------------------

func (s Shipping) cost(goods, bundles int64) (int64, bool) {
	if s.FreeOver != nil && goods >= *s.FreeOver {
		return 0, true
	}
	perBundle, ok := mul(s.PerBundle, bundles)
	if !ok {
		return 0, false
	}
	var perBox int64
	if s.BundlesPerBox > 0 {
		if perBox, ok = mul(s.PerBox, ceilDiv(bundles, s.BundlesPerBox)); !ok {
			return 0, false
		}
	}
	return sum(s.PerOrder, perBundle, perBox)
}

func lineFor(c Candidate, cond Cond, n int64) (Line, bool) {
	goods, ok := mul(c.Price, n)
	if !ok {
		return Line{}, false
	}
	ship, ok := c.Shipping.cost(goods, n)
	if !ok {
		return Line{}, false
	}
	opt := *c.OptionFee
	if c.OptionPerBundle {
		if opt, ok = mul(opt, n); !ok {
			return Line{}, false
		}
	}
	var install, removal int64
	if c.Appliance {
		if cond.Install || cond.Removal {
			install = *c.Install
		}
		if cond.Removal {
			removal = *c.Removal
		}
	}
	total, ok := sum(goods, ship, opt, install, removal)
	if !ok {
		return Line{}, false
	}
	ml, ok := mul(c.BundleML, n)
	if !ok {
		return Line{}, false
	}
	return Line{
		OfferID: c.OfferID, SellerID: c.SellerID, Seller: c.Seller, Name: c.Name,
		Bundles: n, Goods: goods, Shipping: ship, Option: opt, Install: install, Removal: removal,
		Total: total, ML: ml, VerifiedAt: c.VerifiedAt,
	}, true
}

func bundleCap(c Candidate) int64 {
	cap := int64(MaxBundlesPerSeller)
	if c.Stock != nil && *c.Stock < cap {
		cap = *c.Stock
	}
	return cap
}

// bestLine 은 한 판매처에서 need mL 이상을 사는 가장 싼 구매 수량을 찾는다.
// 무료배송 기준 때문에 더 많이 사는 편이 쌀 수 있어 기준 도달 수량도 후보에 넣는다.
func bestLine(c Candidate, cond Cond, needML int64) (Line, bool) {
	nmin := ceilDiv(needML, c.BundleML)
	cands := []int64{nmin}
	if c.Shipping.FreeOver != nil && *c.Shipping.FreeOver > 0 {
		if t := ceilDiv(*c.Shipping.FreeOver, c.Price); t > nmin {
			cands = append(cands, t)
		}
	}
	var best Line
	found := false
	for _, n := range cands {
		if n > bundleCap(c) {
			continue
		}
		l, ok := lineFor(c, cond, n)
		if !ok {
			continue
		}
		if !found || l.Total < best.Total || (l.Total == best.Total && l.Bundles < best.Bundles) {
			best, found = l, true
		}
	}
	return best, found
}

func newCombo(lines ...Line) Combo {
	cb := Combo{Lines: lines}
	for i, l := range lines {
		cb.Total += l.Total
		cb.TotalML += l.ML
		if i == 0 || l.VerifiedAt.Before(cb.OldestVerified) {
			cb.OldestVerified = l.VerifiedAt
		}
	}
	if cb.TotalML > 0 {
		cb.UnitPerL = roundUnit(cb.Total, cb.TotalML)
	}
	sort.Slice(cb.Lines, func(i, j int) bool { return cb.Lines[i].OfferID < cb.Lines[j].OfferID })
	return cb
}

// roundUnit 은 total*1000/ml 을 반올림한다(원/L). 순위 계산 이후 표시용으로만 쓴다.
func roundUnit(total, ml int64) int64 {
	n := new(big.Int).Mul(big.NewInt(total), big.NewInt(2000))
	n.Add(n, big.NewInt(ml))
	n.Div(n, big.NewInt(2*ml))
	return n.Int64()
}

// --- 계산 진입점 ---------------------------------------------------------

// Calculate 는 후보를 검사하고 결제 총액 기준 순위를 만든다.
// 생수 등 용량 비교는 최대 두 판매처까지 조합한다. 가전은 한 판매처에서 한 대만 계산한다.
func Calculate(cands []Candidate, cond Cond, appliance bool, now time.Time) (Result, error) {
	if err := cond.Validate(appliance); err != nil {
		return Result{}, err
	}
	ok, ex := Eligible(cands, cond, appliance, now)
	res := Result{Eligible: len(ok), Excluded: ex}
	if len(ok) > 0 {
		res.AdsAllowed = true
		for _, c := range ok {
			if !c.AdsAllowed {
				res.AdsAllowed = false
			}
		}
	}

	var combos []Combo
	over := map[int64]bool{}
	if appliance {
		for _, c := range ok {
			l, good := lineFor(c, cond, 1)
			if !good {
				continue
			}
			if cond.BudgetWon != nil && l.Total > *cond.BudgetWon {
				over[c.OfferID] = true
				continue
			}
			combos = append(combos, newCombo(l))
		}
	} else {
		combos = volumeCombos(ok, cond, over)
	}

	sortCombos(combos)
	used := map[int64]bool{}
	for i := range combos {
		combos[i].Rank = i + 1
		for _, l := range combos[i].Lines {
			used[l.OfferID] = true
		}
	}
	for _, c := range ok {
		if used[c.OfferID] {
			continue
		}
		r := ReasonStock
		if over[c.OfferID] {
			r = ReasonOverBudget
		}
		res.Excluded = append(res.Excluded, Exclusion{OfferID: c.OfferID, Seller: c.Seller, Name: c.Name, Reason: r})
	}
	res.Ranked = combos
	return res, nil
}

func volumeCombos(ok []Candidate, cond Cond, over map[int64]bool) []Combo {
	within := func(total int64) bool { return cond.BudgetWon == nil || total <= *cond.BudgetWon }
	var combos []Combo
	singles := make([]*Line, len(ok))
	for i, c := range ok {
		l, good := bestLine(c, cond, cond.MinML)
		if !good {
			continue
		}
		singles[i] = &l
		if !within(l.Total) {
			over[c.OfferID] = true
			continue
		}
		combos = append(combos, newCombo(l))
	}
	for i := 0; i < len(ok); i++ {
		for j := i + 1; j < len(ok); j++ {
			if ok[i].SellerID == ok[j].SellerID {
				continue
			}
			p, good := bestPair(ok[i], ok[j], cond)
			if !good || !within(p.Total) {
				continue
			}
			// 단독 구매보다 싸지 않은 조합은 순위표에 넣지 않는다.
			if (singles[i] != nil && p.Total >= singles[i].Total) || (singles[j] != nil && p.Total >= singles[j].Total) {
				continue
			}
			combos = append(combos, p)
		}
	}
	return combos
}

// bestPair 는 두 판매처가 각각 한 묶음 이상을 사는 가장 싼 조합을 완전 탐색한다.
// 한쪽이 혼자 충족할 수 있는 수량 이상이면 단독 구매가 항상 더 싸므로 그 미만만 본다.
func bestPair(a, b Candidate, cond Cond) (Combo, bool) {
	amax := ceilDiv(cond.MinML, a.BundleML) - 1
	if amax > bundleCap(a) {
		amax = bundleCap(a)
	}
	var best Combo
	found := false
	for n := int64(1); n <= amax; n++ {
		la, good := lineFor(a, cond, n)
		if !good {
			continue
		}
		need := cond.MinML - la.ML
		if need <= 0 {
			continue
		}
		lb, good := bestLine(b, cond, need)
		if !good {
			continue
		}
		cb := newCombo(la, lb)
		if !found || cb.Total < best.Total || (cb.Total == best.Total && bundleCount(cb) < bundleCount(best)) {
			best, found = cb, true
		}
	}
	return best, found
}

func bundleCount(c Combo) int64 {
	var n int64
	for _, l := range c.Lines {
		n += l.Bundles
	}
	return n
}

// sortCombos 는 총액 → 판매처 수 → 가장 오래된 확인 시각이 최근인 순 → 판매 조건 ID 로 정렬한다.
func sortCombos(c []Combo) {
	sort.SliceStable(c, func(i, j int) bool {
		a, b := c[i], c[j]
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
}
