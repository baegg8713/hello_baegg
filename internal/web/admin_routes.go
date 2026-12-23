package web

import (
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"searchproxy/internal/core"
)

// adminRoutes 는 운영자 화면과 /api/admin 경로를 등록한다. 읽기는 로그인만, 쓰기는 쓰기 권한과 CSRF 토큰이 필요하다.
func (s *Server) adminRoutes(r chi.Router) {
	r.Get("/admin/login", s.loginForm)
	r.Post("/admin/login", s.loginSubmit)
	r.Group(func(r chi.Router) {
		r.Use(s.requireAdmin)
		r.Post("/admin/logout", s.logout)
		r.Get("/admin", s.adminDashboard)
		r.Get("/admin/queue", s.adminQueue)
		r.Get("/admin/report", s.adminReport)
		r.Get("/admin/audit", s.adminAudit)
		r.Get("/admin/dashboard", s.adminMetrics)
		r.Get("/admin/dashboard.csv", s.adminMetricsCSV)
		r.Get("/admin/affiliate", s.adminAffiliate)
		r.Get("/admin/experiments", s.adminExperiments)
		r.Get("/admin/aitest", s.adminAITest)
		r.Get("/admin/feeds", s.adminFeeds)
		r.Get("/admin/feeds/review", s.adminFeedReview)
		r.Get("/api/admin/feeds/sources", s.apiFeedSources)
		r.Get("/api/admin/feeds/batches", s.apiFeedBatches)
		r.Get("/api/admin/feeds/review", s.apiFeedReview)
		r.Get("/api/admin/metrics", s.apiMetrics)
		r.Get("/api/admin/aitest/metrics", s.apiAIMetrics)
		r.Get("/api/admin/experiments/{id}/result", s.apiExperimentResult)
		r.Get("/admin/offers", s.adminOffers)
		r.Get("/admin/offers/new", s.adminOfferNew)
		r.Get("/admin/offers/{id}", s.adminOffer)
		r.Get("/admin/sources", s.adminSources)
		r.Get("/admin/shipping", s.adminShipping)
		r.Get("/admin/sellers", s.adminSellers)
		r.Get("/admin/categories", s.adminCategories)
		r.Get("/admin/products", s.adminProducts)
		r.Get("/admin/products/{id}", s.adminProduct)
		r.Get("/admin/pages", s.adminPages)
		r.Get("/admin/pages/new", s.adminPageForm)
		r.Get("/admin/pages/{id}", s.adminPageForm)

		r.Get("/api/admin/offers", s.apiListOffers)
		r.Get("/api/admin/sources", s.apiListSources)
		r.Get("/api/admin/shipping-policies", s.apiListPolicies)
		r.Get("/api/admin/shipping-policies/{id}/history", s.apiPolicyHistory)
		r.Get("/api/admin/sellers", s.apiListSellers)
		r.Get("/api/admin/categories", s.apiListCategories)
		r.Get("/api/admin/categories/{id}/attributes", s.apiCategoryAttrs)
		r.Get("/api/admin/attributes", s.apiListAttrs)
		r.Get("/api/admin/products", s.apiSearchProducts)
		r.Get("/api/admin/products/{id}/variants", s.apiListVariants)
		r.Get("/api/admin/pages", s.apiListPages)
		r.Get("/api/admin/pages/{id}", s.apiGetPage)
		r.Get("/api/admin/pages/{id}/preview", s.apiPreviewPage)
		r.Get("/api/admin/pages/{id}/revisions", s.apiPageRevisions)
		r.Get("/api/admin/audit", s.apiAudit)

		r.Group(func(r chi.Router) {
			r.Use(s.requireWrite)
			r.Post("/admin/offers", s.adminOfferCreateForm)
			r.Post("/admin/offers/{id}/verify", s.adminVerifyForm)
			r.Post("/admin/offers/{id}/costs", s.adminCostForm)
			r.Post("/admin/reports/{id}/resolve", s.adminResolveReport)
			r.Post("/admin/sources", s.adminSourceSave)
			r.Post("/admin/sources/{id}/revoke", s.adminSourceRevoke)
			r.Post("/admin/shipping", s.adminShippingCreate)
			r.Post("/admin/shipping/{id}/version", s.adminShippingVersion)
			r.Post("/admin/shipping/{id}/active", s.adminShippingActive)
			r.Post("/admin/sellers", s.adminSellerSave)
			r.Post("/admin/sellers/{id}/active", s.adminSellerActive)
			r.Post("/admin/categories", s.adminCategorySave)
			r.Post("/admin/categories/{id}/active", s.adminCategoryActive)
			r.Post("/admin/categories/{id}/attrs", s.adminCategoryAttrs)
			r.Post("/admin/attributes", s.adminAttrSave)
			r.Post("/admin/products", s.adminProductSave)
			r.Post("/admin/products/{id}/active", s.adminProductActive)
			r.Post("/admin/products/{id}/variants", s.adminVariantSave)
			r.Post("/admin/variants/{id}/active", s.adminVariantActive)
			r.Post("/admin/variants/{id}/compat", s.adminCompare)
			r.Post("/admin/variants", s.adminVariantSave)
			r.Post("/admin/pages", s.adminPageSave)
			r.Post("/admin/pages/{id}/publish", s.adminPagePublish)
			r.Post("/admin/pages/{id}/clone", s.adminPageClone)

			r.Post("/admin/feeds/sources", s.adminFeedSourceSave)
			r.Post("/admin/feeds/sources/{id}/active", s.adminFeedSourceActive)
			r.Post("/admin/feeds/sources/{id}/upload", s.adminFeedUpload)
			r.Post("/admin/feeds/review/{id}/resolve", s.adminFeedResolve)
			r.Post("/api/admin/feeds/sources", s.apiFeedSourceCreate)
			r.Post("/api/admin/feeds/sources/{id}/batches", s.apiFeedBatch)
			r.Post("/api/admin/feeds/sources/{id}/csv", s.apiFeedCSV)
			r.Post("/api/admin/feeds/review/{id}/resolve", s.apiFeedResolve)
			r.Post("/admin/revenue", s.adminRevenueAdd)
			r.Post("/admin/affiliate/partners", s.adminPartnerSave)
			r.Post("/admin/affiliate/partners/{id}/status", s.adminPartnerStatus)
			r.Post("/admin/affiliate/links", s.adminLinkSave)
			r.Post("/admin/affiliate/links/{id}/active", s.adminLinkActive)
			r.Post("/admin/affiliate/import", s.adminAffiliateImport)
			r.Post("/admin/experiments", s.adminExperimentSave)
			r.Post("/admin/experiments/{id}/state", s.adminExperimentState)
			r.Post("/admin/aitest/questions", s.adminAIQuestion)
			r.Post("/admin/aitest/runs", s.adminAIRun)
			r.Post("/admin/aitest/import", s.adminAIImport)

			r.Post("/api/admin/revenue", s.apiRevenueAdd)
			r.Post("/api/admin/affiliate/partners", s.apiPartnerSave)
			r.Put("/api/admin/affiliate/partners/{id}", s.apiPartnerSave)
			r.Post("/api/admin/affiliate/partners/{id}/status", s.apiPartnerStatus)
			r.Post("/api/admin/affiliate/links", s.apiLinkCreate)
			r.Post("/api/admin/affiliate/links/{id}/active", s.apiLinkActive)
			r.Post("/api/admin/affiliate/import", s.apiAffiliateImport)
			r.Post("/api/admin/experiments", s.apiExperimentCreate)
			r.Post("/api/admin/experiments/{id}/state", s.apiExperimentState)
			r.Post("/api/admin/aitest/questions", s.apiAIQuestion)
			r.Post("/api/admin/aitest/runs", s.apiAIRun)
			r.Post("/api/admin/aitest/import", s.apiAIImport)
			r.Post("/api/admin/offers", s.apiCreateOffer)
			r.Post("/api/admin/offers/{id}/verify", s.apiVerify)
			r.Post("/api/admin/offers/{id}/costs", s.apiSetCost)
			r.Delete("/api/admin/offers/{id}/costs", s.apiRemoveCost)
			r.Post("/api/admin/sources", s.apiSaveSource)
			r.Put("/api/admin/sources/{id}", s.apiSaveSource)
			r.Post("/api/admin/sources/{id}/revoke", s.apiRevokeSource)
			r.Post("/api/admin/shipping-policies", s.apiCreatePolicy)
			r.Post("/api/admin/shipping-policies/{id}/versions", s.apiNewPolicyVersion)
			r.Post("/api/admin/shipping-policies/{id}/active", s.apiPolicyActive)
			r.Post("/api/admin/sellers", s.apiCreateSeller)
			r.Put("/api/admin/sellers/{id}", s.apiUpdateSeller)
			r.Post("/api/admin/categories", s.apiCreateCategory)
			r.Put("/api/admin/categories/{id}", s.apiUpdateCategory)
			r.Put("/api/admin/categories/{id}/attributes", s.apiSetCategoryAttrs)
			r.Post("/api/admin/attributes", s.apiSaveAttr)
			r.Put("/api/admin/attributes/{id}", s.apiSaveAttr)
			r.Post("/api/admin/products", s.apiCreateProduct)
			r.Put("/api/admin/products/{id}", s.apiUpdateProduct)
			r.Post("/api/admin/products/{id}/variants", s.apiCreateVariant)
			r.Put("/api/admin/variants/{id}", s.apiUpdateVariant)
			r.Post("/api/admin/variants/{id}/compat", s.apiAddCompat)
			r.Post("/api/admin/pages", s.apiCreatePage)
			r.Put("/api/admin/pages/{id}", s.apiUpdatePage)
			r.Post("/api/admin/pages/{id}/clone", s.apiClonePage)
			r.Post("/api/admin/pages/{id}/publish", s.apiPublish)
		})
	})
}

