package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"searchproxy/internal/core"
	"searchproxy/internal/offer"
	"searchproxy/internal/pages"
)

const adminCookie = "admin_sid"

type adminCtxKey struct{}

func adminFrom(r *http.Request) core.Admin {
	a, _ := r.Context().Value(adminCtxKey{}).(core.Admin)
	return a
}

func wantsJSON(r *http.Request) bool {
	return strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.Header.Get("Content-Type"), "application/json")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func jsonErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// requireAdmin 은 로그인 세션을 확인하고, 상태를 바꾸는 요청에는 CSRF 토큰을 요구한다.
func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		c, err := r.Cookie(adminCookie)
		var a core.Admin
		if err == nil {
			a, err = core.SessionAdmin(r.Context(), s.DB, c.Value, s.now())
		}
		if err != nil {
			if wantsJSON(r) {
				jsonErr(w, http.StatusUnauthorized, "로그인이 필요합니다")
				return
			}
			http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
			tok := r.Header.Get("X-CSRF-Token")
			if tok == "" && !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				tok = r.PostFormValue("csrf")
			}
			if err := a.CheckCSRF(tok); err != nil {
				if wantsJSON(r) {
					jsonErr(w, http.StatusForbidden, err.Error())
				} else {
					s.errorPage(w, r, http.StatusForbidden, err.Error())
				}
				return
			}
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), adminCtxKey{}, a)))
	})
}

func (s *Server) requireWrite(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !adminFrom(r).CanWrite {
			if wantsJSON(r) {
				jsonErr(w, http.StatusForbidden, core.ErrReadOnly.Error())
			} else {
				s.errorPage(w, r, http.StatusForbidden, core.ErrReadOnly.Error())
			}
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) loginForm(w http.ResponseWriter, r *http.Request) {
	s.render(w, http.StatusOK, "admin_login.html", pageData{Title: "운영자 로그인", NoIndex: true})
}

func (s *Server) loginSubmit(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	now := s.now()
	if !s.lim.allow("login:"+clientIP(r), 10, 15*time.Minute, now) {
		s.render(w, http.StatusTooManyRequests, "admin_login.html", pageData{Title: "운영자 로그인", NoIndex: true, Flash: "시도 횟수가 많습니다. 잠시 뒤 다시 시도해 주세요."})
		return
	}
	token, err := core.Login(r.Context(), s.DB, r.PostFormValue("username"), r.PostFormValue("password"), now)
	if errors.Is(err, core.ErrBadCredentials) {
		s.render(w, http.StatusUnauthorized, "admin_login.html", pageData{Title: "운영자 로그인", NoIndex: true, Flash: err.Error()})
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: adminCookie, Value: token, Path: "/", MaxAge: int(core.SessionTTL.Seconds()), HttpOnly: true, Secure: s.Cfg.CookieSecure, SameSite: http.SameSiteStrictMode})
	http.Redirect(w, r, "/admin", http.StatusSeeOther)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(adminCookie); err == nil {
		core.Logout(r.Context(), s.DB, c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: adminCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true})
	http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
}

func (s *Server) adminRender(w http.ResponseWriter, r *http.Request, status int, name, title string, data any) {
	a := adminFrom(r)
	flash := r.URL.Query().Get("msg")
	s.render(w, status, name, pageData{Title: title, NoIndex: true, Admin: &a, Flash: flash, Data: data})
}

type offerListRow struct {
	ID         int64     `db:"id"`
	Product    string    `db:"product"`
	Variant    string    `db:"variant"`
	Seller     string    `db:"seller"`
	Price      int64     `db:"price"`
	Status     string    `db:"status"`
	VerifiedAt time.Time `db:"verified_at"`
	Expires    time.Time `db:"expires_at"`
	Open       int       `db:"open_reports"`
}

type dashboardData struct {
	Alerts []alert
	Offers []offerListRow
	Pages  []pages.Page
	Admin  core.Admin
}

const offerListSQL = `
SELECT o.id, p.name AS product, v.label AS variant, s.name AS seller, o.price, o.status, o.verified_at,
       o.verified_at + make_interval(secs => LEAST(c.ttl_seconds, l.ttl_seconds)) AS expires_at,
       (SELECT count(*) FROM price_reports r WHERE r.offer_id = o.id AND r.status = 'open') AS open_reports
FROM offers o JOIN variants v ON v.id = o.variant_id JOIN products p ON p.id = v.product_id
JOIN categories c ON c.id = p.category_id JOIN sellers s ON s.id = o.seller_id
JOIN source_licenses l ON l.id = o.source_license_id `

