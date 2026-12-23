package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"searchproxy/internal/catalog"
	"searchproxy/internal/compare"
	"searchproxy/internal/core"
	"searchproxy/internal/offer"
	"searchproxy/internal/pages"
)

type pagesListData struct {
	Pages []pages.Page
	Admin core.Admin
}

func (s *Server) adminPages(w http.ResponseWriter, r *http.Request) {
	ps, err := pages.ListPages(r.Context(), s.DB, false)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.adminRender(w, r, http.StatusOK, "admin_pages.html", "질문", pagesListData{Pages: ps, Admin: adminFrom(r)})
}

// pageForm 은 질문 편집 폼의 표시 데이터다.
type pageForm struct {
	ID         int64
	In         pages.PageInput
	Page       *pages.Page
	Categories []catalog.Category
	Calcs      []string
	Attrs      []catalog.AttrDef // 지표로 쓸 수 있는(정수형) 속성과 조건에 쓸 수 있는 속성
	CatAttrs   []catalog.CategoryAttr
	Variants   []variantOption
	Selected   map[int64]bool
	CostKinds  []costKindField
	CondRows   []catalog.Condition // 빈 줄 포함
	Units      []unitInfo
	Revisions  []pages.Revision
	Preview    *pages.View
	CheckError string
	Admin      core.Admin
}

type variantOption struct {
	ID    int64  `db:"id"`
	Label string `db:"label"`
}

