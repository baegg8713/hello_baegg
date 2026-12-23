package web

import (
	"encoding/json"
	"net/http"

	"searchproxy/internal/core"
	"searchproxy/internal/integration/feed"
	"searchproxy/internal/offer"
)

func (s *Server) pipeline() feed.Pipeline {
	return feed.Pipeline{DB: s.DB, Reg: s.Reg, Units: s.Units}
}

type feedsData struct {
	Sources  []feed.SourceRow
	Batches  []feed.BatchRow
	Sellers  []offer.Seller
	Licenses []offer.License
	Review   int
	Admin    core.Admin
}

func (s *Server) adminFeeds(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	d := feedsData{Admin: adminFrom(r)}
	var err error
	if d.Sources, err = feed.ListSources(ctx, s.DB); err == nil {
		d.Batches, err = feed.ListBatches(ctx, s.DB, qInt(r, "source_id"), 30)
	}
	if err == nil {
		d.Sellers, err = offer.ListSellers(ctx, s.DB, false)
	}
	if err == nil {
		d.Licenses, err = offer.ListLicenses(ctx, s.DB)
	}
	if err == nil {
		err = s.DB.GetContext(ctx, &d.Review, `SELECT count(*) FROM feed_items WHERE status = 'needs_review'`)
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.adminRender(w, r, http.StatusOK, "admin_feeds.html", "상품 피드", d)
}

func (s *Server) adminFeedSourceSave(w http.ResponseWriter, r *http.Request) {
	in := feed.SourceInput{Name: r.PostFormValue("name"), Kind: r.PostFormValue("kind"), SellerID: formInt(r, "seller_id"), LicenseID: formInt(r, "license_id"), AutoCreate: formBool(r, "auto_create")}
	if p := formInt(r, "shipping_policy_id"); p != 0 {
		in.ShippingPolicyID = &p
	}
	_, err := feed.CreateSource(r.Context(), s.DB, adminFrom(r).ID, in)
	s.formResult(w, r, "/admin/feeds", "피드 원천을 등록했습니다", err)
}

func (s *Server) adminFeedSourceActive(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err == nil {
		err = feed.SetSourceActive(r.Context(), s.DB, adminFrom(r).ID, id, r.PostFormValue("action") != "disable")
	}
	s.formResult(w, r, "/admin/feeds", "저장했습니다", err)
}

// adminFeedUpload 는 피드 CSV 를 업로드받아 파이프라인에 넣는다(변경분/전체 목록 선택).
func (s *Server) adminFeedUpload(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.errorPage(w, r, http.StatusNotFound, "원천이 없습니다")
		return
	}
	f, _, err := r.FormFile("file")
	if err != nil {
		s.formResult(w, r, "/admin/feeds", "", core.Invalid("CSV 파일을 선택하세요"))
		return
	}
	defer f.Close()
	items, rejects, err := feed.ParseCSV(f)
	var res feed.Result
	if err == nil {
		b := feed.Batch{Kind: r.PostFormValue("kind"), Complete: formBool(r, "complete"), Items: items}
		res, err = s.pipeline().Process(r.Context(), adminFrom(r).ID, id, b, s.now())
	}
	if err == nil {
		s.afterFeed(r)
		msg := "처리했습니다: 반영 " + itoa(int64(res.Applied)) + " · 변경 없음 " + itoa(int64(res.Unchanged)) + " · 검토 " + itoa(int64(res.Review)) + " · 오류 " + itoa(int64(res.Invalid)) + " · 판매 종료 " + itoa(int64(res.Ended))
		if res.Duplicate {
			msg = "이미 처리한 배치입니다(변경 없음)"
		}
		if len(rejects) > 0 {
			msg += " · 파일 형식 오류 " + itoa(int64(len(rejects))) + "행"
		}
		if res.Note != "" {
			msg += " · " + res.Note
		}
		flash(w, r, "/admin/feeds", msg)
		return
	}
	s.formResult(w, r, "/admin/feeds", "", err)
}

// afterFeed 는 피드 반영 뒤 캐시를 비우고 공개 결과를 다시 계산한다.
func (s *Server) afterFeed(r *http.Request) {
	s.cache.Invalidate()
	s.Engine.Refresh(r.Context(), s.DB, s.now())
}

type feedReviewData struct {
	Result core.Paged[feed.ReviewItem]
	Query  string
	Admin  core.Admin
}

