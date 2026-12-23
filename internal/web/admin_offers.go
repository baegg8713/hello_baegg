package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"searchproxy/internal/catalog"
	"searchproxy/internal/compare"
	"searchproxy/internal/core"
	"searchproxy/internal/offer"
	"searchproxy/internal/pages"
)

// --- 목록·상세 -----------------------------------------------------------

type offersListData struct {
	Result     core.Paged[offer.ListRow]
	Categories []catalog.Category
	Sellers    []offer.Seller
	Licenses   []offer.License
	Q          string
	CategoryID int64
	SellerID   int64
	LicenseID  int64
	Status     string
	Expired    string
	Query      string // 페이지 이동 링크에 붙일 현재 필터
	Admin      core.Admin
}

func filterFromQuery(r *http.Request, now time.Time) offer.Filter {
	q := r.URL.Query()
	f := offer.Filter{Q: strings.TrimSpace(q.Get("q")), CategoryID: qInt(r, "category_id"), SellerID: qInt(r, "seller_id"),
		LicenseID: qInt(r, "license_id"), Status: q.Get("status"), Now: now, Page: pageReq(r)}
	switch q.Get("expired") {
	case "1":
		t := true
		f.Expired = &t
	case "0":
		t := false
		f.Expired = &t
	}
	return f
}

func (s *Server) adminOffers(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	f := filterFromQuery(r, s.now())
	res, err := offer.SearchOffers(ctx, s.DB, f)
	d := offersListData{Result: res, Q: f.Q, CategoryID: f.CategoryID, SellerID: f.SellerID, LicenseID: f.LicenseID, Status: f.Status,
		Expired: r.URL.Query().Get("expired"), Admin: adminFrom(r)}
	if err == nil {
		d.Categories, err = catalog.ListCategories(ctx, s.DB, true)
	}
	if err == nil {
		d.Sellers, err = offer.ListSellers(ctx, s.DB, true)
	}
	if err == nil {
		d.Licenses, err = offer.ListLicenses(ctx, s.DB)
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	v := r.URL.Query()
	v.Del("page")
	v.Del("msg")
	d.Query = v.Encode()
	s.adminRender(w, r, http.StatusOK, "admin_offers.html", "판매 조건", d)
}

type offerDetail struct {
	Offer        offer.ListRow
	Entry        offer.Entry
	Costs        []offer.CostRow
	Observations core.Paged[offer.Observation]
	Audit        core.Paged[core.AuditEntry]
	Reports      int
	Admin        core.Admin
	CostLabels   map[string]string
}

func (s *Server) adminOffer(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.errorPage(w, r, http.StatusNotFound, "판매 조건이 없습니다")
		return
	}
	ctx := r.Context()
	now := s.now()
	d := offerDetail{Admin: adminFrom(r), CostLabels: compare.CostLabel}
	row, err := offer.GetListRow(ctx, s.DB, id, now)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d.Offer = row
	ents, err := offer.Load(ctx, s.DB, offer.Selection{OfferIDs: []int64{id}, CostKinds: nil}, now)
	if err == nil && len(ents) > 0 {
		d.Entry = ents[0]
	}
	if err == nil {
		d.Costs, err = offer.ListCosts(ctx, s.DB, id)
	}
	if err == nil {
		d.Observations, err = offer.Observations(ctx, s.DB, id, core.PageReq{Page: 1, PerPage: 30})
	}
	if err == nil {
		d.Audit, err = core.SearchAudit(ctx, s.DB, core.AuditFilter{Entity: "offer", EntityID: id, Page: core.PageReq{Page: 1, PerPage: 30}})
	}
	if err == nil {
		err = s.DB.GetContext(ctx, &d.Reports, `SELECT count(*) FROM price_reports WHERE offer_id = $1 AND status = 'open'`, id)
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.adminRender(w, r, http.StatusOK, "admin_offer.html", fmt.Sprintf("판매 조건 #%d", id), d)
}

// --- 재확인 --------------------------------------------------------------

// optIntForm 은 폼 값을 해석한다: 빈 값은 변경 없음, "-" 는 미확인(재고는 제한 없음), 숫자는 값이다.
func optIntForm(v string) (offer.Opt, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return offer.Opt{}, nil
	}
	if v == "-" {
		return offer.Opt{Set: true}, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return offer.Opt{}, core.Invalid("숫자가 올바르지 않습니다: %q", v)
	}
	return offer.Opt{Set: true, Val: &n}, nil
}

