package web

import (
	"net/http"
	"strings"
	"time"

	"searchproxy/internal/core"
	"searchproxy/internal/offer"
)

type shippingData struct {
	Policies []offer.Policy
	Sellers  []offer.Seller
	SellerID int64
	Detail   *offer.Policy
	History  []offer.Policy
	Admin    core.Admin
	Names    map[int64]string
	FormNew  policyFormView
	FormVer  policyFormView
}

// policyFormView 는 정책 등록·새 버전 폼의 표시 데이터다.
type policyFormView struct {
	CSRF       string
	Action     string
	NewPolicy  bool
	SellerID   int64
	Sellers    []offer.Seller
	P          *offer.Policy
	RegionText string
}

func regionText(rs []offer.RegionRule) string {
	var b strings.Builder
	for _, r := range rs {
		yn := "y"
		if !r.Deliverable {
			yn = "n"
		}
		b.WriteString(r.Region + "," + yn + ",")
		if r.Surcharge != nil {
			b.WriteString(itoa(*r.Surcharge))
		}
		b.WriteString("\n")
	}
	return b.String()
}

func (s *Server) adminShipping(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	d := shippingData{Admin: adminFrom(r), SellerID: qInt(r, "seller_id"), Names: map[int64]string{}}
	var err error
	if d.Sellers, err = offer.ListSellers(ctx, s.DB, true); err == nil {
		for _, sl := range d.Sellers {
			d.Names[sl.ID] = sl.Name
		}
		d.Policies, err = offer.CurrentPolicies(ctx, s.DB, d.SellerID)
	}
	if err == nil {
		if id := qInt(r, "id"); id != 0 {
			var p offer.Policy
			if p, err = offer.GetPolicy(ctx, s.DB, id); err == nil {
				d.Detail = &p
				d.History, err = offer.PolicyHistory(ctx, s.DB, p.SellerID, p.Key)
			}
		}
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d.FormNew = policyFormView{CSRF: d.Admin.CSRF, Action: "/admin/shipping", NewPolicy: true, SellerID: d.SellerID, Sellers: d.Sellers}
	if d.Detail != nil {
		d.FormVer = policyFormView{CSRF: d.Admin.CSRF, Action: "/admin/shipping/" + itoa(d.Detail.ID) + "/version", P: d.Detail, RegionText: regionText(d.Detail.Regions)}
	}
	s.adminRender(w, r, http.StatusOK, "admin_shipping.html", "배송 정책", d)
}

func policyFromForm(r *http.Request) (offer.PolicyInput, error) {
	in := offer.PolicyInput{SellerID: formInt(r, "seller_id"), Name: r.PostFormValue("name"), Bundled: formBool(r, "bundled"),
		BundlesPerBox: int(formInt(r, "bundles_per_box")), WeightStepG: int(formInt(r, "weight_step_g")), Evidence: r.PostFormValue("evidence")}
	var err error
	for _, f := range []struct {
		key string
		dst **int64
	}{{"per_order", &in.PerOrder}, {"per_unit", &in.PerUnit}, {"per_box", &in.PerBox}, {"per_weight", &in.PerWeight}, {"free_over", &in.FreeOver}} {
		v, e := formOptInt(r, f.key)
		if e != nil && err == nil {
			err = e
		}
		*f.dst = v
	}
	for _, f := range []struct {
		key string
		dst **time.Time
	}{{"valid_from", &in.ValidFrom}, {"valid_to", &in.ValidTo}} {
		if v := strings.TrimSpace(r.PostFormValue(f.key)); v != "" {
			t, e := time.ParseInLocation("2006-01-02T15:04", v, KST)
			if e != nil && err == nil {
				err = core.Invalid("%s 형식이 올바르지 않습니다", f.key)
			}
			*f.dst = &t
		}
	}
	// 지역 규칙: "지역,배송가능(y/n),추가배송비(빈칸=미확인)" 를 줄마다
	if v := r.PostFormValue("regions"); r.PostForm.Has("regions") {
		in.Regions = []offer.RegionRule{}
		for _, line := range strings.Split(v, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			parts := strings.Split(line, ",")
			if len(parts) < 2 {
				err = core.Invalid("지역 규칙은 '지역,y|n,추가배송비' 형식이어야 합니다: %q", line)
				continue
			}
			rr := offer.RegionRule{Region: strings.TrimSpace(parts[0]), Deliverable: strings.TrimSpace(parts[1]) != "n"}
			if len(parts) > 2 && strings.TrimSpace(parts[2]) != "" {
				var n int64
				if _, e := fmtSscan(strings.TrimSpace(parts[2]), &n); e != nil || n < 0 {
					err = core.Invalid("추가 배송비가 올바르지 않습니다: %q", line)
					continue
				}
				rr.Surcharge = &n
			}
			in.Regions = append(in.Regions, rr)
		}
	}
	return in, err
}

func (s *Server) adminShippingCreate(w http.ResponseWriter, r *http.Request) {
	in, err := policyFromForm(r)
	var p offer.Policy
	if err == nil {
		p, err = offer.CreatePolicy(r.Context(), s.DB, adminFrom(r).ID, in, s.now())
	}
	back := "/admin/shipping"
	if err == nil {
		back = "/admin/shipping?id=" + itoa(p.ID)
	}
	s.formResult(w, r, back, "배송 정책을 등록했습니다", err)
}

func (s *Server) adminShippingVersion(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	var p offer.Policy
	if err == nil {
		var in offer.PolicyInput
		if in, err = policyFromForm(r); err == nil {
			p, err = offer.NewPolicyVersion(r.Context(), s.DB, adminFrom(r).ID, id, in, s.now())
		}
	}
	back := "/admin/shipping"
	if err == nil {
		s.afterPolicyChange(r)
		back = "/admin/shipping?id=" + itoa(p.ID)
	} else {
		back = "/admin/shipping?id=" + itoa(id)
	}
	s.formResult(w, r, back, "새 버전을 만들었습니다(이전 버전은 이력으로 남습니다)", err)
}

func (s *Server) adminShippingActive(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err == nil {
		err = offer.SetPolicyActive(r.Context(), s.DB, adminFrom(r).ID, id, r.PostFormValue("action") != "disable", s.now())
	}
	if err == nil {
		s.afterPolicyChange(r)
	}
	s.formResult(w, r, "/admin/shipping?id="+itoa(id), "저장했습니다", err)
}

// afterPolicyChange 는 배송 정책이 바뀌면 캐시를 비우고 공개 결과를 다시 계산한다.
func (s *Server) afterPolicyChange(r *http.Request) {
	s.cache.Invalidate()
	s.Engine.Refresh(r.Context(), s.DB, s.now())
}

func (s *Server) apiListPolicies(w http.ResponseWriter, r *http.Request) {
	ps, err := offer.CurrentPolicies(r.Context(), s.DB, qInt(r, "seller_id"))
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": ps})
}

func (s *Server) apiCreatePolicy(w http.ResponseWriter, r *http.Request) {
	var in offer.PolicyInput
	if err := decodeJSON(w, r, &in); err != nil {
		s.apiFail(w, r, err)
		return
	}
	p, err := offer.CreatePolicy(r.Context(), s.DB, adminFrom(r).ID, in, s.now())
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, p)
}

func (s *Server) apiNewPolicyVersion(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	var in offer.PolicyInput
	if err == nil {
		err = decodeJSON(w, r, &in)
	}
	var p offer.Policy
	if err == nil {
		p, err = offer.NewPolicyVersion(r.Context(), s.DB, adminFrom(r).ID, id, in, s.now())
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	s.afterPolicyChange(r)
	writeJSON(w, http.StatusCreated, p)
}

func (s *Server) apiPolicyHistory(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	var p offer.Policy
	if err == nil {
		p, err = offer.GetPolicy(r.Context(), s.DB, id)
	}
	var h []offer.Policy
	if err == nil {
		h, err = offer.PolicyHistory(r.Context(), s.DB, p.SellerID, p.Key)
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": h})
}

func (s *Server) apiPolicyActive(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	var in struct {
		Active bool `json:"active"`
	}
	if err == nil {
		err = decodeJSON(w, r, &in)
	}
	if err == nil {
		err = offer.SetPolicyActive(r.Context(), s.DB, adminFrom(r).ID, id, in.Active, s.now())
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	s.afterPolicyChange(r)
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}