func (s *Server) adminDashboard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var d dashboardData
	var err error
	d.Admin = adminFrom(r)
	if d.Alerts, err = s.alerts(ctx); err == nil {
		err = s.DB.SelectContext(ctx, &d.Offers, offerListSQL+`ORDER BY o.id`)
	}
	if err == nil {
		d.Pages, err = pages.ListPages(ctx, s.DB, false)
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.adminRender(w, r, http.StatusOK, "admin_dashboard.html", "운영자 화면", d)
}

type offerDetail struct {
	Offer        offerListRow
	Row          offer.Row
	Observations []observationRow
	Audit        []auditRow
	Admin        core.Admin
}

type observationRow struct {
	ObservedAt time.Time     `db:"observed_at"`
	Price      int64         `db:"price"`
	Stock      sql.NullInt64 `db:"stock"`
	Status     string        `db:"status"`
	OptionFee  sql.NullInt64 `db:"option_fee"`
	Note       string        `db:"note"`
	Admin      sql.NullInt64 `db:"admin_id"`
}

type auditRow struct {
	CreatedAt time.Time       `db:"created_at"`
	AdminID   sql.NullInt64   `db:"admin_id"`
	Action    string          `db:"action"`
	Before    json.RawMessage `db:"before"`
	After     json.RawMessage `db:"after"`
}

func (s *Server) adminOffer(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		s.errorPage(w, r, http.StatusNotFound, "판매 조건이 없습니다")
		return
	}
	ctx := r.Context()
	var d offerDetail
	d.Admin = adminFrom(r)
	if d.Row, err = offer.RowByID(ctx, s.DB, id); errors.Is(err, sql.ErrNoRows) {
		s.errorPage(w, r, http.StatusNotFound, "판매 조건이 없습니다")
		return
	} else if err != nil {
		s.serverError(w, r, err)
		return
	}
	if err = s.DB.GetContext(ctx, &d.Offer, offerListSQL+`WHERE o.id = $1`, id); err == nil {
		err = s.DB.SelectContext(ctx, &d.Observations, `SELECT observed_at, price, stock, status, option_fee, note, admin_id FROM offer_observations WHERE offer_id = $1 ORDER BY observed_at DESC, id DESC LIMIT 50`, id)
	}
	if err == nil {
		err = s.DB.SelectContext(ctx, &d.Audit, `SELECT created_at, admin_id, action, before, after FROM audit_logs WHERE entity = 'offer' AND entity_id = $1 ORDER BY id DESC LIMIT 50`, id)
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.adminRender(w, r, http.StatusOK, "admin_offer.html", fmt.Sprintf("판매 조건 #%d", id), d)
}

// --- 판매 조건 재확인 ---------------------------------------------------

var validStatus = map[string]bool{"active": true, "sold_out": true, "suspended": true}

// optInt 는 폼 값을 해석한다. 빈 값은 변경 없음, "-" 는 미확인(NULL)이다.
func optInt(v string) (set bool, val *int64, err error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return false, nil, nil
	}
	if v == "-" {
		return true, nil, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return false, nil, fmt.Errorf("숫자가 올바르지 않습니다: %q", v)
	}
	return true, &n, nil
}

func (s *Server) applyVerify(ctx context.Context, admin core.Admin, id int64, ch offer.Change, seconds int, reportID int64) error {
	if ch.Price != nil && *ch.Price <= 0 {
		return errors.New("가격은 1원 이상이어야 합니다")
	}
	if ch.Status != nil && !validStatus[*ch.Status] {
		return errors.New("상태 값이 올바르지 않습니다")
	}
	if err := offer.Verify(ctx, s.DB, admin.ID, id, ch, s.now()); err != nil {
		return err
	}
	if seconds > 0 {
		s.DB.ExecContext(ctx, `INSERT INTO reverify_log (offer_id, admin_id, seconds, created_at) VALUES ($1,$2,$3,$4)`, id, admin.ID, seconds, s.now())
	}
	// 같은 주소의 이전 결과가 남지 않도록 즉시 비운다. 버전·색인 알림은 후속 작업이 처리한다.
	s.cache.Invalidate()
	if _, err := pages.Refresh(ctx, s.DB, s.now()); err != nil {
		return err
	}
	return nil
}