func (s *Server) applyVerify(r *http.Request, id int64, ch offer.Change, seconds int) error {
	admin := adminFrom(r)
	if err := offer.Verify(r.Context(), s.DB, admin.ID, id, ch, s.now()); err != nil {
		return err
	}
	if seconds > 0 {
		s.DB.ExecContext(r.Context(), `INSERT INTO reverify_log (offer_id, admin_id, seconds, created_at) VALUES ($1,$2,$3,$4)`, id, admin.ID, seconds, s.now())
	}
	// 같은 주소의 이전 결과가 남지 않도록 즉시 비우고 다시 계산한다. 버전·색인 알림은 Refresh 가 처리한다.
	s.cache.Invalidate()
	_, err := s.Engine.Refresh(r.Context(), s.DB, s.now())
	return err
}

func (s *Server) adminVerifyForm(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.errorPage(w, r, http.StatusNotFound, "판매 조건이 없습니다")
		return
	}
	var ch offer.Change
	ch.Note = r.PostFormValue("note")
	var perr error
	if v := strings.TrimSpace(r.PostFormValue("price")); v != "" {
		n, e := strconv.ParseInt(v, 10, 64)
		if e != nil {
			perr = core.Invalid("가격이 올바르지 않습니다")
		}
		ch.Price = &n
	}
	if v := r.PostFormValue("status"); v != "" {
		ch.Status = &v
	}
	if ch.Stock, err = optIntForm(r.PostFormValue("stock")); err != nil && perr == nil {
		perr = err
	}
	ch.Costs = map[string]offer.Opt{}
	for key, vals := range r.PostForm {
		if !strings.HasPrefix(key, "cost_") || len(vals) == 0 {
			continue
		}
		o, e := optIntForm(vals[0])
		if e != nil && perr == nil {
			perr = e
		}
		if o.Set {
			ch.Costs[strings.TrimPrefix(key, "cost_")] = o
		}
	}
	// 호환: 이전 폼의 필드 이름
	for _, kv := range [][2]string{{"option_fee", "option"}, {"install_fee", "install"}, {"removal_fee", "removal"}} {
		if o, e := optIntForm(r.PostFormValue(kv[0])); e == nil && o.Set {
			ch.Costs[kv[1]] = o
		}
	}
	seconds, _ := strconv.Atoi(r.PostFormValue("seconds"))
	if perr == nil {
		perr = s.applyVerify(r, id, ch, seconds)
	}
	back := fmt.Sprintf("/admin/offers/%d", id)
	if r.PostFormValue("next") == "queue" {
		back = "/admin/queue"
	}
	if errors.Is(perr, core.ErrNotFound) {
		s.errorPage(w, r, http.StatusNotFound, "판매 조건이 없습니다")
		return
	}
	s.formResult(w, r, back, "재확인을 저장했습니다", perr)
}

