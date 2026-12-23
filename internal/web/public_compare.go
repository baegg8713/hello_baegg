package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"searchproxy/internal/compare"
	"searchproxy/internal/growth"
	"searchproxy/internal/pages"
)

type formField struct {
	Param    string
	Label    string
	Value    string
	Kind     string // number | select | text
	Min, Max int64
	Options  []string
	Optional bool
}

type preset struct {
	Label string
	URL   string
}

type rowView struct {
	Combo     compare.Combo
	Metric    string // 총 지표량(표시 단위)
	UnitPrice string
	Multi     bool // 여러 판매처 또는 여러 주문 조합
}

// compareData 는 compare.html 템플릿 입력이다.
type compareData struct {
	Page         pages.Page
	View         pages.View
	Title        string
	Conclusion   string
	Rows         []rowView
	CostKinds    []string
	Excluded     []compare.Exclusion
	Presets      []preset
	Fields       []formField
	FormError    string
	Disclosure   string
	ComputedAt   string
	Method       []string
	SingleOnly   bool
	NoResult     bool
	Attributions []string
	MetricUnit   string
	Buy          map[int64]string // 판매 조건 ID → /go 주소(비교 조건 유지)
	ShowAd       bool
	Truncated    bool
}

func (s *Server) disclosure() string {
	if s.Cfg.AffiliateActive {
		return "이 페이지의 구매 링크에는 제휴 링크가 포함될 수 있으며, 구매가 발생하면 수수료를 받을 수 있습니다. 수수료는 순위 계산에 반영하지 않습니다."
	}
	return "현재 제휴 수수료를 받지 않으며 광고를 게재하지 않습니다. 구매 링크는 일반 판매처 링크이고 결제는 판매처에서 진행합니다."
}

func methodSteps(hasCosts bool) []string {
	first := "결제 총액 = 상품 가격 × 구매 수량의 합 + 배송비 + 필수 비용입니다."
	if hasCosts {
		first = "결제 총액 = 상품 가격 × 구매 수량의 합 + 배송비 + 필수 옵션비 + 질문이 고른 부가 비용(설치·수거·키트 등)입니다."
	}
	return []string{
		first,
		"같은 판매처의 같은 배송 그룹은 주문당 고정 배송비를 한 번만 적용하고, 그룹이 다르면 따로 계산합니다. 지역 추가 배송비는 선택한 지역 기준입니다.",
		"품절, 필수 비용 미확인, 확인 유효 시간 경과, 조건 불일치 후보는 순위에서 제외하고 사유를 표시합니다.",
		"순위는 총액이 낮은 순, 판매처가 적은 순, 확인 시각이 최근인 순입니다. 제휴 여부와 수수료는 순위에 쓰지 않습니다.",
		"여러 판매처를 조합하는 경우 최대 두 판매처까지 계산하며, 판매처별 구매 수량과 링크를 각각 표시합니다.",
	}
}

// compareResult 는 HTML 과 JSON API 가 함께 쓰는 계산 진입점이다(같은 로직, 같은 결과).
func (s *Server) compareResult(r *http.Request, path string, q url.Values) (pages.Page, pages.View, error) {
	ctx := r.Context()
	page, err := pages.PageByPath(ctx, s.DB, path, false)
	if err != nil {
		return page, pages.View{}, err
	}
	in, err := pages.ParseInput(page, q)
	if err != nil {
		return page, pages.View{Page: page, Input: in}, fmt.Errorf("%w: %v", compare.ErrInvalidCondition, err)
	}
	v, err := s.Engine.Evaluate(ctx, s.DB, page, in, s.now())
	return page, v, err
}

