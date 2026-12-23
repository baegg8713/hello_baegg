package web

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"searchproxy/internal/compare"

	"github.com/go-chi/chi/v5"

	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html/template"
	"log"
	"searchproxy/internal/catalog/unit"
	"strconv"
	"strings"
	"time"
)

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func comma(n int64) string {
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
	if neg {
		return "-" + string(out)
	}
	return string(out)
}

func won(n int64) string { return comma(n) + "원" }

// liters 는 mL 를 L 단위 문자열로 바꾼다(예: 24000 → 24L, 500 → 0.5L).
func liters(ml int64) string {
	if ml%1000 == 0 {
		return comma(ml/1000) + "L"
	}
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.3f", float64(ml)/1000), "0"), ".") + "L"
}

func kst(t time.Time) string { return t.In(KST).Format("2006-01-02 15:04") + " (KST)" }

func kstDate(t time.Time) string { return t.In(KST).Format("2006-01-02") }

func loadTemplates() (map[string]*template.Template, error) {
	funcs := template.FuncMap{"won": won, "comma": comma, "liters": liters, "kst": kst, "kstDate": kstDate,
		"add": func(a, b int) int { return a + b }, "add64": func(a, b int64) int64 { return a + b }, "costOf": costOf, "deref": deref, "pager": newPager, "kindLabel": kindLabel,
		"join": strings.Join, "csvSections": func() []string {
			return []string{"sessions", "sources", "pages", "crawlers", "routes", "revenue", "product"}
		}, "opList": func() []string { return []string{"eq", "gte", "lte", "in"} }, "contains": func(list []string, v string) bool {
			for _, x := range list {
				if x == v {
					return true
				}
			}
			return false
		}, "dtLocal": func(t time.Time) string { return t.In(KST).Format("2006-01-02T15:04") }, "nullInt": func(v sql.NullInt64) string {
			if !v.Valid {
				return ""
			}
			return strconv.FormatInt(v.Int64, 10)
		}, "pct": func(v float64) string { return strconv.FormatFloat(v*100, 'f', 1, 64) + "%" }, "f1": func(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) }, "ptr": func(p *int64) string {
			if p == nil {
				return ""
			}
			return strconv.FormatInt(*p, 10)
		}}
	pages := []string{"home.html", "category.html", "compare.html", "method.html", "privacy.html", "error.html", "gone.html",
		"admin_login.html", "admin_dashboard.html", "admin_queue.html", "admin_report.html", "admin_offer.html", "admin_offers.html",
		"admin_offer_new.html", "admin_sources.html", "admin_shipping.html", "admin_sellers.html", "admin_categories.html",
		"admin_products.html", "admin_product.html", "admin_pages.html", "admin_page_form.html", "admin_audit.html",
		"admin_metrics.html", "admin_affiliate.html", "admin_experiments.html", "admin_aitest.html", "admin_feeds.html", "admin_feed_review.html"}
	out := map[string]*template.Template{}
	for _, p := range pages {
		t, err := template.New("").Funcs(funcs).ParseFS(assets, "templates/layout.html", "templates/pager.html", "templates/"+p)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		out[p] = t
	}
	return out, nil
}

func hashString(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:16])
}

func logf(format string, a ...any) { log.Printf(format, a...) }

func fmtSscan(s string, n *int64) (int, error) { return fmt.Sscan(s, n) }

func chiParam(r *http.Request, name string) string { return chi.URLParam(r, name) }

type unitInfo struct{ Code, Name, Dimension string }

func unitInfos(r *unit.Registry) []unitInfo {
	var out []unitInfo
	for _, u := range unit.DefaultUnits() {
		if _, ok := r.Get(u.Code); ok {
			out = append(out, unitInfo{u.Code, u.Name, u.Dimension})
		}
	}
	return out
}

func rawOrNil(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return json.RawMessage(b)
}

// costOf 는 구매 내역 줄에서 비용 종류별 금액을 찾는다.
func costOf(l compare.Line, kind string) int64 {
	var t int64
	for _, c := range l.Costs {
		if c.Kind == kind {
			t += c.Amount
		}
	}
	return t
}

func deref(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

func kindLabel(k string) string {
	if l, ok := compare.CostLabel[k]; ok {
		return l
	}
	return k
}

// pagerData 는 목록 페이지 이동 링크를 만드는 데이터다. Query 는 page 를 뺀 현재 필터다.
type pagerData struct {
	Base             string
	Query            string
	Page, Pages      int
	Total            int
	HasPrev, HasNext bool
}

func newPager(total, page, perPage int, query, base string) pagerData {
	pages := (total + perPage - 1) / perPage
	if pages < 1 {
		pages = 1
	}
	return pagerData{Base: base, Query: query, Page: page, Pages: pages, Total: total, HasPrev: page > 1, HasNext: page < pages}
}

func (p pagerData) Link(page int) string {
	v, _ := url.ParseQuery(p.Query)
	v.Set("page", strconv.Itoa(page))
	return p.Base + "?" + v.Encode()
}
