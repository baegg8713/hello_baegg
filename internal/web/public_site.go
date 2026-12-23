package web

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"

	"searchproxy/internal/pages"
)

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
	s.track(w, r, "home", "", true)
	gs, err := s.groups(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, http.StatusOK, "home.html", pageData{
		Title: "배송비까지 포함한 결제 총액 비교", Canonical: s.absURL("/"),
		Description: "배송비와 필수 비용을 포함한 실제 결제 총액으로 판매처를 비교합니다.",
		Data:        homeData{Groups: gs, Disclosure: s.disclosure(), Method: methodSteps(true)},
	})
}

func (s *Server) categoryPage(w http.ResponseWriter, r *http.Request) {
	s.track(w, r, "category", chi.URLParam(r, "slug"), true)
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
	s.track(w, r, "about", "method", true)
	s.render(w, http.StatusOK, "method.html", pageData{
		Title: "계산 방법", Canonical: s.absURL("/about/method"),
		Data: map[string]any{"Steps": methodSteps(true), "Disclosure": s.disclosure()},
	})
}

func (s *Server) privacyPage(w http.ResponseWriter, r *http.Request) {
	s.track(w, r, "about", "privacy", true)
	s.render(w, http.StatusOK, "privacy.html", pageData{Title: "개인정보 안내", Canonical: s.absURL("/about/privacy")})
}