func (s *Server) adminFeedReview(w http.ResponseWriter, r *http.Request) {
	res, err := feed.ListReview(r.Context(), s.DB, pageReq(r))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.adminRender(w, r, http.StatusOK, "admin_feed_review.html", "피드 검토 대기열", feedReviewData{Result: res, Admin: adminFrom(r)})
}

func (s *Server) adminFeedResolve(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err == nil {
		err = s.pipeline().Resolve(r.Context(), adminFrom(r).ID, id, r.PostFormValue("action"), formInt(r, "variant_id"), s.now())
	}
	if err == nil {
		s.afterFeed(r)
	}
	s.formResult(w, r, "/admin/feeds/review", "처리했습니다", err)
}

// --- JSON API --------------------------------------------------------------

func (s *Server) apiFeedSources(w http.ResponseWriter, r *http.Request) {
	rs, err := feed.ListSources(r.Context(), s.DB)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": rs})
}

func (s *Server) apiFeedSourceCreate(w http.ResponseWriter, r *http.Request) {
	var in feed.SourceInput
	if err := decodeJSON(w, r, &in); err != nil {
		s.apiFail(w, r, err)
		return
	}
	id, err := feed.CreateSource(r.Context(), s.DB, adminFrom(r).ID, in)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (s *Server) apiFeedBatch(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	var b feed.Batch
	if err == nil {
		err = decodeJSONLimit(w, r, &b, 10<<20)
	}
	var res feed.Result
	if err == nil {
		res, err = s.pipeline().Process(r.Context(), adminFrom(r).ID, id, b, s.now())
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	s.afterFeed(r)
	status := http.StatusOK
	if res.Status == "failed" {
		status = http.StatusUnprocessableEntity
	}
	writeJSON(w, status, res)
}

// apiFeedCSV 는 본문이 CSV(text/csv)인 피드다. kind(full|delta)와 complete 는 쿼리로 지정한다.
func (s *Server) apiFeedCSV(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	var items []feed.Item
	var rejects []string
	if err == nil {
		r.Body = http.MaxBytesReader(w, r.Body, 10<<20)
		items, rejects, err = feed.ParseCSV(r.Body)
	}
	var res feed.Result
	if err == nil {
		q := r.URL.Query()
		res, err = s.pipeline().Process(r.Context(), adminFrom(r).ID, id, feed.Batch{Kind: q.Get("kind"), Complete: q.Get("complete") == "1", Items: items}, s.now())
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	s.afterFeed(r)
	if rejects == nil {
		rejects = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": res, "rejected_rows": rejects})
}

func (s *Server) apiFeedBatches(w http.ResponseWriter, r *http.Request) {
	bs, err := feed.ListBatches(r.Context(), s.DB, qInt(r, "source_id"), 50)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	type row struct {
		ID       int64           `json:"id"`
		SourceID int64           `json:"source_id"`
		Kind     string          `json:"kind"`
		Status   string          `json:"status"`
		Error    string          `json:"error"`
		Stats    json.RawMessage `json:"stats"`
	}
	items := []row{}
	for _, b := range bs {
		items = append(items, row{b.ID, b.SourceID, b.Kind, b.Status, b.Error, b.Stats})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) apiFeedReview(w http.ResponseWriter, r *http.Request) {
	res, err := feed.ListReview(r.Context(), s.DB, pageReq(r))
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	type row struct {
		ID         int64       `json:"id"`
		Source     string      `json:"source"`
		ListingID  string      `json:"listing_id"`
		Reason     string      `json:"reason"`
		Item       feed.Item   `json:"item"`
		Candidates []feed.Cand `json:"candidates"`
	}
	items := []row{}
	for _, x := range res.Items {
		c := x.Cands
		if c == nil {
			c = []feed.Cand{}
		}
		items = append(items, row{x.ID, x.Source, x.ListingID, x.MatchReason, x.Item, c})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": res.Total})
}

func (s *Server) apiFeedResolve(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	var in struct {
		Action    string `json:"action"`
		VariantID int64  `json:"variant_id"`
	}
	if err == nil {
		err = decodeJSON(w, r, &in)
	}
	if err == nil {
		err = s.pipeline().Resolve(r.Context(), adminFrom(r).ID, id, in.Action, in.VariantID, s.now())
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	s.afterFeed(r)
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}