func (s *Server) adminVerifyForm(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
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
			perr = fmt.Errorf("가격이 올바르지 않습니다")
		}
		ch.Price = &n
	}
	if v := r.PostFormValue("status"); v != "" {
		ch.Status = &v
	}
	set := func(field string, dst *offer.Opt) {
		ok, val, e := optInt(r.PostFormValue(field))
		if e != nil && perr == nil {
			perr = e
		}
		*dst = offer.Opt{Set: ok, Val: val}
	}
	set("stock", &ch.Stock)
	set("option_fee", &ch.OptionFee)
	set("install_fee", &ch.InstallFee)
	set("removal_fee", &ch.RemovalFee)
	seconds, _ := strconv.Atoi(r.PostFormValue("seconds"))
	if perr == nil {
		perr = s.applyVerify(r.Context(), adminFrom(r), id, ch, seconds, 0)
	}
	back := fmt.Sprintf("/admin/offers/%d", id)
	if next := r.PostFormValue("next"); next == "queue" {
		back = "/admin/queue"
	}
	if errors.Is(perr, offer.ErrNotFound) {
		s.errorPage(w, r, http.StatusNotFound, "판매 조건이 없습니다")
		return
	}
	msg := "재확인을 저장했습니다"
	if perr != nil {
		msg = "저장하지 못했습니다: " + perr.Error()
	}
	http.Redirect(w, r, back+"?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

func (s *Server) apiVerify(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		jsonErr(w, http.StatusNotFound, "판매 조건이 없습니다")
		return
	}
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		jsonErr(w, http.StatusBadRequest, "JSON 형식이 올바르지 않습니다")
		return
	}
	var ch offer.Change
	var bad error
	// 키가 없으면 변경 없음, null 이면 미확인(재고는 제한 없음)이다.
	nullable := func(key string, dst *offer.Opt) {
		v, ok := raw[key]
		if !ok {
			return
		}
		var p *int64
		if err := json.Unmarshal(v, &p); err != nil || (p != nil && *p < 0) {
			bad = fmt.Errorf("%s 값이 올바르지 않습니다", key)
			return
		}
		*dst = offer.Opt{Set: true, Val: p}
	}
	if v, ok := raw["price"]; ok {
		var p int64
		if err := json.Unmarshal(v, &p); err != nil {
			bad = errors.New("price 값이 올바르지 않습니다")
		}
		ch.Price = &p
	}
	if v, ok := raw["status"]; ok {
		var st string
		if err := json.Unmarshal(v, &st); err != nil {
			bad = errors.New("status 값이 올바르지 않습니다")
		}
		ch.Status = &st
	}
	if v, ok := raw["note"]; ok {
		json.Unmarshal(v, &ch.Note)
	}
	nullable("stock", &ch.Stock)
	nullable("option_fee", &ch.OptionFee)
	nullable("install_fee", &ch.InstallFee)
	nullable("removal_fee", &ch.RemovalFee)
	if bad != nil {
		jsonErr(w, http.StatusBadRequest, bad.Error())
		return
	}
	seconds := 0
	if v, ok := raw["seconds"]; ok {
		json.Unmarshal(v, &seconds)
	}
	if err := s.applyVerify(r.Context(), adminFrom(r), id, ch, seconds, 0); err != nil {
		switch {
		case errors.Is(err, offer.ErrNotFound):
			jsonErr(w, http.StatusNotFound, "판매 조건이 없습니다")
		case strings.Contains(err.Error(), "이상이어야") || strings.Contains(err.Error(), "올바르지"):
			jsonErr(w, http.StatusBadRequest, err.Error())
		default:
			s.serverErrorJSON(w, r, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "offer_id": id})
}

func (s *Server) serverErrorJSON(w http.ResponseWriter, r *http.Request, err error) {
	jsonErr(w, http.StatusInternalServerError, "일시적인 오류가 발생했습니다")
	_ = r
	logf("%s %s: %v", r.Method, r.URL.Path, err)
}

// --- 질문 공개 ----------------------------------------------------------

func (s *Server) setPublished(w http.ResponseWriter, r *http.Request, publish bool) error {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		return pages.ErrNotFound
	}
	if err := pages.SetPublished(r.Context(), s.DB, adminFrom(r).ID, id, publish, s.now()); err != nil {
		return err
	}
	s.cache.Invalidate()
	return nil
}

