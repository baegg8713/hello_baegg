package pages

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"searchproxy/internal/catalog/unit"
	"searchproxy/internal/compare"
)

// Won 은 금액 표시용 문자열이다.
func Won(n int64) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := strconv.FormatInt(n, 10)
	var out []byte
	for i, c := range []byte(s) {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, c)
	}
	r := string(out) + "원"
	if neg {
		return "-" + r
	}
	return r
}

var kst = time.FixedZone("KST", 9*3600)

// KST 는 화면 표시용 시각 문자열이다.
func KST(t time.Time) string { return t.In(kst).Format("2006-01-02 15:04") + " (KST)" }

// OrderText 는 구성 한 줄 요약이다(예: "가상몰 A 2묶음 + 가상몰 B").
func OrderText(o compare.Order) string {
	var parts []string
	for _, l := range o.Lines {
		if l.Units > 1 {
			parts = append(parts, fmt.Sprintf("%s %s %d개", o.Seller, l.Name, l.Units))
		} else {
			parts = append(parts, fmt.Sprintf("%s %s", o.Seller, l.Name))
		}
	}
	return strings.Join(parts, " + ")
}

// Conclusion 은 입력 조건과 일치하는 결론 문장을 만든다. 계산 방식과 질문 설정만 사용하며 상품군을 구분하지 않는다.
func Conclusion(units *unit.Registry, v View) string {
	r, p, in := v.Result, v.Page, v.Input
	if len(r.Ranked) == 0 {
		return "지금 조건을 만족하는 유효한 판매 조건이 없습니다. 아래 제외 사유를 확인하고 조건을 바꿔 보세요."
	}
	top := r.Ranked[0]
	var parts []string
	for _, o := range top.Orders {
		parts = append(parts, OrderText(o))
	}
	who := strings.Join(parts, " + ")
	costNote := ""
	var kinds []string
	for _, k := range p.Params.CostKinds {
		if l, ok := compare.CostLabel[k]; ok {
			kinds = append(kinds, l)
		}
	}
	if len(kinds) > 0 {
		costNote = strings.Join(kinds, "·") + " 포함 기준 "
	}
	var out string
	switch p.Calculator {
	case "budget_max":
		metric := metricText(units, top.TotalMetric, p.Params.MetricUnit)
		out = fmt.Sprintf("예산 %s 안에서 가장 많이 살 수 있는 구성은 %s로 총 %s, 결제 총액 %s입니다.", Won(*in.Budget), who, metric, Won(top.Total))
	case "min_requirement":
		out = fmt.Sprintf("%d%s 이상 %s기준 결제 총액이 가장 낮은 구성은 %s로 %s입니다(배송비·필수 비용 포함).", in.Target, p.Params.Target.Unit, costNote, who, Won(top.Total))
	case "unit_price":
		out = fmt.Sprintf("단위당 가격이 가장 낮은 구성은 %s로 %s당 %s(결제 총액 %s)입니다.", who, p.Params.MetricUnit, Won(top.UnitPrice), Won(top.Total))
	default:
		out = fmt.Sprintf("%s결제 총액이 가장 낮은 구성은 %s로 %s입니다(배송비·필수 비용 포함).", costNote, who, Won(top.Total))
	}
	out += fmt.Sprintf(" 확인 시각 %s.", KST(top.OldestVerified))
	if r.Eligible == 1 {
		out += " 현재 유효한 비교 후보는 1곳뿐인 단독 후보입니다."
	}
	return out
}

func metricText(units *unit.Registry, base int64, code string) string {
	if code == "" {
		return strconv.FormatInt(base, 10)
	}
	if s, err := units.Format(base, code); err == nil {
		return s
	}
	return strconv.FormatInt(base, 10)
}

// MetricText 는 지표량(기본 단위)을 질문의 표시 단위로 바꾼다.
func (v View) MetricText(units *unit.Registry, base int64) string {
	return metricText(units, base, v.Page.Params.MetricUnit)
}
