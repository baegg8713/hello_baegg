package web

import (
	"encoding/csv"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"searchproxy/internal/catalog"
	"searchproxy/internal/core"
	"searchproxy/internal/growth"
	"searchproxy/internal/offer"
)

// --- 운영 지표(TASK-35) --------------------------------------------------------

type metricsData struct {
	D        growth.Dashboard
	From, To string
	Alerts   []alert
	Pages    []pageCand
	Admin    core.Admin
}

type pageCand struct {
	Path     string
	Question string
	Eligible int
	Ranked   int
}

// period 는 from/to(YYYY-MM-DD, KST) 쿼리를 [from, to) 시각으로 바꾼다. 기본은 최근 7일, 최대 366일.
func (s *Server) period(r *http.Request) (from, to time.Time, err error) {
	now := s.now().In(KST)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, KST)
	to = today.AddDate(0, 0, 1)
	from = today.AddDate(0, 0, -6)
	if v := r.URL.Query().Get("from"); v != "" {
		if from, err = time.ParseInLocation("2006-01-02", v, KST); err != nil {
			return from, to, core.Invalid("from 은 YYYY-MM-DD 형식이어야 합니다")
		}
	}
	if v := r.URL.Query().Get("to"); v != "" {
		t, e := time.ParseInLocation("2006-01-02", v, KST)
		if e != nil {
			return from, to, core.Invalid("to 는 YYYY-MM-DD 형식이어야 합니다")
		}
		to = t.AddDate(0, 0, 1) // 마지막 날 포함
	}
	if !to.After(from) || to.Sub(from) > 366*24*time.Hour {
		return from, to, core.Invalid("기간은 1일 이상 366일 이하여야 합니다")
	}
	return from, to, nil
}

func (s *Server) buildMetrics(r *http.Request) (metricsData, error) {
	from, to, err := s.period(r)
	if err != nil {
		return metricsData{}, err
	}
	d, err := growth.BuildDashboard(r.Context(), s.DB, from, to, s.now(), s.Cfg.HourlyCostWon, s.Cfg.ServerCostWon)
	if err != nil {
		return metricsData{}, err
	}
	m := metricsData{D: d, From: from.In(KST).Format("2006-01-02"), To: to.AddDate(0, 0, -1).In(KST).Format("2006-01-02"), Admin: adminFrom(r)}
	if m.Alerts, err = s.alerts(r.Context()); err != nil {
		return m, err
	}
	// 질문별 유효 후보 수(기본 조건)
	ps, err := s.publishedPages(r)
	if err != nil {
		return m, err
	}
	m.Pages = ps
	return m, nil
}

func (s *Server) adminMetrics(w http.ResponseWriter, r *http.Request) {
	m, err := s.buildMetrics(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.adminRender(w, r, http.StatusOK, "admin_metrics.html", "운영 지표", m)
}

func (s *Server) adminMetricsCSV(w http.ResponseWriter, r *http.Request) {
	m, err := s.buildMetrics(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	rows, err := m.D.CSV(r.URL.Query().Get("section"))
	if err != nil {
		s.serverError(w, r, core.Invalid("%v", err))
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+r.URL.Query().Get("section")+`-`+m.From+`_`+m.To+`.csv"`)
	io.WriteString(w, "\ufeff") // 엑셀에서 한글이 깨지지 않게 BOM
	cw := csv.NewWriter(w)
	cw.WriteAll(rows)
	cw.Flush()
}

func (s *Server) apiMetrics(w http.ResponseWriter, r *http.Request) {
	m, err := s.buildMetrics(r)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"from": m.From, "to": m.To, "product": m.D.Product, "service": m.D.Service, "revenue": m.D.Revenue, "pages": m.Pages})
}

// --- 수익 항목 ----------------------------------------------------------------

