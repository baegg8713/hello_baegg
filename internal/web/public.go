package web

import (
	"context"
	"database/sql"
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
	"searchproxy/internal/offer"
	"searchproxy/internal/pages"
)

// compareData 는 compare.html 템플릿 입력이다.
type compareData struct {
	Page         pages.Page
	View         pages.View
	Conclusion   string
	Rows         []compare.Combo
	Excluded     []compare.Exclusion
	Presets      []preset
	FormError    string
	Mode         string
	Input        pages.Input
	BudgetValue  string
	Disclosure   string
	ComputedAt   string
	Method       []string
	SingleOnly   bool
	NoResult     bool
	Attributions []string
}

type preset struct {
	Label string
	URL   string
}

func (s *Server) disclosure() string {
	if s.Cfg.AffiliateActive {
		return "이 페이지의 구매 링크에는 제휴 링크가 포함될 수 있으며, 구매가 발생하면 수수료를 받을 수 있습니다. 수수료는 순위 계산에 반영하지 않습니다."
	}
	return "현재 제휴 수수료를 받지 않으며 광고를 게재하지 않습니다. 구매 링크는 일반 판매처 링크이고 결제는 판매처에서 진행합니다."
}

func methodSteps(p pages.Page) []string {
	steps := []string{
		"결제 총액 = 상품 가격 × 구매 묶음 수 + 배송비 + 필수 옵션비" + map[bool]string{true: " + 설치·수거비", false: ""}[p.IsAppliance()] + " 입니다.",
		"품절, 필수 비용 미확인, 확인 유효 시간 경과, 조건 불일치 후보는 순위에서 제외하고 사유를 표시합니다.",
		"순위는 총액이 낮은 순, 판매처가 적은 순, 확인 시각이 최근인 순입니다. 제휴 여부와 수수료는 순위에 쓰지 않습니다.",
	}
	if !p.IsAppliance() {
		steps = append(steps, "여러 판매처를 조합하는 경우 최대 두 판매처까지 계산하며, 판매처별 구매 수량과 링크를 각각 표시합니다.")
	}
	return steps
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
	s.visitor(w, r, true)

	key := r.URL.Path + "?" + r.URL.Query().Encode()
	if body, status, ttl, ok := s.cache.get(key, now); ok {
		writeCached(w, status, body, ttl)
		return
	}
	gen := s.cache.generation()

	in, perr := pages.ParseInput(page, r.URL.Query())
	if perr != nil {
		in, _ = pages.DefaultInput(page)
	}
	view, err := pages.Evaluate(ctx, s.DB, page, in, now)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := s.buildCompareData(page, view)
	status := http.StatusOK
	if perr != nil {
		status = http.StatusBadRequest
		d.FormError = perr.Error() + ". 값을 고쳐 다시 조회해 주세요."
	}
	pd := pageData{
		Title:       page.Question + " | 결제 총액 비교",
		Description: d.Conclusion,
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
		s.cache.put(key, status, []byte(body), ttl, now, gen)
	}
	writeCached(w, status, []byte(body), ttl)
}

func (s *Server) renderString(name string, pd pageData) (string, error) {
	t, ok := s.tmpl[name]
	if !ok {
		return "", fmt.Errorf("template missing: %s", name)
	}
	var sb strings.Builder
	if err := t.ExecuteTemplate(&sb, "layout", pd); err != nil {
		return "", err
	}
	return sb.String(), nil
}