// --- 대시보드·변경 이력 -------------------------------------------------------

type dashboardData struct {
	Alerts []alert
	Pages  []pagesRow
	Counts map[string]int
	Admin  core.Admin
}

type pagesRow struct {
	ID        int64
	Path      string
	Question  string
	Published bool
	Version   int
}

func (s *Server) adminDashboard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	d := dashboardData{Admin: adminFrom(r), Counts: map[string]int{}}
	var err error
	if d.Alerts, err = s.alerts(ctx); err == nil {
		err = s.pagesSummary(r, &d)
	}
	if err == nil {
		for k, q := range map[string]string{
			"products":  `SELECT count(*) FROM products WHERE active`,
			"offers":    `SELECT count(*) FROM offers`,
			"sold_out":  `SELECT count(*) FROM offers WHERE status = 'sold_out'`,
			"suspended": `SELECT count(*) FROM offers WHERE status = 'suspended'`,
		} {
			var n int
			if err = s.DB.GetContext(ctx, &n, q); err != nil {
				break
			}
			d.Counts[k] = n
		}
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.adminRender(w, r, http.StatusOK, "admin_dashboard.html", "운영자 화면", d)
}

type auditData struct {
	Result core.Paged[core.AuditEntry]
	Entity string
	Action string
	ID     int64
	Query  string
	Admin  core.Admin
}

