package feed

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"searchproxy/internal/catalog"
	"searchproxy/internal/core"
)

// ParseCSV 는 피드 CSV 를 표준 항목으로 읽는다. 열: listing_id, option_id, op, observed_at, category, brand, product_name, model, gtin,
// variant_label, url, price, stock, attrs, costs, shipping_policy_id. attrs 는 "코드=값 단위;코드=값 단위", costs 는 "종류=금액;종류=" (금액 비움=미확인).
func ParseCSV(r io.Reader) (items []Item, rejects []string, err error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	head, err := cr.Read()
	if err != nil {
		return nil, nil, core.Invalid("CSV 헤더를 읽을 수 없습니다")
	}
	col := map[string]int{}
	for i, h := range head {
		col[strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\ufeff")))] = i
	}
	for _, need := range []string{"listing_id", "price", "url"} {
		if _, ok := col[need]; !ok {
			return nil, nil, core.Invalid("CSV 에 %q 열이 없습니다", need)
		}
	}
	get := func(rec []string, n string) string {
		if i, ok := col[n]; ok && i < len(rec) {
			return strings.TrimSpace(rec[i])
		}
		return ""
	}
	line := 1
	for {
		rec, e := cr.Read()
		if errors.Is(e, io.EOF) {
			break
		}
		line++
		if e != nil {
			rejects = append(rejects, fmt.Sprintf("%d행: %v", line, e))
			continue
		}
		it := Item{ListingID: get(rec, "listing_id"), OptionID: get(rec, "option_id"), Op: get(rec, "op"), Category: get(rec, "category"), Brand: get(rec, "brand"),
			ProductName: get(rec, "product_name"), Model: get(rec, "model"), GTIN: get(rec, "gtin"), VariantLabel: get(rec, "variant_label"), URL: get(rec, "url")}
		if v := get(rec, "price"); v != "" {
			n, e := strconv.ParseInt(strings.ReplaceAll(v, ",", ""), 10, 64)
			if e != nil {
				rejects = append(rejects, fmt.Sprintf("%d행: price 가 올바르지 않습니다", line))
				continue
			}
			it.Price = n
		}
		if v := get(rec, "stock"); v != "" {
			n, e := strconv.ParseInt(v, 10, 64)
			if e != nil {
				rejects = append(rejects, fmt.Sprintf("%d행: stock 이 올바르지 않습니다", line))
				continue
			}
			it.Stock = &n
		}
		if v := get(rec, "observed_at"); v != "" {
			t, e := time.Parse(time.RFC3339, v)
			if e != nil {
				rejects = append(rejects, fmt.Sprintf("%d행: observed_at 은 RFC3339 형식이어야 합니다", line))
				continue
			}
			it.ObservedAt = &t
		}
		if v := get(rec, "shipping_policy_id"); v != "" {
			n, e := strconv.ParseInt(v, 10, 64)
			if e != nil {
				rejects = append(rejects, fmt.Sprintf("%d행: shipping_policy_id 가 올바르지 않습니다", line))
				continue
			}
			it.ShippingPolicyID = &n
		}
		if v := get(rec, "attrs"); v != "" {
			it.Attrs = map[string]catalog.RawValue{}
			for _, kv := range strings.Split(v, ";") {
				code, val, ok := strings.Cut(strings.TrimSpace(kv), "=")
				if !ok || code == "" {
					continue
				}
				parts := strings.Fields(val)
				rv := catalog.RawValue{Value: strings.TrimSpace(val)}
				if len(parts) == 2 {
					rv = catalog.RawValue{Value: parts[0], Unit: parts[1]}
				}
				it.Attrs[strings.TrimSpace(code)] = rv
			}
		}
		if v := get(rec, "costs"); v != "" {
			it.Costs = map[string]*int64{}
			for _, kv := range strings.Split(v, ";") {
				kind, val, ok := strings.Cut(strings.TrimSpace(kv), "=")
				if !ok || kind == "" {
					continue
				}
				if strings.TrimSpace(val) == "" {
					it.Costs[strings.TrimSpace(kind)] = nil
					continue
				}
				n, e := strconv.ParseInt(strings.TrimSpace(val), 10, 64)
				if e != nil {
					rejects = append(rejects, fmt.Sprintf("%d행: 비용 %s 가 올바르지 않습니다", line, kind))
					continue
				}
				it.Costs[strings.TrimSpace(kind)] = &n
			}
		}
		items = append(items, it)
	}
	return items, rejects, nil
}