func (s *Server) buildCompareData(p pages.Page, v pages.View) compareData {
	d := compareData{Page: p, View: v, Mode: p.Mode, Input: v.Input, Rows: v.Result.Ranked,
		Disclosure: s.disclosure(), ComputedAt: kst(v.Now), Method: methodSteps(p), Attributions: v.Attributions}
	for _, e := range v.Result.Excluded {
		if e.Reason == compare.ReasonRevoked {
			continue // 사용 권한이 없는 데이터는 이름도 공개하지 않는다
		}
		d.Excluded = append(d.Excluded, e)
	}
	if v.Input.BudgetWon != nil {
		d.BudgetValue = strconv.FormatInt(*v.Input.BudgetWon, 10)
	}
	if p.Mode == pages.ModeWaterMin {
		for _, l := range p.Cfg.MinLOptions {
			q := url.Values{"min_l": {strconv.FormatInt(l, 10)}}
			d.Presets = append(d.Presets, preset{Label: fmt.Sprintf("%dL 이상", l), URL: "/compare/" + p.Path + queryString(q)})
		}
	}
	d.NoResult = len(v.Result.Ranked) == 0
	d.SingleOnly = v.Result.Eligible == 1 && !d.NoResult
	d.Conclusion = s.conclusion(p, v)
	return d
}

func lineText(l compare.Line, appliance bool) string {
	if appliance {
		return l.Seller
	}
	return fmt.Sprintf("%s %d묶음", l.Seller, l.Bundles)
}

func (s *Server) conclusion(p pages.Page, v pages.View) string {
	if len(v.Result.Ranked) == 0 {
		return "지금 조건을 만족하는 유효한 판매 조건이 없습니다. 아래 제외 사유를 확인하고 조건을 바꿔 보세요."
	}
	top := v.Result.Ranked[0]
	var parts []string
	for _, l := range top.Lines {
		parts = append(parts, lineText(l, p.IsAppliance()))
	}
	who := strings.Join(parts, " + ")
	cond := ""
	switch p.Mode {
	case pages.ModeWaterMin:
		cond = fmt.Sprintf("%dL 이상 기준 ", v.Input.MinL)
	case pages.ModeWaterSmall:
		cond = fmt.Sprintf("500mL %d병 이상 기준 ", v.Input.Bottles)
	case pages.ModeWaterBudget:
		cond = fmt.Sprintf("예산 %s 안에서 ", won(*v.Input.BudgetWon))
	case pages.ModeApplInstall:
		cond = "기본 설치 포함 기준 "
	case pages.ModeApplRemoval:
		cond = "설치와 기존 제품 수거 포함 기준 "
	case pages.ModeApplStacking:
		cond = "직렬 설치 포함 기준 "
	}
	var out string
	if p.Mode == pages.ModeWaterBudget {
		out = fmt.Sprintf("%s가장 많이 살 수 있는 구성은 %s로 총 %s, 결제 총액 %s입니다.", cond, who, liters(top.TotalML), won(top.Total))
	} else {
		out = fmt.Sprintf("%s결제 총액이 가장 낮은 구성은 %s로 %s입니다(배송비·필수 비용 포함).", cond, who, won(top.Total))
	}
	out += fmt.Sprintf(" 확인 시각 %s.", kst(top.OldestVerified))
	if v.Result.Eligible == 1 {
		out += " 현재 유효한 비교 후보는 1곳뿐인 단독 후보입니다."
	}
	return out
}

// jsonLD 는 순위표와 같은 수치를 구조화 데이터로 내보낸다.
// 한 판매처 구성은 판매처가 있는 Offer, 여러 판매처 조합은 판매처 없이 조합 총액만 가진 Offer 로 구분한다.
func (s *Server) jsonLD(p pages.Page, d compareData) template.HTML {
	items := []any{}
	for i, c := range d.Rows {
		var names []string
		valid := time.Time{}
		for _, l := range c.Lines {
			names = append(names, lineText(l, p.IsAppliance()))
			if row, ok := d.View.Rows[l.OfferID]; ok {
				if e := row.Candidate().ExpiresAt(); valid.IsZero() || e.Before(valid) {
					valid = e
				}
			}
		}
		o := map[string]any{
			"@type": "Offer", "price": strconv.FormatInt(c.Total, 10), "priceCurrency": "KRW",
			"name": strings.Join(names, " + "),
		}
		if len(c.Lines) == 1 {
			o["description"] = "단일 판매처 결제 총액(배송비·필수 비용 포함)"
			o["seller"] = map[string]any{"@type": "Organization", "name": c.Lines[0].Seller}
			o["url"] = s.absURL(fmt.Sprintf("/go/%d", c.Lines[0].OfferID))
		} else {
			o["description"] = "여러 판매처 조합 결제 총액(배송비·필수 비용 포함)"
		}
		if !valid.IsZero() {
			o["priceValidUntil"] = valid.UTC().Format(time.RFC3339)
		}
		items = append(items, map[string]any{"@type": "ListItem", "position": i + 1, "item": o})
	}
	doc := map[string]any{
		"@context": "https://schema.org", "@type": "ItemList", "name": p.Question,
		"dateModified": p.Lastmod.UTC().Format(time.RFC3339), "itemListElement": items,
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return ""
	}
	return template.HTML(`<script type="application/ld+json">` + string(b) + `</script>`)
}