func (s *Server) adminPageForm(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	d := pageForm{Admin: adminFrom(r), Calcs: compare.Names(), Selected: map[int64]bool{}, Units: unitInfos(s.Units)}
	var err error
	if d.Categories, err = catalog.ListCategories(ctx, s.DB, false); err != nil {
		s.serverError(w, r, err)
		return
	}
	if idStr := chiParam(r, "id"); idStr != "" {
		id, perr := pathID(r, "id")
		if perr != nil {
			s.errorPage(w, r, http.StatusNotFound, "질문이 없습니다")
			return
		}
		p, perr := pages.PageByID(ctx, s.DB, id)
		if perr != nil {
			s.errorPage(w, r, http.StatusNotFound, "질문이 없습니다")
			return
		}
		d.ID, d.Page = id, &p
		d.In = pages.PageInput{CategoryID: p.CategoryID, Path: p.Path, Question: p.Question, Calculator: p.Calculator, Params: p.Params, Conditions: p.Conditions,
			Selection: p.Selection, TitleTemplate: p.TitleTemplate, Description: p.Description, AdsAllowed: p.AdsAllowed}
		var vids []int64
		s.DB.SelectContext(ctx, &vids, `SELECT variant_id FROM compare_page_variants WHERE page_id = $1`, id)
		for _, v := range vids {
			d.Selected[v] = true
		}
		d.Revisions, _ = pages.Revisions(ctx, s.DB, id)
		if r.URL.Query().Get("preview") == "1" {
			in, e := pages.ParseInput(p, r.URL.Query())
			if e != nil {
				in, _ = pages.DefaultInput(p)
			}
			if v, e := s.Engine.Evaluate(ctx, s.DB, p, in, s.now()); e == nil {
				d.Preview = &v
				if _, ce := s.Engine.Check(ctx, s.DB, p, s.now()); ce != nil {
					d.CheckError = ce.Error()
				}
			} else {
				d.CheckError = e.Error()
			}
		}
	} else {
		d.In = pages.PageInput{AdsAllowed: true, Selection: pages.SelectExplicit, Calculator: "min_requirement"}
		d.In.CategoryID = qInt(r, "category_id")
	}
	if d.In.CategoryID != 0 {
		d.CatAttrs, _ = catalog.CategoryAttrs(ctx, s.DB, d.In.CategoryID)
		s.DB.SelectContext(ctx, &d.Variants, `SELECT v.id, p.name || ' ' || v.label AS label FROM variants v JOIN products p ON p.id = v.product_id
			WHERE p.category_id = $1 AND v.active ORDER BY p.name, v.id`, d.In.CategoryID)
	}
	d.Attrs, _ = catalog.ListAttrDefs(ctx, s.DB)
	kinds := make([]string, 0, len(compare.CostLabel))
	for k := range compare.CostLabel {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	for _, k := range kinds {
		d.CostKinds = append(d.CostKinds, costKindField{k, compare.CostLabel[k]})
	}
	d.CondRows = append(d.CondRows, d.In.Conditions...)
	for len(d.CondRows) < 4 {
		d.CondRows = append(d.CondRows, catalog.Condition{})
	}
	title := "질문 만들기"
	if d.Page != nil {
		title = "질문 " + d.Page.Path
	}
	s.adminRender(w, r, http.StatusOK, "admin_page_form.html", title, d)
}

func formSpec(r *http.Request, prefix string) *pages.InputSpec {
	param := strings.TrimSpace(r.PostFormValue(prefix + "_param"))
	if param == "" {
		return nil
	}
	spec := &pages.InputSpec{Param: param, Label: r.PostFormValue(prefix + "_label"), Unit: r.PostFormValue(prefix + "_unit"),
		Default: formInt(r, prefix+"_default"), Min: formInt(r, prefix+"_min"), Max: formInt(r, prefix+"_max")}
	for _, p := range strings.Split(r.PostFormValue(prefix+"_presets"), ",") {
		if n, err := strconv.ParseInt(strings.TrimSpace(p), 10, 64); err == nil {
			spec.Presets = append(spec.Presets, n)
		}
	}
	return spec
}

// pageInputFromForm 은 질문 편집 폼을 PageInput 으로 바꾼다. 검증은 pages.Engine 이 한다.
func pageInputFromForm(r *http.Request) pages.PageInput {
	in := pages.PageInput{CategoryID: formInt(r, "category_id"), Path: strings.TrimSpace(r.PostFormValue("path")), Question: r.PostFormValue("question"),
		Calculator: r.PostFormValue("calculator"), Selection: r.PostFormValue("selection"), TitleTemplate: r.PostFormValue("title_template"),
		Description: r.PostFormValue("description"), AdsAllowed: formBool(r, "ads_allowed")}
	pr := pages.Params{Target: formSpec(r, "target"), Cap: formSpec(r, "cap"), Budget: formSpec(r, "budget"),
		Metric: r.PostForm["metric"], MetricUnit: r.PostFormValue("metric_unit"), CostKinds: r.PostForm["cost_kinds"],
		MaxSellers: int(formInt(r, "max_sellers")), Quantity: formInt(r, "quantity")}
	for _, k := range strings.Split(r.PostFormValue("cost_kinds_extra"), ",") {
		if k = strings.TrimSpace(k); k != "" {
			pr.CostKinds = append(pr.CostKinds, k)
		}
	}
	if param := strings.TrimSpace(r.PostFormValue("region_param")); param != "" {
		rg := &pages.RegionSpec{Param: param, Label: r.PostFormValue("region_label"), Default: r.PostFormValue("region_default")}
		for _, o := range strings.Split(r.PostFormValue("region_options"), ",") {
			if o = strings.TrimSpace(o); o != "" {
				rg.Options = append(rg.Options, o)
			}
		}
		pr.Region = rg
	}
	if rel := strings.TrimSpace(r.PostFormValue("compat_relation")); rel != "" {
		pr.Compat = &offer.Compat{Relation: rel, Attr: r.PostFormValue("compat_attr"), Value: r.PostFormValue("compat_value")}
	}
	in.Params = pr
	for i := 0; i < 8; i++ {
		attr := strings.TrimSpace(r.PostFormValue("cond_attr_" + strconv.Itoa(i)))
		if attr == "" {
			continue
		}
		in.Conditions = append(in.Conditions, catalog.Condition{Attr: attr, Op: r.PostFormValue("cond_op_" + strconv.Itoa(i)),
			Value: strings.TrimSpace(r.PostFormValue("cond_value_" + strconv.Itoa(i))), Unit: r.PostFormValue("cond_unit_" + strconv.Itoa(i))})
	}
	for _, v := range r.PostForm["variant_ids"] {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			in.VariantIDs = append(in.VariantIDs, n)
		}
	}
	return in
}

func (s *Server) adminPageSave(w http.ResponseWriter, r *http.Request) {
	in := pageInputFromForm(r)
	var err error
	var id int64
	back := "/admin/pages"
	if id = formInt(r, "id"); id != 0 {
		err = s.Engine.Update(r.Context(), s.DB, adminFrom(r).ID, id, in, s.now())
		back = "/admin/pages/" + itoa(id)
	} else {
		id, err = s.Engine.Create(r.Context(), s.DB, adminFrom(r).ID, in, s.now())
		if err == nil {
			back = "/admin/pages/" + itoa(id)
		} else {
			back = "/admin/pages/new?category_id=" + itoa(in.CategoryID)
		}
	}
	if err == nil {
		s.cache.Invalidate()
		s.Engine.Refresh(r.Context(), s.DB, s.now())
	}
	s.formResult(w, r, back, "질문을 저장했습니다", err)
}

func (s *Server) adminPagePublish(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err == nil {
		err = s.Engine.SetPublished(r.Context(), s.DB, adminFrom(r).ID, id, r.PostFormValue("action") != "unpublish", s.now())
	}
	if err == nil {
		s.cache.Invalidate()
	}
	back := "/admin/pages"
	if r.PostFormValue("back") == "edit" {
		back = "/admin/pages/" + itoa(id)
	}
	s.formResult(w, r, back, "저장했습니다", err)
}

