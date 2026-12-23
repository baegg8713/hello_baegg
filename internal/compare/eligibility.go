package compare

import (
	"sort"
	"time"
)

const ReasonWeightUnknown = "무게 미확인"

// costKindSet 은 질문이 선택한 비용 종류 집합이다.
func costKindSet(kinds []string) map[string]bool {
	m := make(map[string]bool, len(kinds))
	for _, k := range kinds {
		m[k] = true
	}
	return m
}

// includedCosts 는 이 판매 조건에 실제로 적용할 비용 목록이다(필수 비용 + 질문이 고른 종류).
func includedCosts(it *Item, kinds map[string]bool) []Cost {
	var out []Cost
	for _, c := range it.Costs {
		if c.Required || kinds[c.Kind] {
			out = append(out, c)
		}
	}
	return out
}

// ineligible 은 제외 사유를 반환한다. 빈 문자열이면 계산 대상이다.
// needMetric 은 지표량(Metric)이 필요한 계산 방식인지 나타낸다.
func ineligible(it *Item, kinds map[string]bool, needMetric bool, now time.Time) string {
	switch {
	case !it.Licensed:
		return ReasonRevoked
	case it.Mismatch != "":
		return it.Mismatch
	case it.Price <= 0 || (needMetric && it.Metric <= 0):
		return ReasonNoMetric
	case it.SoldOut || (it.Stock != nil && *it.Stock <= 0):
		return ReasonSoldOut
	case !now.Before(it.ExpiresAt()):
		return ReasonExpired
	case !it.Shipping.Known:
		return ReasonShippingUnknown
	case it.Shipping.WeightStepG > 0 && it.Shipping.PerWeight > 0 && it.WeightG <= 0:
		return ReasonWeightUnknown
	}
	have := map[string]bool{}
	for _, c := range it.Costs {
		have[c.Kind] = true
		if (c.Required || kinds[c.Kind]) && c.Amount == nil {
			return ReasonCostUnknown(c.Kind)
		}
	}
	// 질문이 요구한 비용 종류가 판매 조건에 없으면 확인하지 못한 것이다(무료로 처리하지 않는다).
	var missing []string
	for k := range kinds {
		if !have[k] {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return ReasonCostUnknown(missing[0])
	}
	return ""
}

// Eligible 은 계산에 넣을 후보와 제외 사유를 나눈다. 확인 유효 시간이 정확히 지난 시각에도 제외한다.
func Eligible(items []Item, cond Cond, needMetric bool, now time.Time) ([]Item, []Exclusion) {
	kinds := costKindSet(cond.CostKinds)
	var ok []Item
	var ex []Exclusion
	for i := range items {
		it := &items[i]
		if r := ineligible(it, kinds, needMetric, now); r != "" {
			ex = append(ex, Exclusion{OfferID: it.OfferID, Seller: it.Seller, Name: it.Name, Reason: r})
			continue
		}
		ok = append(ok, *it)
	}
	return ok, ex
}

// summarize 는 검사를 통과한 후보에서 광고 허용 여부와 다음 만료 시각을 계산한다.
func summarize(ok []Item, now time.Time, res *Result) {
	res.Eligible = len(ok)
	if len(ok) == 0 {
		return
	}
	res.AdsAllowed = true
	for i := range ok {
		if !ok[i].AdsAllowed {
			res.AdsAllowed = false
		}
		if e := ok[i].ExpiresAt(); e.After(now) && (res.NextExpiry.IsZero() || e.Before(res.NextExpiry)) {
			res.NextExpiry = e
		}
	}
}