// --- 홈과 안내 ---------------------------------------------------------

type homeData struct {
	Groups     []group
	Disclosure string
	Method     []string
}

type group struct {
	Slug, Name string
	Pages      []pages.Page
}

func (s *Server) groups(ctx context.Context) ([]group, error) {
	ps, err := pages.ListPages(ctx, s.DB, true)
	if err != nil {
		return nil, err
	}
	var gs []group
	for _, p := range ps {
		if len(gs) == 0 || gs[len(gs)-1].Slug != p.CategorySlug {
			gs = append(gs, group{Slug: p.CategorySlug, Name: p.Category})
		}
		g := &gs[len(gs)-1]
		g.Pages = append(g.Pages, p)
	}
	return gs, nil
}

func (s *Server) home(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		s.errorPage(w, r, http.StatusNotFound, "페이지를 찾을 수 없습니다")
		return
	}
	s.visitor(w, r, true)
	gs, err := s.groups(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, http.StatusOK, "home.html", pageData{
		Title: "배송비까지 포함한 결제 총액 비교", Canonical: s.absURL("/"),
		Description: "배송비와 필수 비용을 포함한 실제 결제 총액으로 판매처를 비교합니다.",
		Data:        homeData{Groups: gs, Disclosure: s.disclosure(), Method: methodSteps(pages.Page{})},
	})
}

func (s *Server) categoryPage(w http.ResponseWriter, r *http.Request) {
	s.visitor(w, r, true)
	gs, err := s.groups(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	slug := chi.URLParam(r, "slug")
	for _, g := range gs {
		if g.Slug == slug {
			s.render(w, http.StatusOK, "category.html", pageData{
				Title: g.Name + " 비교 질문", Canonical: s.absURL("/category/" + slug), Data: g,
			})
			return
		}
	}
	s.errorPage(w, r, http.StatusNotFound, "존재하지 않는 상품군입니다")
}

func (s *Server) methodPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, http.StatusOK, "method.html", pageData{
		Title: "계산 방법", Canonical: s.absURL("/about/method"),
		Data: map[string]any{"Steps": methodSteps(pages.Page{}), "Disclosure": s.disclosure()},
	})
}

func (s *Server) privacyPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, http.StatusOK, "privacy.html", pageData{Title: "개인정보 안내", Canonical: s.absURL("/about/privacy")})
}

// --- 판매처 이동 ---------------------------------------------------------

// hostAllowed 는 판매 조건의 URL 이 https 이고 등록된 판매처 도메인에 속하는지 확인한다.
func hostAllowed(rawURL, domain string) bool {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	d := strings.ToLower(domain)
	return h == d || strings.HasSuffix(h, "."+d)
}

type goneData struct {
	Message string
	Compare string
	Title   string
}