func (s *Server) comparePage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	path := chi.URLParam(r, "category") + "/" + chi.URLParam(r, "question")
	now := s.now()
	page, err := pages.PageByPath(ctx, s.DB, path, false)
	if errors.Is(err, pages.ErrNotFound) {
		s.errorPage(w, r, http.StatusNotFound, "존재하지 않는 질문입니다")
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	visit, tracked := s.track(w, r, "compare", page.Path, true)

	in, perr := pages.ParseInput(page, r.URL.Query())
	if perr != nil {
		in, _ = pages.DefaultInput(page)
	}
	if tracked && perr == nil {
		if def, derr := pages.DefaultInput(page); derr == nil && def.CanonicalQuery() != in.CanonicalQuery() {
			s.Tracker.ConditionChange(ctx, visit, page.Path, in.Values, now)
		}
	}
	// 광고 실험: 방문자의 그룹을 정한다(실험이 없거나 광고가 꺼져 있으면 그룹 없음). 배너 그룹은 본문이 달라 캐시 키를 분리한다.
	var exp *growth.Experiment
	group := s.adsOverride
	if tracked && visit.Kind == growth.KindHuman && s.Cfg.AdsActive && page.AdsAllowed && s.adsOverride == "" {
		if e, err := growth.ActiveFor(ctx, s.DB, page.CategoryID, page.Path, now); err == nil && e != nil {
			exp = e
			if g, err := growth.Assign(ctx, s.DB, e.ID, visit.VisitorID, now); err == nil {
				group = g
			}
		}
	}
	// 캐시 키는 질문 설정에 정의된 조건만 정규화해서 만든다(임의 쿼리 매개변수는 키에 들어가지 않는다).
	key := page.Path + "?" + in.CanonicalQuery()
	if group == growth.GroupBanner || group == "banner" {
		key += "|banner"
	}
	if perr == nil && !s.Cfg.DisableCache {
		if body, status, ttl, ads, ok := s.cache.get(key, now); ok {
			s.Metrics.ObserveCache(now, true)
			if exp != nil && ads {
				s.Tracker.MarkExposure(ctx, visit.SessionID, exp.ID, group, r.URL.Path)
			}
			writeCached(w, r, status, body, ttl)
			return
		}
		s.Metrics.ObserveCache(now, false)
	}
	gen := s.cache.generation()

	view, err := s.Engine.Evaluate(ctx, s.DB, page, in, now)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := s.buildCompareData(page, view, group)
	if exp != nil && view.Result.AdsAllowed {
		s.Tracker.MarkExposure(ctx, visit.SessionID, exp.ID, group, r.URL.Path)
	}
	status := http.StatusOK
	if perr != nil {
		status = http.StatusBadRequest
		d.FormError = perr.Error() + ". 값을 고쳐 다시 조회해 주세요."
	}
	pd := pageData{
		Title:       d.Title + " | 결제 총액 비교",
		Description: firstNonEmpty(page.Description, d.Conclusion),
		Canonical:   s.absURL("/compare/" + page.Path),
		JSONLD:      s.jsonLD(page, d),
		Data:        d,
	}
	body, rerr := s.renderString("compare.html", pd)
	if rerr != nil {
		s.serverError(w, r, rerr)
		return
	}
	ttl := time.Duration(0)
	if status == http.StatusOK {
		ttl = view.CacheTTL()
		if !s.Cfg.DisableCache {
			s.cache.put(key, status, []byte(body), ttl, now, gen, view.Result.AdsAllowed)
		}
	}
	writeCached(w, r, status, []byte(body), ttl)
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (s *Server) buildCompareData(p pages.Page, v pages.View, group string) compareData {
	d := compareData{Page: p, View: v, Title: pages.Title(p, v.Input), Disclosure: s.disclosure(), ComputedAt: kst(v.Now),
		Method: methodSteps(len(p.Params.CostKinds) > 0), Attributions: v.Attributions, MetricUnit: p.Params.MetricUnit,
		CostKinds: v.Result.CostKinds, Truncated: v.Result.Truncated, Buy: map[int64]string{}}
	for _, e := range v.Result.Excluded {
		if e.Reason == compare.ReasonRevoked {
			continue // 사용 권한이 없는 데이터는 이름도 공개하지 않는다
		}
		d.Excluded = append(d.Excluded, e)
	}
	for _, c := range v.Result.Ranked {
		rv := rowView{Combo: c, Multi: c.Sellers() > 1 || len(c.Orders) > 1}
		if c.TotalMetric > 0 && p.Params.MetricUnit != "" {
			rv.Metric = v.MetricText(s.Units, c.TotalMetric)
			rv.UnitPrice = pages.Won(c.UnitPrice)
		}
		d.Rows = append(d.Rows, rv)
		for _, l := range c.Lines() {
			d.Buy[l.OfferID] = s.buyURL(p, v.Input, l.OfferID, l.Units)
		}
	}
	pr := p.Params
	field := func(spec *pages.InputSpec, optional bool) {
		if spec == nil {
			return
		}
		label := spec.Label
		if label == "" {
			label = spec.Param
		}
		d.Fields = append(d.Fields, formField{Param: spec.Param, Label: label, Value: v.Input.Values[spec.Param], Kind: "number", Min: spec.Min, Max: spec.Max, Optional: optional})
	}
	field(pr.Target, false)
	field(pr.Cap, true)
	field(pr.Budget, false)
	if rg := pr.Region; rg != nil {
		kind := "text"
		if len(rg.Options) > 0 {
			kind = "select"
		}
		d.Fields = append(d.Fields, formField{Param: rg.Param, Label: firstNonEmpty(rg.Label, rg.Param), Value: v.Input.Region, Kind: kind, Options: rg.Options, Optional: true})
	}
	if pr.Target != nil {
		for _, n := range pr.Target.Presets {
			q := url.Values{pr.Target.Param: {strconv.FormatInt(n, 10)}}
			d.Presets = append(d.Presets, preset{Label: fmt.Sprintf("%d%s 이상", n, pr.Target.Unit), URL: "/compare/" + p.Path + queryString(q)})
		}
	}
	d.NoResult = len(v.Result.Ranked) == 0
	d.SingleOnly = v.Result.Eligible == 1 && !d.NoResult
	d.Conclusion = pages.Conclusion(s.Units, v)
	d.ShowAd = s.Cfg.AdsActive && p.AdsAllowed && v.Result.AdsAllowed && group == "banner"
	return d
}

// buyURL 은 비교 조건을 유지한 구매 링크다. 외부 주소는 받지 않고 판매 조건 ID 만 쓴다.
func (s *Server) buyURL(p pages.Page, in pages.Input, offerID, units int64) string {
	q := url.Values{}
	for k, v := range in.Values {
		q.Set(k, v)
	}
	q.Set("from", p.Path)
	q.Set("q", strconv.FormatInt(units, 10))
	return fmt.Sprintf("/go/%d?%s", offerID, q.Encode())
}

func lineText(o compare.Order) string { return pages.OrderText(o) }

// jsonLD 는 순위표와 같은 수치를 구조화 데이터로 내보낸다.
// 한 판매처 한 주문은 판매처가 있는 Offer, 여러 판매처·여러 주문 조합은 판매처 없이 조합 총액만 가진 Offer 로 구분한다.
func (s *Server) jsonLD(p pages.Page, d compareData) template.HTML {
	items := []any{}
	for i, rv := range d.Rows {
		c := rv.Combo
		var names []string
		valid := time.Time{}
		for _, o := range c.Orders {
			names = append(names, lineText(o))
			for _, l := range o.Lines {
				if en, ok := d.View.Entries[l.OfferID]; ok {
					if e := en.Item.ExpiresAt(); valid.IsZero() || e.Before(valid) {
						valid = e
					}
				}
			}
		}
		o := map[string]any{
			"@type": "Offer", "price": strconv.FormatInt(c.Total, 10), "priceCurrency": "KRW",
			"name": strings.Join(names, " + "),
		}
		if !rv.Multi {
			o["description"] = "단일 판매처 결제 총액(배송비·필수 비용 포함)"
			o["seller"] = map[string]any{"@type": "Organization", "name": c.Orders[0].Seller}
			o["url"] = s.absURL(fmt.Sprintf("/go/%d", c.Orders[0].Lines[0].OfferID))
		} else {
			o["description"] = "여러 판매처 조합 결제 총액(배송비·필수 비용 포함)"
		}
		if !valid.IsZero() {
			o["priceValidUntil"] = valid.UTC().Format(time.RFC3339)
		}
		items = append(items, map[string]any{"@type": "ListItem", "position": i + 1, "item": o})
	}
	doc := map[string]any{
		"@context": "https://schema.org", "@type": "ItemList", "name": d.Title,
		"dateModified": p.Lastmod.UTC().Format(time.RFC3339), "itemListElement": items,
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return ""
	}
	return template.HTML(`<script type="application/ld+json">` + string(b) + `</script>`)
}
