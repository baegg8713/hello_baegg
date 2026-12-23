package web

import (
	"net/http"
	"sort"
	"strings"
	"time"

	"searchproxy/internal/catalog"
	"searchproxy/internal/core"
	"searchproxy/internal/offer"
)

// --- 판매처 ----------------------------------------------------------------

type sellersData struct {
	Sellers []offer.Seller
	Admin   core.Admin
}

func (s *Server) adminSellers(w http.ResponseWriter, r *http.Request) {
	ss, err := offer.ListSellers(r.Context(), s.DB, true)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.adminRender(w, r, http.StatusOK, "admin_sellers.html", "판매처", sellersData{Sellers: ss, Admin: adminFrom(r)})
}

func (s *Server) adminSellerSave(w http.ResponseWriter, r *http.Request) {
	in := offer.SellerInput{Name: r.PostFormValue("name"), Domain: r.PostFormValue("domain")}
	var err error
	if id := formInt(r, "id"); id != 0 {
		err = offer.UpdateSeller(r.Context(), s.DB, adminFrom(r).ID, id, in, s.now())
	} else {
		_, err = offer.CreateSeller(r.Context(), s.DB, adminFrom(r).ID, in)
	}
	s.formResult(w, r, "/admin/sellers", "판매처를 저장했습니다", err)
}

func (s *Server) adminSellerActive(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err == nil {
		err = offer.SetSellerActive(r.Context(), s.DB, adminFrom(r).ID, id, r.PostFormValue("action") != "disable", s.now())
	}
	if err == nil {
		s.Engine.Refresh(r.Context(), s.DB, s.now())
	}
	s.formResult(w, r, "/admin/sellers", "저장했습니다", err)
}