func (s *Server) adminAudit(w http.ResponseWriter, r *http.Request) {
	f := core.AuditFilter{Entity: r.URL.Query().Get("entity"), EntityID: qInt(r, "id"), Action: r.URL.Query().Get("action"), Page: pageReq(r)}
	res, err := core.SearchAudit(r.Context(), s.DB, f)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	v := r.URL.Query()
	v.Del("page")
	v.Del("msg")
	s.adminRender(w, r, http.StatusOK, "admin_audit.html", "변경 이력", auditData{Result: res, Entity: f.Entity, Action: f.Action, ID: f.EntityID, Query: v.Encode(), Admin: adminFrom(r)})
}

func (s *Server) apiAudit(w http.ResponseWriter, r *http.Request) {
	f := core.AuditFilter{Entity: r.URL.Query().Get("entity"), EntityID: qInt(r, "id"), Action: r.URL.Query().Get("action"), Page: pageReq(r)}
	res, err := core.SearchAudit(r.Context(), s.DB, f)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	type row struct {
		ID        int64  `json:"id"`
		Admin     string `json:"admin"`
		Action    string `json:"action"`
		Entity    string `json:"entity"`
		EntityID  int64  `json:"entity_id"`
		Before    any    `json:"before"`
		After     any    `json:"after"`
		CreatedAt string `json:"created_at"`
	}
	items := []row{}
	for _, e := range res.Items {
		items = append(items, row{e.ID, e.Admin.String, e.Action, e.Entity, e.EntityID.Int64, rawOrNil(e.Before), rawOrNil(e.After), e.CreatedAt.UTC().Format("2006-01-02T15:04:05Z")})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": res.Total, "page": res.Page, "per_page": res.PerPage})
}

var _ = strconv.Itoa