func (s *Server) adminPageClone(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	var nid int64
	if err == nil {
		nid, err = s.Engine.Clone(r.Context(), s.DB, adminFrom(r).ID, id, strings.TrimSpace(r.PostFormValue("path")), s.now())
	}
	back := "/admin/pages/" + itoa(id)
	if err == nil {
		back = "/admin/pages/" + itoa(nid)
	}
	s.formResult(w, r, back, "복제했습니다(비공개)", err)
}

// --- JSON ----------------------------------------------------------------

func (s *Server) apiListPages(w http.ResponseWriter, r *http.Request) {
	ps, err := pages.ListPages(r.Context(), s.DB, false)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	type row struct {
		ID         int64  `json:"id"`
		Path       string `json:"path"`
		Question   string `json:"question"`
		Calculator string `json:"calculator"`
		Published  bool   `json:"published"`
		Version    int    `json:"version"`
	}
	items := []row{}
	for _, p := range ps {
		items = append(items, row{p.ID, p.Path, p.Question, p.Calculator, p.Published, p.Version})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "calculators": compare.Names()})
}

func (s *Server) apiGetPage(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	var p pages.Page
	if err == nil {
		p, err = pages.PageByID(r.Context(), s.DB, id)
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	var vids []int64
	s.DB.SelectContext(r.Context(), &vids, `SELECT variant_id FROM compare_page_variants WHERE page_id = $1 ORDER BY variant_id`, id)
	writeJSON(w, http.StatusOK, map[string]any{"id": p.ID, "published": p.Published, "version": p.Version, "page": pages.PageInput{
		CategoryID: p.CategoryID, Path: p.Path, Question: p.Question, Calculator: p.Calculator, Params: p.Params, Conditions: p.Conditions,
		Selection: p.Selection, TitleTemplate: p.TitleTemplate, Description: p.Description, AdsAllowed: p.AdsAllowed, VariantIDs: vids}})
}

func (s *Server) apiCreatePage(w http.ResponseWriter, r *http.Request) {
	var in pages.PageInput
	if err := decodeJSON(w, r, &in); err != nil {
		s.apiFail(w, r, err)
		return
	}
	id, err := s.Engine.Create(r.Context(), s.DB, adminFrom(r).ID, in, s.now())
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (s *Server) apiUpdatePage(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	var in pages.PageInput
	if err == nil {
		err = decodeJSON(w, r, &in)
	}
	if err == nil {
		err = s.Engine.Update(r.Context(), s.DB, adminFrom(r).ID, id, in, s.now())
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	s.cache.Invalidate()
	s.Engine.Refresh(r.Context(), s.DB, s.now())
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (s *Server) apiClonePage(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	var in struct {
		Path string `json:"path"`
	}
	if err == nil {
		err = decodeJSON(w, r, &in)
	}
	var nid int64
	if err == nil {
		nid, err = s.Engine.Clone(r.Context(), s.DB, adminFrom(r).ID, id, in.Path, s.now())
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": nid})
}

func (s *Server) apiPublish(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	var in struct {
		Publish *bool `json:"publish"`
	}
	if err == nil {
		// 본문이 비어 있으면 공개로 본다(이전 API 와 같은 동작).
		if r.ContentLength != 0 {
			err = decodeJSON(w, r, &in)
		}
	}
	publish := in.Publish == nil || *in.Publish
	if err == nil {
		err = s.Engine.SetPublished(r.Context(), s.DB, adminFrom(r).ID, id, publish, s.now())
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	s.cache.Invalidate()
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "published": publish})
}

func (s *Server) apiPreviewPage(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	var p pages.Page
	if err == nil {
		p, err = pages.PageByID(r.Context(), s.DB, id)
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	in, perr := pages.ParseInput(p, r.URL.Query())
	if perr != nil {
		s.apiFail(w, r, core.Invalid("%v", perr))
		return
	}
	v, err := s.Engine.Evaluate(r.Context(), s.DB, p, in, s.now())
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	out := map[string]any{"preview": s.buildAPI(p, v)}
	if _, cerr := s.Engine.Check(r.Context(), s.DB, p, s.now()); cerr != nil {
		out["publish_check"] = cerr.Error()
	} else {
		out["publish_check"] = "ok"
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) apiPageRevisions(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	var rs []pages.Revision
	if err == nil {
		rs, err = pages.Revisions(r.Context(), s.DB, id)
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	type row struct {
		ID        int64           `json:"id"`
		Action    string          `json:"action"`
		CreatedAt string          `json:"created_at"`
		Snapshot  json.RawMessage `json:"snapshot"`
	}
	items := []row{}
	for _, x := range rs {
		items = append(items, row{x.ID, x.Action, x.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"), x.Snapshot})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

var _ = url.Values{}