// verifyBody 는 JSON 재확인 요청이다. 키가 없으면 변경 없음, null 이면 미확인(재고는 제한 없음)이다.
func parseVerifyJSON(raw map[string]json.RawMessage) (offer.Change, int, error) {
	var ch offer.Change
	seconds := 0
	bad := func(k string) error { return core.Invalid("%s 값이 올바르지 않습니다", k) }
	nullable := func(key string) (offer.Opt, error) {
		v, ok := raw[key]
		if !ok {
			return offer.Opt{}, nil
		}
		var p *int64
		if err := json.Unmarshal(v, &p); err != nil || (p != nil && *p < 0) {
			return offer.Opt{}, bad(key)
		}
		return offer.Opt{Set: true, Val: p}, nil
	}
	known := map[string]bool{"price": true, "status": true, "note": true, "seconds": true, "stock": true, "costs": true,
		"option_fee": true, "install_fee": true, "removal_fee": true}
	for k := range raw {
		if !known[k] {
			return ch, 0, core.Invalid("알 수 없는 필드: %s", k)
		}
	}
	if v, ok := raw["price"]; ok {
		var p int64
		if err := json.Unmarshal(v, &p); err != nil {
			return ch, 0, bad("price")
		}
		ch.Price = &p
	}
	if v, ok := raw["status"]; ok {
		var st string
		if err := json.Unmarshal(v, &st); err != nil {
			return ch, 0, bad("status")
		}
		ch.Status = &st
	}
	if v, ok := raw["note"]; ok {
		json.Unmarshal(v, &ch.Note)
	}
	if v, ok := raw["seconds"]; ok {
		json.Unmarshal(v, &seconds)
	}
	var err error
	if ch.Stock, err = nullable("stock"); err != nil {
		return ch, 0, err
	}
	ch.Costs = map[string]offer.Opt{}
	if v, ok := raw["costs"]; ok {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(v, &m); err != nil {
			return ch, 0, bad("costs")
		}
		for kind, cv := range m {
			var p *int64
			if err := json.Unmarshal(cv, &p); err != nil || (p != nil && *p < 0) {
				return ch, 0, bad("costs." + kind)
			}
			ch.Costs[kind] = offer.Opt{Set: true, Val: p}
		}
	}
	// 호환: 이전 API 의 필드
	for _, kv := range [][2]string{{"option_fee", "option"}, {"install_fee", "install"}, {"removal_fee", "removal"}} {
		o, err := nullable(kv[0])
		if err != nil {
			return ch, 0, err
		}
		if o.Set {
			ch.Costs[kv[1]] = o
		}
	}
	return ch, seconds, nil
}

func (s *Server) apiVerify(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		jsonErr(w, http.StatusNotFound, "판매 조건이 없습니다")
		return
	}
	var raw map[string]json.RawMessage
	if err := decodeJSON(w, r, &raw); err != nil {
		s.apiFail(w, r, err)
		return
	}
	ch, seconds, err := parseVerifyJSON(raw)
	if err == nil {
		err = s.applyVerify(r, id, ch, seconds)
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "offer_id": id})
}

// --- 부가 비용 -----------------------------------------------------------

func (s *Server) adminCostForm(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.errorPage(w, r, http.StatusNotFound, "판매 조건이 없습니다")
		return
	}
	back := fmt.Sprintf("/admin/offers/%d", id)
	if r.PostFormValue("action") == "remove" {
		err = offer.RemoveCost(r.Context(), s.DB, adminFrom(r).ID, id, r.PostFormValue("kind"), r.PostFormValue("region"), s.now())
		s.formResult(w, r, back, "비용 항목을 지웠습니다(미확인으로 취급됩니다)", err)
		return
	}
	amount, aerr := formOptInt(r, "amount")
	waive, werr := formOptInt(r, "waive_over")
	c := offer.CostInput{Kind: strings.TrimSpace(r.PostFormValue("kind")), Basis: r.PostFormValue("basis"), Amount: amount, Required: formBool(r, "required"),
		Region: strings.TrimSpace(r.PostFormValue("region")), WaiveOver: waive, Evidence: r.PostFormValue("evidence")}
	if aerr != nil {
		err = aerr
	} else if werr != nil {
		err = werr
	} else {
		err = offer.SetCost(r.Context(), s.DB, adminFrom(r).ID, id, c, s.now())
	}
	s.formResult(w, r, back, "비용을 저장했습니다", err)
}

func (s *Server) apiSetCost(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		jsonErr(w, http.StatusNotFound, "판매 조건이 없습니다")
		return
	}
	var c offer.CostInput
	if err := decodeJSON(w, r, &c); err != nil {
		s.apiFail(w, r, err)
		return
	}
	if err := offer.SetCost(r.Context(), s.DB, adminFrom(r).ID, id, c, s.now()); err != nil {
		s.apiFail(w, r, err)
		return
	}
	s.cache.Invalidate()
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (s *Server) apiRemoveCost(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		jsonErr(w, http.StatusNotFound, "판매 조건이 없습니다")
		return
	}
	err = offer.RemoveCost(r.Context(), s.DB, adminFrom(r).ID, id, r.URL.Query().Get("kind"), r.URL.Query().Get("region"), s.now())
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	s.cache.Invalidate()
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

// --- 등록 ---------------------------------------------------------------

type newOfferData struct {
	Categories []catalog.Category
	Category   *catalog.Category
	Attrs      []catalog.CategoryAttr
	Sellers    []offer.Seller
	SellerID   int64
	Licenses   []offer.License
	Policies   []offer.Policy
	Pages      []pages.Page
	CostKinds  []costKindField
	Admin      core.Admin
}

