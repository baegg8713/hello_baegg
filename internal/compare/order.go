package compare

import "sort"

// kindRank 는 비용 표시 순서다: 옵션 → 설치 → 수거 → 나머지(코드순).
func kindRank(k string) string {
	switch k {
	case "option":
		return "0"
	case "install":
		return "1"
	case "removal":
		return "2"
	}
	return "9" + k
}

// group 은 같은 판매처 안에서 배송비를 공유하는 판매 조건 묶음이다(주문 한 건).
type group struct {
	sellerID int64
	key      string
	items    []*Item
	costs    [][]Cost // items 와 같은 순서, 적용 대상 비용만
}

// evalGroup 은 group 의 수량 벡터 q(items 와 같은 순서)에 대한 주문 금액을 계산한다.
// out 이 nil 이 아니면 상세 내역을 채운다. 오버플로면 ok=false.
func evalGroup(g *group, q []int64, out *Order) (total int64, ok bool) {
	var goods, units, weight int64
	for i, it := range g.items {
		if q[i] == 0 {
			continue
		}
		v, o := mul(it.Price, q[i])
		if !o {
			return 0, false
		}
		if goods, o = add(goods, v); !o {
			return 0, false
		}
		units += q[i]
		w, o := mul(it.WeightG, q[i])
		if !o {
			return 0, false
		}
		if weight, o = add(weight, w); !o {
			return 0, false
		}
	}
	if units == 0 {
		return 0, true
	}
	sp := g.items[0].Shipping
	var ship int64
	if sp.FreeOver == nil || goods < *sp.FreeOver {
		ship = sp.PerOrder
		v, o := mul(sp.PerUnit, units)
		if !o {
			return 0, false
		}
		if ship, o = add(ship, v); !o {
			return 0, false
		}
		if sp.BundlesPerBox > 0 && sp.PerBox > 0 {
			if v, o = mul(sp.PerBox, ceilDiv(units, sp.BundlesPerBox)); !o {
				return 0, false
			}
			if ship, o = add(ship, v); !o {
				return 0, false
			}
		}
		if sp.WeightStepG > 0 && sp.PerWeight > 0 {
			if v, o = mul(sp.PerWeight, ceilDiv(weight, sp.WeightStepG)); !o {
				return 0, false
			}
			if ship, o = add(ship, v); !o {
				return 0, false
			}
		}
	}
	ship, o := add(ship, sp.Surcharge)
	if !o {
		return 0, false
	}

	// 부가 비용
	var costTotal int64
	// per_order: 같은 종류는 주문당 가장 큰 금액 1회
	type ordCost struct {
		kind string
		max  int64
		at   int
	}
	var ordBuf [4]ordCost
	ords := ordBuf[:0]
	for i, it := range g.items {
		if q[i] == 0 {
			continue
		}
		lineGoods, _ := mul(it.Price, q[i])
		var line *Line
		if out != nil {
			out.Lines = append(out.Lines, Line{OfferID: it.OfferID, Name: it.Name, Units: q[i], Goods: lineGoods,
				Metric: it.Metric * q[i], VerifiedAt: it.VerifiedAt})
			line = &out.Lines[len(out.Lines)-1]
		}
		for _, c := range g.costs[i] {
			amt := *c.Amount
			if c.WaiveOver != nil && lineGoods >= *c.WaiveOver {
				amt = 0
			}
			switch c.Basis {
			case BasisPerOrder:
				found := false
				for k := range ords {
					if ords[k].kind == c.Kind {
						found = true
						if amt > ords[k].max {
							ords[k].max, ords[k].at = amt, i
						}
					}
				}
				if !found {
					ords = append(ords, ordCost{c.Kind, amt, i})
				}
				continue
			case BasisPerUnit:
				if amt, o = mul(amt, q[i]); !o {
					return 0, false
				}
			}
			if costTotal, o = add(costTotal, amt); !o {
				return 0, false
			}
			if line != nil {
				line.Costs = append(line.Costs, CostLine{Kind: c.Kind, Basis: c.Basis, Amount: amt})
				line.CostTotal += amt
			}
		}
	}
	for _, oc := range ords {
		if costTotal, o = add(costTotal, oc.max); !o {
			return 0, false
		}
		if out != nil {
			// 가장 큰 금액을 낸 판매 조건의 줄에 표시한다.
			idx := 0
			for i := 0; i < oc.at; i++ {
				if q[i] > 0 {
					idx++
				}
			}
			l := &out.Lines[idx]
			l.Costs = append(l.Costs, CostLine{Kind: oc.kind, Basis: BasisPerOrder, Amount: oc.max})
			l.CostTotal += oc.max
		}
	}
	total, o = sum3(goods, ship, costTotal)
	if !o {
		return 0, false
	}
	if out != nil {
		out.SellerID = g.sellerID
		out.Seller = g.items[0].Seller
		out.GroupKey = g.key
		out.Goods, out.Shipping, out.Surcharge, out.CostTotal, out.Total = goods, ship, sp.Surcharge, costTotal, total
		out.PolicyID, out.PolicyVersion = sp.PolicyID, sp.PolicyVersion
		for i := range out.Lines {
			sort.SliceStable(out.Lines[i].Costs, func(a, b int) bool {
				return kindRank(out.Lines[i].Costs[a].Kind) < kindRank(out.Lines[i].Costs[b].Kind)
			})
		}
	}
	return total, true
}

func sum3(a, b, c int64) (int64, bool) {
	t, ok := add(a, b)
	if !ok {
		return 0, false
	}
	return add(t, c)
}

// groupsOf 는 후보를 판매처별 주문 그룹으로 나눈다. 순서는 입력 순서를 따른다.
func groupsOf(items []Item, kinds map[string]bool) []*group {
	idx := map[[2]string]*group{}
	var out []*group
	for i := range items {
		it := &items[i]
		key := it.GroupKey
		if key == "" {
			key = "offer:" + itoa(it.OfferID)
		}
		k := [2]string{itoa(it.SellerID), key}
		g := idx[k]
		if g == nil {
			g = &group{sellerID: it.SellerID, key: it.GroupKey}
			idx[k] = g
			out = append(out, g)
		}
		g.items = append(g.items, it)
		g.costs = append(g.costs, includedCosts(it, kinds))
	}
	return out
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// singleOrder 는 한 판매 조건을 units 개 구매하는 독립 주문이다.
func singleOrder(it *Item, kinds map[string]bool, units int64) (Order, bool) {
	g := &group{sellerID: it.SellerID, key: it.GroupKey, items: []*Item{it}, costs: [][]Cost{includedCosts(it, kinds)}}
	var o Order
	if _, ok := evalGroup(g, []int64{units}, &o); !ok {
		return Order{}, false
	}
	return o, true
}