func (s *Server) adminRevenueAdd(w http.ResponseWriter, r *http.Request) {
	ps, e1 := time.Parse("2006-01-02", r.PostFormValue("period_start"))
	pe, e2 := time.Parse("2006-01-02", r.PostFormValue("period_end"))
	amount, _ := strconv.ParseInt(strings.ReplaceAll(r.PostFormValue("amount"), ",", ""), 10, 64)
	in := growth.RevenueEntryInput{PeriodStart: ps, PeriodEnd: pe, Source: r.PostFormValue("source"), ExperimentGroup: r.PostFormValue("experiment_group"),
		Amount: amount, Status: r.PostFormValue("status"), Note: r.PostFormValue("note")}
	if c := formInt(r, "category_id"); c != 0 {
		in.CategoryID = &c
	}
	var err error
	if e1 != nil || e2 != nil {
		err = core.Invalid("기간은 YYYY-MM-DD 형식이어야 합니다")
	} else {
		_, err = growth.AddRevenueEntry(r.Context(), s.DB, adminFrom(r).ID, in)
	}
	s.formResult(w, r, "/admin/dashboard", "수익 항목을 저장했습니다", err)
}

func (s *Server) apiRevenueAdd(w http.ResponseWriter, r *http.Request) {
	var in growth.RevenueEntryInput
	if err := decodeJSON(w, r, &in); err != nil {
		s.apiFail(w, r, err)
		return
	}
	id, err := growth.AddRevenueEntry(r.Context(), s.DB, adminFrom(r).ID, in)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

// --- 제휴(TASK-36) -------------------------------------------------------------

type affiliateData struct {
	Partners   []growth.Partner
	Links      []growth.Link
	Importers  []string
	Active     bool
	Admin      core.Admin
	LastImport *growth.ImportResult
}

func (s *Server) adminAffiliate(w http.ResponseWriter, r *http.Request) {
	ps, err := growth.ListPartners(r.Context(), s.DB)
	var ls []growth.Link
	if err == nil {
		ls, err = growth.ListLinks(r.Context(), s.DB, qInt(r, "offer_id"))
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.adminRender(w, r, http.StatusOK, "admin_affiliate.html", "제휴", affiliateData{Partners: ps, Links: ls, Importers: growth.ImporterNames(), Active: s.Cfg.AffiliateActive, Admin: adminFrom(r)})
}

func splitList(v string) []string {
	var out []string
	for _, p := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == '\n' || r == ' ' }) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (s *Server) adminPartnerSave(w http.ResponseWriter, r *http.Request) {
	in := growth.PartnerInput{Code: strings.TrimSpace(r.PostFormValue("code")), Name: r.PostFormValue("name"), ClickParam: r.PostFormValue("click_param"),
		AllowedHosts: splitList(r.PostFormValue("allowed_hosts")), ImportFormat: r.PostFormValue("import_format"), Notes: r.PostFormValue("notes")}
	_, err := growth.SavePartner(r.Context(), s.DB, adminFrom(r).ID, formInt(r, "id"), in)
	s.formResult(w, r, "/admin/affiliate", "제휴사를 저장했습니다", err)
}

func (s *Server) adminPartnerStatus(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err == nil {
		err = growth.SetPartnerStatus(r.Context(), s.DB, adminFrom(r).ID, id, r.PostFormValue("status"), s.now())
	}
	s.formResult(w, r, "/admin/affiliate", "제휴사 상태를 바꿨습니다", err)
}

func (s *Server) adminLinkSave(w http.ResponseWriter, r *http.Request) {
	in := growth.LinkInput{PartnerID: formInt(r, "partner_id"), OfferID: formInt(r, "offer_id"), URL: strings.TrimSpace(r.PostFormValue("url"))}
	_, err := growth.CreateLink(r.Context(), s.DB, adminFrom(r).ID, in, s.now())
	s.formResult(w, r, "/admin/affiliate", "제휴 링크를 등록했습니다", err)
}

func (s *Server) adminLinkActive(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err == nil {
		err = growth.SetLinkActive(r.Context(), s.DB, adminFrom(r).ID, id, r.PostFormValue("action") != "disable")
	}
	s.formResult(w, r, "/admin/affiliate", "저장했습니다", err)
}

// adminAffiliateImport 는 정산 CSV 를 업로드받아 반영한다(멀티파트).
func (s *Server) adminAffiliateImport(w http.ResponseWriter, r *http.Request) {
	f, hdr, err := r.FormFile("file")
	if err != nil {
		s.formResult(w, r, "/admin/affiliate", "", core.Invalid("정산 파일을 선택하세요"))
		return
	}
	defer f.Close()
	res, err := growth.ImportConversions(r.Context(), s.DB, adminFrom(r).ID, formInt(r, "partner_id"), hdr.Filename, f, s.now())
	if err == nil {
		s.formResult(w, r, "/admin/affiliate", "가져왔습니다: 신규 "+strconv.Itoa(res.Inserted)+" · 갱신 "+strconv.Itoa(res.Updated)+" · 변경 없음(중복) "+strconv.Itoa(res.Unchanged)+" · 거부 "+strconv.Itoa(res.Rejected), nil)
		return
	}
	s.formResult(w, r, "/admin/affiliate", "", err)
}

func (s *Server) apiPartnerSave(w http.ResponseWriter, r *http.Request) {
	var in growth.PartnerInput
	if err := decodeJSON(w, r, &in); err != nil {
		s.apiFail(w, r, err)
		return
	}
	var id int64
	if chiParam(r, "id") != "" {
		var err error
		if id, err = pathID(r, "id"); err != nil {
			s.apiFail(w, r, err)
			return
		}
	}
	id, err := growth.SavePartner(r.Context(), s.DB, adminFrom(r).ID, id, in)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
}

func (s *Server) apiPartnerStatus(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	var in struct {
		Status string `json:"status"`
	}
	if err == nil {
		err = decodeJSON(w, r, &in)
	}
	if err == nil {
		err = growth.SetPartnerStatus(r.Context(), s.DB, adminFrom(r).ID, id, in.Status, s.now())
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (s *Server) apiLinkCreate(w http.ResponseWriter, r *http.Request) {
	var in growth.LinkInput
	if err := decodeJSON(w, r, &in); err != nil {
		s.apiFail(w, r, err)
		return
	}
	id, err := growth.CreateLink(r.Context(), s.DB, adminFrom(r).ID, in, s.now())
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (s *Server) apiLinkActive(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	var in struct {
		Active bool `json:"active"`
	}
	if err == nil {
		err = decodeJSON(w, r, &in)
	}
	if err == nil {
		err = growth.SetLinkActive(r.Context(), s.DB, adminFrom(r).ID, id, in.Active)
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

// apiAffiliateImport 는 본문이 CSV(text/csv)인 정산 가져오기다. 제휴사는 쿼리 partner_id 로 지정한다.
func (s *Server) apiAffiliateImport(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 5<<20)
	res, err := growth.ImportConversions(r.Context(), s.DB, adminFrom(r).ID, qInt(r, "partner_id"), r.URL.Query().Get("filename"), r.Body, s.now())
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// --- 실험(TASK-39) ---------------------------------------------------------------

type experimentsData struct {
	Experiments []growth.Experiment
	Categories  []catalog.Category
	Result      *growth.ExperimentResult
	AdsActive   bool
	Admin       core.Admin
}

func (s *Server) adminExperiments(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	es, err := growth.ListExperiments(ctx, s.DB)
	d := experimentsData{Experiments: es, AdsActive: s.Cfg.AdsActive, Admin: adminFrom(r)}
	if err == nil {
		d.Categories, err = catalog.ListCategories(ctx, s.DB, false)
	}
	if err == nil {
		if id := qInt(r, "id"); id != 0 {
			var res growth.ExperimentResult
			if res, err = growth.AnalyzeExperiment(ctx, s.DB, id, s.now()); err == nil {
				d.Result = &res
			}
		}
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.adminRender(w, r, http.StatusOK, "admin_experiments.html", "광고 실험", d)
}

func (s *Server) adminExperimentSave(w http.ResponseWriter, r *http.Request) {
	st, e1 := time.ParseInLocation("2006-01-02T15:04", r.PostFormValue("starts_at"), KST)
	in := growth.ExperimentInput{Name: r.PostFormValue("name"), StartsAt: st, MinSample: int(formInt(r, "min_sample")), PagePaths: splitList(r.PostFormValue("page_paths"))}
	if v := r.PostFormValue("ends_at"); v != "" {
		t, e := time.ParseInLocation("2006-01-02T15:04", v, KST)
		if e != nil {
			e1 = e
		}
		in.EndsAt = &t
	}
	for _, c := range r.PostForm["category_ids"] {
		if n, err := strconv.ParseInt(c, 10, 64); err == nil {
			in.CategoryIDs = append(in.CategoryIDs, n)
		}
	}
	var err error
	if e1 != nil {
		err = core.Invalid("시각은 YYYY-MM-DDTHH:MM 형식이어야 합니다")
	} else {
		_, err = growth.CreateExperiment(r.Context(), s.DB, adminFrom(r).ID, in)
	}
	s.formResult(w, r, "/admin/experiments", "실험을 만들었습니다(초안)", err)
}

func (s *Server) adminExperimentState(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err == nil {
		if r.PostFormValue("action") == "stop" {
			err = growth.StopExperiment(r.Context(), s.DB, adminFrom(r).ID, id)
		} else {
			err = growth.StartExperiment(r.Context(), s.DB, adminFrom(r).ID, id, s.Cfg.AdsActive)
		}
	}
	if err == nil {
		s.cache.Invalidate()
	}
	s.formResult(w, r, "/admin/experiments?id="+itoa(id), "저장했습니다", err)
}

func (s *Server) apiExperimentCreate(w http.ResponseWriter, r *http.Request) {
	var in growth.ExperimentInput
	if err := decodeJSON(w, r, &in); err != nil {
		s.apiFail(w, r, err)
		return
	}
	id, err := growth.CreateExperiment(r.Context(), s.DB, adminFrom(r).ID, in)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (s *Server) apiExperimentState(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	var in struct {
		Action string `json:"action"`
	}
	if err == nil {
		err = decodeJSON(w, r, &in)
	}
	if err == nil {
		if in.Action == "stop" {
			err = growth.StopExperiment(r.Context(), s.DB, adminFrom(r).ID, id)
		} else {
			err = growth.StartExperiment(r.Context(), s.DB, adminFrom(r).ID, id, s.Cfg.AdsActive)
		}
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	s.cache.Invalidate()
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (s *Server) apiExperimentResult(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	var res growth.ExperimentResult
	if err == nil {
		res, err = growth.AnalyzeExperiment(r.Context(), s.DB, id, s.now())
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"hold": res.Hold, "verdict": res.Verdict, "groups": res.Groups,
		"unattributed_orders": res.UnattributedOrders, "unattributed_ad_won": res.UnattributedAdWon, "min_sample": res.Experiment.MinSample})
}

// --- AI 노출 시험(TASK-38) -----------------------------------------------------------

type aitestData struct {
	Questions  []growth.AIQuestion
	Categories []catalog.Category
	Metrics    growth.AIMetrics
	From, To   string
	Admin      core.Admin
}

func (s *Server) adminAITest(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	from, to, err := s.period(r)
	if err != nil {
		// 시험은 기간을 길게 보므로 기본 90일
		to = s.now().AddDate(0, 0, 1)
		from = to.AddDate(0, 0, -91)
		if r.URL.Query().Get("from") != "" || r.URL.Query().Get("to") != "" {
			s.serverError(w, r, err)
			return
		}
	} else if r.URL.Query().Get("from") == "" {
		from = to.AddDate(0, 0, -91)
	}
	d := aitestData{From: from.In(KST).Format("2006-01-02"), To: to.AddDate(0, 0, -1).In(KST).Format("2006-01-02"), Admin: adminFrom(r)}
	if d.Questions, err = growth.ListAIQuestions(ctx, s.DB); err == nil {
		d.Categories, err = catalog.ListCategories(ctx, s.DB, false)
	}
	if err == nil {
		d.Metrics, err = growth.ComputeAIMetrics(ctx, s.DB, from, to)
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.adminRender(w, r, http.StatusOK, "admin_aitest.html", "AI 노출 시험", d)
}

func (s *Server) adminAIQuestion(w http.ResponseWriter, r *http.Request) {
	var cat *int64
	if c := formInt(r, "category_id"); c != 0 {
		cat = &c
	}
	_, err := growth.CreateAIQuestion(r.Context(), s.DB, adminFrom(r).ID, r.PostFormValue("question"), cat)
	s.formResult(w, r, "/admin/aitest", "시험 질문을 저장했습니다", err)
}

func (s *Server) adminAIRun(w http.ResponseWriter, r *http.Request) {
	d, e := time.Parse("2006-01-02", r.PostFormValue("run_date"))
	in := growth.RunInput{QuestionID: formInt(r, "question_id"), Service: r.PostFormValue("service"), RunDate: d, RunNo: int(formInt(r, "run_no")),
		SearchExecuted: formBool(r, "search_executed"), Success: formBool(r, "success"), LinkIncluded: formBool(r, "link_included"), Note: r.PostFormValue("note"),
		Citations: splitLines(r.PostFormValue("citations"))}
	var err error
	if e != nil {
		err = core.Invalid("시험 날짜는 YYYY-MM-DD 형식이어야 합니다")
	} else {
		_, err = growth.RecordRun(r.Context(), s.DB, adminFrom(r).ID, in, s.Cfg.BaseURL)
	}
	s.formResult(w, r, "/admin/aitest", "시험 결과를 저장했습니다", err)
}

func splitLines(v string) []string {
	var out []string
	for _, l := range strings.Split(v, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

func (s *Server) adminAIImport(w http.ResponseWriter, r *http.Request) {
	f, _, err := r.FormFile("file")
	if err != nil {
		s.formResult(w, r, "/admin/aitest", "", core.Invalid("CSV 파일을 선택하세요"))
		return
	}
	defer f.Close()
	n, rejects, err := growth.ImportRunsCSV(r.Context(), s.DB, adminFrom(r).ID, f, s.Cfg.BaseURL)
	msg := "가져왔습니다: " + strconv.Itoa(n) + "건"
	if len(rejects) > 0 {
		msg += " · 거부 " + strconv.Itoa(len(rejects)) + "건(" + rejects[0] + ")"
	}
	s.formResult(w, r, "/admin/aitest", msg, err)
}

func (s *Server) apiAIQuestion(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Question   string `json:"question"`
		CategoryID *int64 `json:"category_id"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		s.apiFail(w, r, err)
		return
	}
	id, err := growth.CreateAIQuestion(r.Context(), s.DB, adminFrom(r).ID, in.Question, in.CategoryID)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (s *Server) apiAIRun(w http.ResponseWriter, r *http.Request) {
	var in growth.RunInput
	if err := decodeJSON(w, r, &in); err != nil {
		s.apiFail(w, r, err)
		return
	}
	id, err := growth.RecordRun(r.Context(), s.DB, adminFrom(r).ID, in, s.Cfg.BaseURL)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (s *Server) apiAIImport(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 5<<20)
	n, rejects, err := growth.ImportRunsCSV(r.Context(), s.DB, adminFrom(r).ID, r.Body, s.Cfg.BaseURL)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	if rejects == nil {
		rejects = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"inserted": n, "rejected": rejects})
}

func (s *Server) apiAIMetrics(w http.ResponseWriter, r *http.Request) {
	from, to, err := s.period(r)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	m, err := growth.ComputeAIMetrics(r.Context(), s.DB, from, to)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

var _ = offer.ErrNotFound