type costKindField struct{ Kind, Label string }

// adminOfferNew 는 판매 조건 등록 폼이다. 상품군을 고르면 속성 입력 칸이, 판매처를 고르면 그 판매처의 유효한 배송 정책만 나타난다
// (자바스크립트 없이 선택 값을 쿼리로 다시 불러온다).
func (s *Server) adminOfferNew(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	d := newOfferData{Admin: adminFrom(r), SellerID: qInt(r, "seller_id")}
	var err error
	if d.Categories, err = catalog.ListCategories(ctx, s.DB, false); err == nil {
		d.Sellers, err = offer.ListSellers(ctx, s.DB, false)
	}
	if err == nil {
		d.Licenses, err = offer.ListLicenses(ctx, s.DB)
	}
	if err == nil {
		if cid := qInt(r, "category_id"); cid != 0 {
			var c catalog.Category
			if c, err = catalog.GetCategory(ctx, s.DB, cid); err == nil {
				d.Category = &c
				d.Attrs, err = catalog.CategoryAttrs(ctx, s.DB, cid)
				if err == nil {
					d.Pages, err = s.pagesOfCategory(r, cid)
				}
			}
		}
	}
	if err == nil && d.SellerID != 0 {
		var all []offer.Policy
		if all, err = offer.CurrentPolicies(ctx, s.DB, d.SellerID); err == nil {
			for _, p := range all {
				if p.Active {
					d.Policies = append(d.Policies, p)
				}
			}
		}
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	kinds := make([]string, 0, len(compare.CostLabel))
	for k := range compare.CostLabel {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	for _, k := range kinds {
		d.CostKinds = append(d.CostKinds, costKindField{k, compare.CostLabel[k]})
	}
	s.adminRender(w, r, http.StatusOK, "admin_offer_new.html", "판매 조건 등록", d)
}

func (s *Server) pagesOfCategory(r *http.Request, categoryID int64) ([]pages.Page, error) {
	all, err := pages.ListPages(r.Context(), s.DB, false)
	if err != nil {
		return nil, err
	}
	var out []pages.Page
	for _, p := range all {
		if p.CategoryID == categoryID {
			out = append(out, p)
		}
	}
	return out, nil
}

func (s *Server) adminOfferCreateForm(w http.ResponseWriter, r *http.Request) {
	in := offer.NewOffer{
		ProductName: strings.TrimSpace(r.PostFormValue("product_name")), VariantLabel: strings.TrimSpace(r.PostFormValue("variant_label")),
		SellerID: formInt(r, "seller_id"), SourceLicenseID: formInt(r, "source_license_id"),
		ExternalListingID: r.PostFormValue("external_listing_id"), ExternalOptionID: r.PostFormValue("external_option_id"),
		URL: strings.TrimSpace(r.PostFormValue("url")), Price: formInt(r, "price"), Attrs: map[string]catalog.RawValue{},
	}
	var cat catalog.Category
	var err error
	if cat, err = catalog.GetCategory(r.Context(), s.DB, formInt(r, "category_id")); err == nil {
		in.CategorySlug = cat.Slug
	}
	if p := formInt(r, "shipping_policy_id"); p != 0 {
		in.ShippingPolicyID = &p
	}
	if v := strings.TrimSpace(r.PostFormValue("stock")); v != "" {
		n, e := strconv.ParseInt(v, 10, 64)
		if e != nil {
			err = core.Invalid("재고가 올바르지 않습니다")
		}
		in.Stock = &n
	}
	for key, vals := range r.PostForm {
		switch {
		case strings.HasPrefix(key, "attr_") && !strings.HasPrefix(key, "attr_unit_") && len(vals) > 0 && strings.TrimSpace(vals[0]) != "":
			code := strings.TrimPrefix(key, "attr_")
			in.Attrs[code] = catalog.RawValue{Value: vals[0], Unit: r.PostFormValue("attr_unit_" + code)}
		case strings.HasPrefix(key, "cost_") && len(vals) > 0 && strings.TrimSpace(vals[0]) != "":
			kind := strings.TrimPrefix(key, "cost_")
			n, e := strconv.ParseInt(strings.TrimSpace(vals[0]), 10, 64)
			if e != nil || n < 0 {
				err = core.Invalid("%s 비용이 올바르지 않습니다", kind)
				continue
			}
			in.Costs = append(in.Costs, offer.CostInput{Kind: kind, Amount: &n})
		}
	}
	if pid := formInt(r, "page_id"); pid != 0 {
		in.PageIDs = []int64{pid}
	}
	if err != nil {
		s.formResult(w, r, "/admin/offers/new", "", err)
		return
	}
	id, err := s.Reg.Register(r.Context(), s.DB, adminFrom(r).ID, in, s.now())
	if err != nil {
		s.formResult(w, r, "/admin/offers/new", "", err)
		return
	}
	s.cache.Invalidate()
	flash(w, r, fmt.Sprintf("/admin/offers/%d", id), "판매 조건을 등록했습니다")
}

// legacyOffer 는 이전 등록 API 의 필드(bundle_ml, model_code, *_fee)도 받는다.
type legacyOffer struct {
	offer.NewOffer
	BundleML        *int64 `json:"bundle_ml"`
	ModelCode       string `json:"model_code"`
	OptionFee       *int64 `json:"option_fee"`
	OptionPerBundle bool   `json:"option_per_bundle"`
	InstallFee      *int64 `json:"install_fee"`
	RemovalFee      *int64 `json:"removal_fee"`
}

func (l legacyOffer) toNew() offer.NewOffer {
	in := l.NewOffer
	if in.Attrs == nil {
		in.Attrs = map[string]catalog.RawValue{}
	}
	if l.BundleML != nil {
		if _, ok := in.Attrs["pack_volume"]; !ok {
			in.Attrs["pack_volume"] = catalog.RawValue{Value: strconv.FormatInt(*l.BundleML, 10), Unit: "mL"}
		}
	}
	if l.ModelCode != "" {
		if _, ok := in.Attrs["model_code"]; !ok {
			in.Attrs["model_code"] = catalog.RawValue{Value: l.ModelCode}
		}
	}
	has := map[string]bool{}
	for _, c := range in.Costs {
		has[c.Kind] = true
	}
	basis := compare.BasisPerOrder
	if l.OptionPerBundle {
		basis = compare.BasisPerUnit
	}
	if !has["option"] && l.OptionFee != nil {
		in.Costs = append(in.Costs, offer.CostInput{Kind: "option", Basis: basis, Amount: l.OptionFee, Required: true})
	}
	if !has["install"] && l.InstallFee != nil {
		in.Costs = append(in.Costs, offer.CostInput{Kind: "install", Amount: l.InstallFee})
	}
	if !has["removal"] && l.RemovalFee != nil {
		in.Costs = append(in.Costs, offer.CostInput{Kind: "removal", Amount: l.RemovalFee})
	}
	return in
}

func (s *Server) apiCreateOffer(w http.ResponseWriter, r *http.Request) {
	var in legacyOffer
	if err := decodeJSON(w, r, &in); err != nil {
		s.apiFail(w, r, err)
		return
	}
	id, err := s.Reg.Register(r.Context(), s.DB, adminFrom(r).ID, in.toNew(), s.now())
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	s.cache.Invalidate()
	writeJSON(w, http.StatusCreated, map[string]any{"status": "created", "offer_id": id})
}

func (s *Server) apiListOffers(w http.ResponseWriter, r *http.Request) {
	res, err := offer.SearchOffers(r.Context(), s.DB, filterFromQuery(r, s.now()))
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	type row struct {
		ID         int64     `json:"id"`
		Product    string    `json:"product"`
		Variant    string    `json:"variant"`
		Category   string    `json:"category"`
		Seller     string    `json:"seller"`
		Price      int64     `json:"price"`
		Status     string    `json:"status"`
		VerifiedAt time.Time `json:"verified_at"`
		ExpiresAt  time.Time `json:"expires_at"`
	}
	items := make([]row, 0, len(res.Items))
	for _, o := range res.Items {
		items = append(items, row{o.ID, o.Product, o.Variant, o.Category, o.Seller, o.Price, o.Status, o.VerifiedAt, o.ExpiresAt})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": res.Total, "page": res.Page, "per_page": res.PerPage})
}