func (s *Server) goOffer(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		s.errorPage(w, r, http.StatusNotFound, "존재하지 않는 링크입니다")
		return
	}
	ctx := r.Context()
	row, err := offer.RowByID(ctx, s.DB, id)
	if errors.Is(err, sql.ErrNoRows) {
		s.errorPage(w, r, http.StatusNotFound, "존재하지 않는 링크입니다")
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	now := s.now()
	if !row.Redirectable(now) || !hostAllowed(row.URL, row.SellerDomain) {
		// 판매가 중단되었거나 유효 시간이 지난 조건은 이동하지 않고 같은 질문의 재비교 링크를 안내한다.
		var path string
		s.DB.GetContext(ctx, &path, `SELECT p.path FROM compare_pages p
			JOIN compare_page_variants cv ON cv.page_id = p.id
			WHERE cv.variant_id = $1 AND p.published ORDER BY p.id LIMIT 1`, row.VariantID)
		d := goneData{Message: "이 판매 조건은 더 이상 구매할 수 없거나 가격 확인 유효 시간이 지났습니다. 최신 비교 결과를 다시 확인해 주세요.", Title: "구매 링크를 사용할 수 없습니다"}
		if path != "" {
			d.Compare = "/compare/" + path
		}
		w.Header().Set("Cache-Control", "no-store")
		s.render(w, http.StatusGone, "gone.html", pageData{Title: d.Title, NoIndex: true, Data: d})
		return
	}
	vid, source := s.visitor(w, r, false)
	if vid != "" {
		from := ""
		if f := r.URL.Query().Get("from"); f != "" {
			var n int
			if s.DB.GetContext(ctx, &n, `SELECT count(*) FROM compare_pages WHERE path = $1 AND published`, f) == nil && n > 0 {
				from = f
			}
		}
		if _, err := s.DB.ExecContext(ctx, `INSERT INTO outbound_clicks (offer_id, page_path, visitor_id, first_source, created_at) VALUES ($1,$2,$3,$4,$5)`,
			id, from, vid, source, now); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, row.URL, http.StatusFound)
}

// --- 가격 오류 신고 -------------------------------------------------------

func clientIP(r *http.Request) string {
	h := r.RemoteAddr
	if i := strings.LastIndex(h, ":"); i > 0 {
		h = h[:i]
	}
	return h
}

func (s *Server) priceReport(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	var offerID int64
	var msg string
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var in struct {
			OfferID int64  `json:"offer_id"`
			Message string `json:"message"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, `{"error":"잘못된 요청입니다"}`, http.StatusBadRequest)
			return
		}
		offerID, msg = in.OfferID, in.Message
	} else {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "잘못된 요청입니다", http.StatusBadRequest)
			return
		}
		offerID, _ = strconv.ParseInt(r.PostForm.Get("offer_id"), 10, 64)
		msg = r.PostForm.Get("message")
	}
	if len([]rune(msg)) > 500 {
		msg = string([]rune(msg)[:500])
	}
	now := s.now()
	ip := clientIP(r)
	if !s.lim.allow("report:"+ip, 10, time.Hour, now) {
		w.Header().Set("Retry-After", "3600")
		http.Error(w, `{"error":"요청이 너무 많습니다"}`, http.StatusTooManyRequests)
		return
	}
	var exists int
	if offerID <= 0 || s.DB.GetContext(r.Context(), &exists, `SELECT count(*) FROM offers WHERE id = $1`, offerID) != nil || exists == 0 {
		http.Error(w, `{"error":"판매 조건을 찾을 수 없습니다"}`, http.StatusNotFound)
		return
	}
	reporter := hashString(ip + "|" + r.UserAgent())
	res, err := s.DB.ExecContext(r.Context(), `INSERT INTO price_reports (offer_id, reporter, message, created_at) VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING`,
		offerID, reporter, msg, now)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	n, _ := res.RowsAffected()
	w.Header().Set("Content-Type", "application/json")
	if n == 0 {
		fmt.Fprint(w, `{"status":"duplicate","message":"이미 접수된 신고입니다"}`)
		return
	}
	w.WriteHeader(http.StatusAccepted)
	fmt.Fprint(w, `{"status":"accepted","message":"신고가 접수되었습니다. 확인 후 반영하겠습니다"}`)
}