func (s *Server) adminPublishForm(w http.ResponseWriter, r *http.Request) {
	err := s.setPublished(w, r, r.PostFormValue("action") != "unpublish")
	msg := "저장했습니다"
	if err != nil {
		msg = "처리하지 못했습니다: " + err.Error()
	}
	http.Redirect(w, r, "/admin?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

func (s *Server) apiPublish(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Publish *bool `json:"publish"`
	}
	json.NewDecoder(r.Body).Decode(&in)
	publish := in.Publish == nil || *in.Publish
	err := s.setPublished(w, r, publish)
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "published": publish})
	case errors.Is(err, pages.ErrNotFound):
		jsonErr(w, http.StatusNotFound, "질문이 없습니다")
	case errors.Is(err, pages.ErrNotPublishable):
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
	default:
		s.serverErrorJSON(w, r, err)
	}
}

// --- 상품·판매 조건 등록 --------------------------------------------------

type createOfferReq struct {
	CategorySlug      string  `json:"category"`
	ProductName       string  `json:"product_name"`
	VariantLabel      string  `json:"variant_label"`
	BundleML          *int64  `json:"bundle_ml"`
	ModelCode         string  `json:"model_code"`
	SellerID          int64   `json:"seller_id"`
	SourceLicenseID   int64   `json:"source_license_id"`
	ShippingPolicyID  *int64  `json:"shipping_policy_id"`
	ExternalListingID string  `json:"external_listing_id"`
	ExternalOptionID  string  `json:"external_option_id"`
	URL               string  `json:"url"`
	Price             int64   `json:"price"`
	Stock             *int64  `json:"stock"`
	OptionFee         *int64  `json:"option_fee"`
	OptionPerBundle   bool    `json:"option_per_bundle"`
	InstallFee        *int64  `json:"install_fee"`
	RemovalFee        *int64  `json:"removal_fee"`
	PageIDs           []int64 `json:"page_ids"`
}

var errInvalid = errors.New("invalid")

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", errInvalid, fmt.Sprintf(format, a...))
}

