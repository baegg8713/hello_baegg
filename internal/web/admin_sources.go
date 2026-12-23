package web

import (
	"github.com/go-chi/chi/v5"
	"net/http"
	"strings"
	"time"

	"searchproxy/internal/core"
	"searchproxy/internal/offer"
)

type sourcesData struct {
	Licenses []offer.License
	Edit     *offer.License
	Admin    core.Admin
	Today    string
}

func (s *Server) adminSources(w http.ResponseWriter, r *http.Request) {
	ls, err := offer.ListLicenses(r.Context(), s.DB)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := sourcesData{Licenses: ls, Admin: adminFrom(r), Today: s.now().In(KST).Format("2006-01-02")}
	if id := qInt(r, "edit"); id != 0 {
		for i := range ls {
			if ls[i].ID == id {
				d.Edit = &ls[i]
			}
		}
	}
	s.adminRender(w, r, http.StatusOK, "admin_sources.html", "데이터 원천", d)
}

func licenseFromForm(r *http.Request) (offer.LicenseInput, error) {
	in := offer.LicenseInput{
		Name: r.PostFormValue("name"), AllowStore: formBool(r, "allow_store"), AllowRepublish: formBool(r, "allow_republish"),
		AllowRerank: formBool(r, "allow_rerank"), AllowAds: formBool(r, "allow_ads"), TTLSeconds: int(formInt(r, "ttl_seconds")),
		Attribution: r.PostFormValue("attribution"), Evidence: r.PostFormValue("evidence"), TermsURL: r.PostFormValue("terms_url"),
	}
	if v := strings.TrimSpace(r.PostFormValue("confirmed_on")); v != "" {
		t, err := time.Parse("2006-01-02", v)
		if err != nil {
			return in, core.Invalid("확인일은 YYYY-MM-DD 형식이어야 합니다")
		}
		in.ConfirmedOn = &t
	}
	return in, nil
}

func (s *Server) adminSourceSave(w http.ResponseWriter, r *http.Request) {
	in, err := licenseFromForm(r)
	if err == nil {
		if id := formInt(r, "id"); id != 0 {
			err = offer.UpdateLicense(r.Context(), s.DB, adminFrom(r).ID, id, in, s.now())
		} else {
			_, err = offer.CreateLicense(r.Context(), s.DB, adminFrom(r).ID, in, s.now())
		}
	}
	s.afterLicenseChange(r, err)
	s.formResult(w, r, "/admin/sources", "원천을 저장했습니다", err)
}

func (s *Server) adminSourceRevoke(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err == nil {
		if r.PostFormValue("action") == "restore" {
			err = offer.RestoreLicense(r.Context(), s.DB, adminFrom(r).ID, id, r.PostFormValue("reason"), s.now())
		} else {
			err = offer.RevokeLicense(r.Context(), s.DB, adminFrom(r).ID, id, r.PostFormValue("reason"), s.now())
		}
	}
	s.afterLicenseChange(r, err)
	s.formResult(w, r, "/admin/sources", "처리했습니다", err)
}

// afterLicenseChange 는 권한이 바뀌면 캐시를 비우고 공개 결과를 즉시 다시 계산한다(철회한 데이터가 공개 응답에 남지 않게).
func (s *Server) afterLicenseChange(r *http.Request, err error) {
	if err != nil {
		return
	}
	s.cache.Invalidate()
	s.Engine.Refresh(r.Context(), s.DB, s.now())
}

func (s *Server) apiListSources(w http.ResponseWriter, r *http.Request) {
	ls, err := offer.ListLicenses(r.Context(), s.DB)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": ls})
}

func (s *Server) apiSaveSource(w http.ResponseWriter, r *http.Request) {
	var in offer.LicenseInput
	if err := decodeJSON(w, r, &in); err != nil {
		s.apiFail(w, r, err)
		return
	}
	var err error
	var id int64
	if v := chi.URLParam(r, "id"); v != "" {
		id, err = pathID(r, "id")
		if err == nil {
			err = offer.UpdateLicense(r.Context(), s.DB, adminFrom(r).ID, id, in, s.now())
		}
	} else {
		id, err = offer.CreateLicense(r.Context(), s.DB, adminFrom(r).ID, in, s.now())
	}
	s.afterLicenseChange(r, err)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "id": id})
}

func (s *Server) apiRevokeSource(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	var in struct {
		Reason  string `json:"reason"`
		Restore bool   `json:"restore"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		s.apiFail(w, r, err)
		return
	}
	if in.Restore {
		err = offer.RestoreLicense(r.Context(), s.DB, adminFrom(r).ID, id, in.Reason, s.now())
	} else {
		err = offer.RevokeLicense(r.Context(), s.DB, adminFrom(r).ID, id, in.Reason, s.now())
	}
	s.afterLicenseChange(r, err)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}