func (s *Server) apiListSellers(w http.ResponseWriter, r *http.Request) {
	ss, err := offer.ListSellers(r.Context(), s.DB, true)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	type row struct {
		ID     int64  `json:"id"`
		Name   string `json:"name"`
		Domain string `json:"domain"`
		Active bool   `json:"active"`
	}
	items := []row{}
	for _, x := range ss {
		items = append(items, row{x.ID, x.Name, x.Domain, x.Active})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) apiCreateSeller(w http.ResponseWriter, r *http.Request) {
	var in offer.SellerInput
	if err := decodeJSON(w, r, &in); err != nil {
		s.apiFail(w, r, err)
		return
	}
	id, err := offer.CreateSeller(r.Context(), s.DB, adminFrom(r).ID, in)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (s *Server) apiUpdateSeller(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	var in struct {
		offer.SellerInput
		Active *bool `json:"active"`
	}
	if err == nil {
		err = decodeJSON(w, r, &in)
	}
	if err == nil {
		err = offer.UpdateSeller(r.Context(), s.DB, adminFrom(r).ID, id, in.SellerInput, s.now())
	}
	if err == nil && in.Active != nil {
		err = offer.SetSellerActive(r.Context(), s.DB, adminFrom(r).ID, id, *in.Active, s.now())
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	s.cache.Invalidate()
	s.Engine.Refresh(r.Context(), s.DB, s.now())
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

// --- 상품군·속성 ---------------------------------------------------------------

type categoriesData struct {
	Categories []catalog.Category
	Attrs      []catalog.AttrDef
	Edit       *catalog.Category
	EditAttrs  []catalog.CategoryAttr
	Linked     map[string]catalog.CategoryAttr
	Units      []string
	Dimensions []string
	Types      []string
	Admin      core.Admin
}

func (s *Server) adminCategories(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	d := categoriesData{Admin: adminFrom(r), Linked: map[string]catalog.CategoryAttr{}}
	var err error
	if d.Categories, err = catalog.ListCategories(ctx, s.DB, true); err == nil {
		d.Attrs, err = catalog.ListAttrDefs(ctx, s.DB)
	}
	if err == nil {
		if id := qInt(r, "edit"); id != 0 {
			var c catalog.Category
			if c, err = catalog.GetCategory(ctx, s.DB, id); err == nil {
				d.Edit = &c
				d.EditAttrs, err = catalog.CategoryAttrs(ctx, s.DB, id)
				for _, a := range d.EditAttrs {
					d.Linked[a.Code] = a
				}
			}
		}
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	dims := map[string]bool{}
	for _, u := range catalogUnitList(s) {
		dims[u.Dimension] = true
		d.Units = append(d.Units, u.Code)
	}
	for k := range dims {
		d.Dimensions = append(d.Dimensions, k)
	}
	sort.Strings(d.Dimensions)
	for t := range catalog.ProductTypes {
		d.Types = append(d.Types, t)
	}
	sort.Strings(d.Types)
	s.adminRender(w, r, http.StatusOK, "admin_categories.html", "상품군과 속성", d)
}

func (s *Server) adminCategorySave(w http.ResponseWriter, r *http.Request) {
	in := catalog.CategoryInput{Slug: strings.TrimSpace(r.PostFormValue("slug")), Name: r.PostFormValue("name"), TTLSeconds: int(formInt(r, "ttl_seconds")),
		ProductType: r.PostFormValue("product_type"), RequiredPolicies: r.PostForm["required_policies"]}
	var err error
	if id := formInt(r, "id"); id != 0 {
		err = catalog.UpdateCategory(r.Context(), s.DB, adminFrom(r).ID, id, in, s.now())
	} else {
		_, err = catalog.CreateCategory(r.Context(), s.DB, adminFrom(r).ID, in)
	}
	if err == nil {
		s.Engine.Refresh(r.Context(), s.DB, s.now())
	}
	s.formResult(w, r, "/admin/categories", "상품군을 저장했습니다", err)
}

func (s *Server) adminCategoryActive(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err == nil {
		err = catalog.SetCategoryActive(r.Context(), s.DB, adminFrom(r).ID, id, r.PostFormValue("action") != "disable", s.now())
	}
	s.formResult(w, r, "/admin/categories", "저장했습니다", err)
}

func (s *Server) adminCategoryAttrs(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	var in []catalog.CategoryAttrInput
	if err == nil {
		defs, derr := catalog.ListAttrDefs(r.Context(), s.DB)
		if derr != nil {
			err = derr
		}
		for i, d := range defs {
			if formBool(r, "link_"+d.Code) {
				in = append(in, catalog.CategoryAttrInput{Code: d.Code, Required: formBool(r, "required_"+d.Code), Order: i + 1})
			}
		}
	}
	if err == nil {
		err = catalog.SetCategoryAttrs(r.Context(), s.DB, adminFrom(r).ID, id, in)
	}
	s.formResult(w, r, "/admin/categories?edit="+itoa(id), "속성 연결을 저장했습니다", err)
}

func attrInputFromForm(r *http.Request) catalog.AttrDefInput {
	in := catalog.AttrDefInput{Code: strings.TrimSpace(r.PostFormValue("code")), Name: r.PostFormValue("name"), DataType: r.PostFormValue("data_type"),
		Dimension: r.PostFormValue("dimension"), DecimalScale: int(formInt(r, "decimal_scale")), Description: r.PostFormValue("description"),
		Searchable: formBool(r, "searchable"), Comparable: formBool(r, "comparable"), Sortable: formBool(r, "sortable")}
	split := func(s string) []string {
		var out []string
		for _, p := range strings.Split(s, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
		return out
	}
	in.AllowedUnits = split(r.PostFormValue("allowed_units"))
	in.EnumValues = split(r.PostFormValue("enum_values"))
	in.MinValue, _ = formOptInt(r, "min_value")
	in.MaxValue, _ = formOptInt(r, "max_value")
	return in
}

func (s *Server) adminAttrSave(w http.ResponseWriter, r *http.Request) {
	in := attrInputFromForm(r)
	var err error
	if id := formInt(r, "id"); id != 0 {
		err = catalog.UpdateAttrDef(r.Context(), s.DB, s.Units, adminFrom(r).ID, id, in)
	} else {
		_, err = catalog.CreateAttrDef(r.Context(), s.DB, s.Units, adminFrom(r).ID, in)
	}
	s.formResult(w, r, "/admin/categories", "속성 정의를 저장했습니다", err)
}

func catalogUnitList(s *Server) []unitInfo { return unitInfos(s.Units) }

func (s *Server) apiListCategories(w http.ResponseWriter, r *http.Request) {
	cs, err := catalog.ListCategories(r.Context(), s.DB, true)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	type row struct {
		ID               int64    `json:"id"`
		Slug             string   `json:"slug"`
		Name             string   `json:"name"`
		TTLSeconds       int      `json:"ttl_seconds"`
		ProductType      string   `json:"product_type"`
		RequiredPolicies []string `json:"required_policies"`
		Active           bool     `json:"active"`
	}
	items := []row{}
	for _, c := range cs {
		items = append(items, row{c.ID, c.Slug, c.Name, c.TTLSeconds, c.ProductType, c.RequiredPolicies, c.Active})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) apiCreateCategory(w http.ResponseWriter, r *http.Request) {
	var in catalog.CategoryInput
	if err := decodeJSON(w, r, &in); err != nil {
		s.apiFail(w, r, err)
		return
	}
	id, err := catalog.CreateCategory(r.Context(), s.DB, adminFrom(r).ID, in)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (s *Server) apiUpdateCategory(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	var in struct {
		catalog.CategoryInput
		Active *bool `json:"active"`
	}
	if err == nil {
		err = decodeJSON(w, r, &in)
	}
	if err == nil {
		err = catalog.UpdateCategory(r.Context(), s.DB, adminFrom(r).ID, id, in.CategoryInput, s.now())
	}
	if err == nil && in.Active != nil {
		err = catalog.SetCategoryActive(r.Context(), s.DB, adminFrom(r).ID, id, *in.Active, s.now())
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	s.cache.Invalidate()
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (s *Server) apiSetCategoryAttrs(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	var in []catalog.CategoryAttrInput
	if err == nil {
		err = decodeJSON(w, r, &in)
	}
	if err == nil {
		err = catalog.SetCategoryAttrs(r.Context(), s.DB, adminFrom(r).ID, id, in)
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (s *Server) apiCategoryAttrs(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	var as []catalog.CategoryAttr
	if err == nil {
		as, err = catalog.CategoryAttrs(r.Context(), s.DB, id)
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	type row struct {
		Code     string   `json:"code"`
		Name     string   `json:"name"`
		Type     string   `json:"data_type"`
		Required bool     `json:"required"`
		Units    []string `json:"allowed_units"`
		Enum     []string `json:"enum_values"`
	}
	items := []row{}
	for _, a := range as {
		items = append(items, row{a.Code, a.Name, string(a.DataType), a.Required, a.AllowedUnits, a.EnumValues})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) apiListAttrs(w http.ResponseWriter, r *http.Request) {
	ds, err := catalog.ListAttrDefs(r.Context(), s.DB)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	type row struct {
		ID        int64    `json:"id"`
		Code      string   `json:"code"`
		Name      string   `json:"name"`
		Type      string   `json:"data_type"`
		Dimension string   `json:"dimension"`
		Units     []string `json:"allowed_units"`
	}
	items := []row{}
	for _, d := range ds {
		items = append(items, row{d.ID, d.Code, d.Name, string(d.DataType), d.Dimension.String, d.AllowedUnits})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) apiSaveAttr(w http.ResponseWriter, r *http.Request) {
	var in catalog.AttrDefInput
	if err := decodeJSON(w, r, &in); err != nil {
		s.apiFail(w, r, err)
		return
	}
	var id int64
	var err error
	if v := chiParam(r, "id"); v != "" {
		id, err = pathID(r, "id")
		if err == nil {
			err = catalog.UpdateAttrDef(r.Context(), s.DB, s.Units, adminFrom(r).ID, id, in)
		}
	} else {
		id, err = catalog.CreateAttrDef(r.Context(), s.DB, s.Units, adminFrom(r).ID, in)
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "id": id})
}

// --- 상품·규격 -------------------------------------------------------------

type productsData struct {
	Result     core.Paged[catalog.ProductRow]
	Categories []catalog.Category
	Q          string
	CategoryID int64
	Active     string
	Query      string
	Admin      core.Admin
}

func (s *Server) adminProducts(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	f := catalog.ProductFilter{Q: strings.TrimSpace(r.URL.Query().Get("q")), CategoryID: qInt(r, "category_id"), Page: pageReq(r)}
	active := r.URL.Query().Get("active")
	switch active {
	case "1":
		t := true
		f.Active = &t
	case "0":
		t := false
		f.Active = &t
	}
	res, err := catalog.SearchProducts(ctx, s.DB, f)
	d := productsData{Result: res, Q: f.Q, CategoryID: f.CategoryID, Active: active, Admin: adminFrom(r)}
	if err == nil {
		d.Categories, err = catalog.ListCategories(ctx, s.DB, true)
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	v := r.URL.Query()
	v.Del("page")
	v.Del("msg")
	d.Query = v.Encode()
	s.adminRender(w, r, http.StatusOK, "admin_products.html", "상품", d)
}

type productDetail struct {
	Product  catalog.ProductRow
	Variants []catalog.VariantRow
	Attrs    []catalog.CategoryAttr
	Variant  map[int64]map[string]string // 규격 ID → 속성 코드 → 입력값(수정 폼용)
	Admin    core.Admin
}

func (s *Server) adminProduct(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.errorPage(w, r, http.StatusNotFound, "상품이 없습니다")
		return
	}
	ctx := r.Context()
	res, err := catalog.SearchProducts(ctx, s.DB, catalog.ProductFilter{Page: core.PageReq{Page: 1, PerPage: 1}, Q: ""})
	_ = res
	var p catalog.ProductRow
	err = s.DB.GetContext(ctx, &p, `SELECT p.id, p.category_id, c.name AS category, p.name, p.brand, p.active, 0 AS variants, 0 AS offers FROM products p JOIN categories c ON c.id = p.category_id WHERE p.id = $1`, id)
	if err != nil {
		s.errorPage(w, r, http.StatusNotFound, "상품이 없습니다")
		return
	}
	d := productDetail{Product: p, Admin: adminFrom(r)}
	if d.Variants, err = catalog.ListVariants(ctx, s.DB, s.Units, id); err == nil {
		d.Attrs, err = catalog.CategoryAttrs(ctx, s.DB, p.CategoryID)
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.adminRender(w, r, http.StatusOK, "admin_product.html", "상품 "+p.Name, d)
}

func (s *Server) adminProductSave(w http.ResponseWriter, r *http.Request) {
	in := catalog.ProductInput{CategoryID: formInt(r, "category_id"), Name: r.PostFormValue("name"), Brand: r.PostFormValue("brand")}
	var err error
	back := "/admin/products"
	if id := formInt(r, "id"); id != 0 {
		err = catalog.UpdateProduct(r.Context(), s.DB, adminFrom(r).ID, id, in, s.now())
		back = "/admin/products/" + itoa(id)
	} else {
		var id int64
		id, err = catalog.CreateProduct(r.Context(), s.DB, adminFrom(r).ID, in)
		if err == nil {
			back = "/admin/products/" + itoa(id)
		}
	}
	s.formResult(w, r, back, "상품을 저장했습니다", err)
}

func (s *Server) adminProductActive(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err == nil {
		err = catalog.SetProductActive(r.Context(), s.DB, adminFrom(r).ID, id, r.PostFormValue("action") != "disable", s.now())
	}
	if err == nil {
		s.cache.Invalidate()
		s.Engine.Refresh(r.Context(), s.DB, s.now())
	}
	s.formResult(w, r, "/admin/products/"+itoa(id), "저장했습니다", err)
}

func attrsFromForm(r *http.Request) map[string]catalog.RawValue {
	attrs := map[string]catalog.RawValue{}
	for key, vals := range r.PostForm {
		if strings.HasPrefix(key, "attr_") && !strings.HasPrefix(key, "attr_unit_") && len(vals) > 0 && strings.TrimSpace(vals[0]) != "" {
			code := strings.TrimPrefix(key, "attr_")
			attrs[code] = catalog.RawValue{Value: vals[0], Unit: r.PostFormValue("attr_unit_" + code)}
		}
	}
	return attrs
}

func (s *Server) adminVariantSave(w http.ResponseWriter, r *http.Request) {
	in := catalog.VariantInput{Label: r.PostFormValue("label"), Attrs: attrsFromForm(r)}
	var err error
	back := "/admin/products"
	if vid := formInt(r, "variant_id"); vid != 0 {
		err = catalog.UpdateVariant(r.Context(), s.DB, s.Units, adminFrom(r).ID, vid, in, s.now())
		if err == nil {
			s.cache.Invalidate()
			s.Engine.Refresh(r.Context(), s.DB, s.now())
		}
	} else {
		var pid int64
		if pid, err = pathID(r, "id"); err == nil {
			_, err = catalog.CreateVariant(r.Context(), s.DB, s.Units, adminFrom(r).ID, pid, in)
		}
	}
	if pid := formInt(r, "product_id"); pid != 0 {
		back = "/admin/products/" + itoa(pid)
	} else if pid, perr := pathID(r, "id"); perr == nil {
		back = "/admin/products/" + itoa(pid)
	}
	s.formResult(w, r, back, "규격을 저장했습니다", err)
}

func (s *Server) adminVariantActive(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err == nil {
		err = catalog.SetVariantActive(r.Context(), s.DB, adminFrom(r).ID, id, r.PostFormValue("action") != "disable", s.now())
	}
	if err == nil {
		s.cache.Invalidate()
		s.Engine.Refresh(r.Context(), s.DB, s.now())
	}
	s.formResult(w, r, "/admin/products/"+itoa(formInt(r, "product_id")), "저장했습니다", err)
}

func (s *Server) adminCompare(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err == nil {
		confirmed := time.Now()
		if v := strings.TrimSpace(r.PostFormValue("confirmed_on")); v != "" {
			if t, e := time.Parse("2006-01-02", v); e == nil {
				confirmed = t
			} else {
				err = core.Invalid("확인일은 YYYY-MM-DD 형식이어야 합니다")
			}
		}
		if err == nil {
			err = catalog.AddCompat(r.Context(), s.DB, adminFrom(r).ID, id, formInt(r, "other_variant_id"), r.PostFormValue("relation"), r.PostFormValue("evidence"), confirmed, s.now())
		}
	}
	if err == nil {
		s.cache.Invalidate()
		s.Engine.Refresh(r.Context(), s.DB, s.now())
	}
	s.formResult(w, r, "/admin/products/"+itoa(formInt(r, "product_id")), "호환 근거를 저장했습니다", err)
}

func (s *Server) apiSearchProducts(w http.ResponseWriter, r *http.Request) {
	f := catalog.ProductFilter{Q: strings.TrimSpace(r.URL.Query().Get("q")), CategoryID: qInt(r, "category_id"), Page: pageReq(r)}
	switch r.URL.Query().Get("active") {
	case "1":
		t := true
		f.Active = &t
	case "0":
		t := false
		f.Active = &t
	}
	res, err := catalog.SearchProducts(r.Context(), s.DB, f)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	type row struct {
		ID       int64  `json:"id"`
		Category string `json:"category"`
		Name     string `json:"name"`
		Brand    string `json:"brand"`
		Active   bool   `json:"active"`
		Variants int    `json:"variants"`
		Offers   int    `json:"offers"`
	}
	items := []row{}
	for _, p := range res.Items {
		items = append(items, row{p.ID, p.Category, p.Name, p.Brand, p.Active, p.Variants, p.Offers})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": res.Total, "page": res.Page, "per_page": res.PerPage})
}

func (s *Server) apiCreateProduct(w http.ResponseWriter, r *http.Request) {
	var in catalog.ProductInput
	if err := decodeJSON(w, r, &in); err != nil {
		s.apiFail(w, r, err)
		return
	}
	id, err := catalog.CreateProduct(r.Context(), s.DB, adminFrom(r).ID, in)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (s *Server) apiUpdateProduct(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	var in struct {
		catalog.ProductInput
		Active *bool `json:"active"`
	}
	if err == nil {
		err = decodeJSON(w, r, &in)
	}
	if err == nil {
		err = catalog.UpdateProduct(r.Context(), s.DB, adminFrom(r).ID, id, in.ProductInput, s.now())
	}
	if err == nil && in.Active != nil {
		err = catalog.SetProductActive(r.Context(), s.DB, adminFrom(r).ID, id, *in.Active, s.now())
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	s.cache.Invalidate()
	s.Engine.Refresh(r.Context(), s.DB, s.now())
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (s *Server) apiCreateVariant(w http.ResponseWriter, r *http.Request) {
	pid, err := pathID(r, "id")
	var in catalog.VariantInput
	if err == nil {
		err = decodeJSON(w, r, &in)
	}
	var id int64
	if err == nil {
		id, err = catalog.CreateVariant(r.Context(), s.DB, s.Units, adminFrom(r).ID, pid, in)
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (s *Server) apiUpdateVariant(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	var in struct {
		catalog.VariantInput
		Active *bool `json:"active"`
	}
	if err == nil {
		err = decodeJSON(w, r, &in)
	}
	if err == nil {
		err = catalog.UpdateVariant(r.Context(), s.DB, s.Units, adminFrom(r).ID, id, in.VariantInput, s.now())
	}
	if err == nil && in.Active != nil {
		err = catalog.SetVariantActive(r.Context(), s.DB, adminFrom(r).ID, id, *in.Active, s.now())
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	s.cache.Invalidate()
	s.Engine.Refresh(r.Context(), s.DB, s.now())
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (s *Server) apiListVariants(w http.ResponseWriter, r *http.Request) {
	pid, err := pathID(r, "id")
	var vs []catalog.VariantRow
	if err == nil {
		vs, err = catalog.ListVariants(r.Context(), s.DB, s.Units, pid)
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	type attr struct {
		Code string `json:"code"`
		Text string `json:"text"`
	}
	type row struct {
		ID     int64  `json:"id"`
		Label  string `json:"label"`
		Active bool   `json:"active"`
		Offers int    `json:"offers"`
		Attrs  []attr `json:"attrs"`
	}
	items := []row{}
	for _, v := range vs {
		rr := row{ID: v.ID, Label: v.Label, Active: v.Active, Offers: v.Offers, Attrs: []attr{}}
		for _, a := range v.Attrs {
			rr.Attrs = append(rr.Attrs, attr{a.Code, a.Text})
		}
		items = append(items, rr)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) apiAddCompat(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	var in struct {
		OtherVariantID int64  `json:"other_variant_id"`
		Relation       string `json:"relation"`
		Evidence       string `json:"evidence"`
		ConfirmedOn    string `json:"confirmed_on"`
	}
	if err == nil {
		err = decodeJSON(w, r, &in)
	}
	if err == nil {
		t, e := time.Parse("2006-01-02", in.ConfirmedOn)
		if e != nil {
			err = core.Invalid("confirmed_on 은 YYYY-MM-DD 형식이어야 합니다")
		} else {
			err = catalog.AddCompat(r.Context(), s.DB, adminFrom(r).ID, id, in.OtherVariantID, in.Relation, in.Evidence, t, s.now())
		}
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	s.cache.Invalidate()
	s.Engine.Refresh(r.Context(), s.DB, s.now())
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}