// createOffer 는 상품·규격·판매 조건을 한 트랜잭션에서 등록한다.
func (s *Server) createOffer(ctx context.Context, admin core.Admin, in createOfferReq) (int64, error) {
	if in.Price <= 0 || in.ProductName == "" || in.VariantLabel == "" || in.CategorySlug == "" {
		return 0, invalid("카테고리, 상품명, 규격, 가격은 필수입니다")
	}
	if in.BundleML != nil && *in.BundleML <= 0 {
		return 0, invalid("묶음 용량은 양수여야 합니다")
	}
	for _, f := range []*int64{in.Stock, in.OptionFee, in.InstallFee, in.RemovalFee} {
		if f != nil && *f < 0 {
			return 0, invalid("금액과 재고는 음수일 수 없습니다")
		}
	}
	tx, err := s.DB.BeginTxx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var domain string
	if err := tx.GetContext(ctx, &domain, `SELECT domain FROM sellers WHERE id = $1 AND active`, in.SellerID); err != nil {
		return 0, invalid("판매처를 찾을 수 없습니다")
	}
	if !hostAllowed(in.URL, domain) {
		return 0, invalid("구매 링크는 판매처 도메인(%s)의 https 주소여야 합니다", domain)
	}
	var n int
	if err := tx.GetContext(ctx, &n, `SELECT count(*) FROM source_licenses WHERE id = $1`, in.SourceLicenseID); err != nil || n == 0 {
		return 0, invalid("원천 권한을 찾을 수 없습니다")
	}
	var cat int64
	if err := tx.GetContext(ctx, &cat, `SELECT id FROM categories WHERE slug = $1`, in.CategorySlug); err != nil {
		return 0, invalid("상품군을 찾을 수 없습니다")
	}
	var prod int64
	err = tx.GetContext(ctx, &prod, `SELECT id FROM products WHERE category_id = $1 AND name = $2`, cat, in.ProductName)
	if errors.Is(err, sql.ErrNoRows) {
		err = tx.GetContext(ctx, &prod, `INSERT INTO products (category_id, name) VALUES ($1,$2) RETURNING id`, cat, in.ProductName)
	}
	if err != nil {
		return 0, err
	}
	var variant int64
	err = tx.GetContext(ctx, &variant, `SELECT id FROM variants WHERE product_id = $1 AND label = $2`, prod, in.VariantLabel)
	if errors.Is(err, sql.ErrNoRows) {
		var model any
		if in.ModelCode != "" {
			model = in.ModelCode
		}
		err = tx.GetContext(ctx, &variant, `INSERT INTO variants (product_id, label, bundle_ml, model_code) VALUES ($1,$2,$3,$4) RETURNING id`, prod, in.VariantLabel, in.BundleML, model)
	}
	if err != nil {
		return 0, err
	}
	now := s.now()
	var id int64
	err = tx.GetContext(ctx, &id, `INSERT INTO offers (variant_id, seller_id, source_license_id, shipping_policy_id, external_listing_id, external_option_id, url, price, stock, option_fee, option_per_bundle, install_fee, removal_fee, verified_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14) RETURNING id`,
		variant, in.SellerID, in.SourceLicenseID, in.ShippingPolicyID, in.ExternalListingID, in.ExternalOptionID, in.URL, in.Price, in.Stock, in.OptionFee, in.OptionPerBundle, in.InstallFee, in.RemovalFee, now)
	if err != nil {
		var pe *pgconn.PgError
		if errors.As(err, &pe) && pe.Code == "23505" {
			return 0, fmt.Errorf("%w: 같은 판매처·게시물·규격의 판매 조건이 이미 있습니다", errConflict)
		}
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO offer_observations (offer_id, observed_at, price, stock, status, shipping_policy_id, option_fee, install_fee, removal_fee, admin_id, note)
		VALUES ($1,$2,$3,$4,'active',$5,$6,$7,$8,$9,'최초 등록')`, id, now, in.Price, in.Stock, in.ShippingPolicyID, in.OptionFee, in.InstallFee, in.RemovalFee, admin.ID); err != nil {
		return 0, err
	}
	for _, pid := range in.PageIDs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO compare_page_variants (page_id, variant_id) VALUES ($1,$2) ON CONFLICT DO NOTHING`, pid, variant); err != nil {
			return 0, invalid("비교 페이지 %d 에 연결하지 못했습니다", pid)
		}
	}
	after, _ := json.Marshal(in)
	if _, err := tx.ExecContext(ctx, `INSERT INTO audit_logs (admin_id, action, entity, entity_id, after) VALUES ($1,'offer.create','offer',$2,$3)`, admin.ID, id, after); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO jobs (kind, payload) VALUES ('page.refresh', jsonb_build_object('offer_id', $1::bigint))`, id); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	s.cache.Invalidate()
	return id, nil
}

var errConflict = errors.New("conflict")

func (s *Server) apiCreateOffer(w http.ResponseWriter, r *http.Request) {
	var in createOfferReq
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		jsonErr(w, http.StatusBadRequest, "JSON 형식이 올바르지 않습니다")
		return
	}
	id, err := s.createOffer(r.Context(), adminFrom(r), in)
	switch {
	case err == nil:
		writeJSON(w, http.StatusCreated, map[string]any{"status": "created", "offer_id": id})
	case errors.Is(err, errInvalid):
		jsonErr(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), "invalid: "))
	case errors.Is(err, errConflict):
		jsonErr(w, http.StatusConflict, strings.TrimPrefix(err.Error(), "conflict: "))
	default:
		s.serverErrorJSON(w, r, err)
	}
}

func (s *Server) adminCreateOfferForm(w http.ResponseWriter, r *http.Request) {
	num := func(k string) *int64 {
		v := strings.TrimSpace(r.PostFormValue(k))
		if v == "" {
			return nil
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			n = -1
		}
		return &n
	}
	i := func(k string) int64 {
		if p := num(k); p != nil {
			return *p
		}
		return 0
	}
	in := createOfferReq{
		CategorySlug: r.PostFormValue("category"), ProductName: strings.TrimSpace(r.PostFormValue("product_name")),
		VariantLabel: strings.TrimSpace(r.PostFormValue("variant_label")), BundleML: num("bundle_ml"), ModelCode: strings.TrimSpace(r.PostFormValue("model_code")),
		SellerID: i("seller_id"), SourceLicenseID: i("source_license_id"), ShippingPolicyID: num("shipping_policy_id"),
		ExternalListingID: r.PostFormValue("external_listing_id"), URL: strings.TrimSpace(r.PostFormValue("url")),
		Price: i("price"), Stock: num("stock"), OptionFee: num("option_fee"), InstallFee: num("install_fee"), RemovalFee: num("removal_fee"),
	}
	if p := num("page_id"); p != nil {
		in.PageIDs = []int64{*p}
	}
	msg := "판매 조건을 등록했습니다"
	if id, err := s.createOffer(r.Context(), adminFrom(r), in); err != nil {
		if errors.Is(err, errInvalid) || errors.Is(err, errConflict) {
			msg = "등록하지 못했습니다: " + err.Error()
		} else {
			s.serverError(w, r, err)
			return
		}
	} else {
		http.Redirect(w, r, fmt.Sprintf("/admin/offers/%d?msg=%s", id, url.QueryEscape(msg)), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/admin?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}
