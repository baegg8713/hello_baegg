package web

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/go-chi/chi/v5"

	"searchproxy/internal/compare"
	"searchproxy/internal/growth"
	"searchproxy/internal/offer"
	"searchproxy/internal/pages"
)

type goneData struct {
	Title    string
	Message  string
	Compare  string // 같은 조건으로 다시 비교하는 주소
	ShowHome bool
}

// goOffer 는 구매 링크를 처리한다. 이동 직전에 판매 조건을 다시 검증하고,
// 하나라도 실패하면 이동하지 않고 같은 비교 조건을 유지한 재비교 링크를 보여 준다.
// 이동 주소는 DB 에 등록된 판매 조건 URL 뿐이며 요청 매개변수로 받은 주소로는 이동하지 않는다.
func (s *Server) goOffer(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		s.errorPage(w, r, http.StatusNotFound, "존재하지 않는 링크입니다")
		return
	}
	ctx := r.Context()
	now := s.now()
	var exists int
	if err := s.DB.GetContext(ctx, &exists, `SELECT count(*) FROM offers WHERE id = $1`, id); err != nil {
		s.serverError(w, r, err)
		return
	}
	if exists == 0 {
		s.errorPage(w, r, http.StatusNotFound, "존재하지 않는 링크입니다")
		return
	}

	qty := int64(1)
	if v, err := strconv.ParseInt(r.URL.Query().Get("q"), 10, 64); err == nil && v >= 1 && v <= compare.MaxUnitsPerGroup {
		qty = v
	}
	from := r.URL.Query().Get("from")
	gone := func(msg string, d goneData) {
		d.Title, d.Message = "구매 링크를 사용할 수 없습니다", msg
		w.Header().Set("Cache-Control", "no-store")
		s.render(w, http.StatusGone, "gone.html", pageData{Title: d.Title, NoIndex: true, Data: d})
	}
	const stale = "이 판매 조건은 더 이상 구매할 수 없거나 가격 확인 유효 시간이 지났습니다. 최신 비교 결과를 다시 확인해 주세요."

	var page *pages.Page
	sel := offer.Selection{OfferIDs: []int64{id}}
	var cond compare.Cond
	var in pages.Input
	var back goneData
	if from != "" {
		p, err := pages.PageByPath(ctx, s.DB, from, false)
		if err != nil {
			if errors.Is(err, pages.ErrNotFound) {
				gone("이 비교 질문은 현재 공개되어 있지 않습니다.", goneData{ShowHome: true})
				return
			}
			s.serverError(w, r, err)
			return
		}
		page = &p
		if in, err = pages.ParseInput(p, r.URL.Query()); err != nil {
			in, _ = pages.DefaultInput(p)
		}
		if sel, err = s.Engine.Selection(ctx, s.DB, p, in.Region); err != nil {
			s.serverError(w, r, err)
			return
		}
		sel.OfferIDs = []int64{id}
		if cond, err = s.Engine.Cond(p, in); err != nil {
			s.serverError(w, r, err)
			return
		}
		back.Compare = "/compare/" + p.Path + queryString(url.Values{}) // 기본값은 아래에서 조건으로 채운다
		if cq := in.CanonicalQuery(); cq != "" {
			back.Compare = "/compare/" + p.Path + "?" + cq
		}
	} else {
		// 질문 맥락이 없는 링크: 이 판매 조건이 속한 첫 공개 질문으로 안내한다.
		var path string
		err := s.DB.GetContext(ctx, &path, `SELECT p.path FROM compare_pages p JOIN compare_page_variants cv ON cv.page_id = p.id JOIN offers o ON o.variant_id = cv.variant_id
			WHERE o.id = $1 AND p.published ORDER BY p.id LIMIT 1`, id)
		if err == nil {
			back.Compare = "/compare/" + path
		} else if !errors.Is(err, sql.ErrNoRows) {
			s.serverError(w, r, err)
			return
		}
		back.ShowHome = back.Compare == ""
	}

	entries, err := offer.Load(ctx, s.DB, sel, now)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if len(entries) == 0 {
		// 비활성 상품·판매처이거나, 이 질문의 비교 대상이 아니다.
		gone(stale, back)
		return
	}
	en := entries[0]
	ok, _ := compare.Eligible([]compare.Item{en.Item}, cond, false, now)
	if len(ok) == 0 || (en.Item.Stock != nil && *en.Item.Stock < qty) {
		gone(stale, back)
		return
	}
	if !offer.HostAllowed(en.Meta.URL, en.Meta.SellerDomain) {
		gone(stale, back)
		return
	}

	// 사람 방문만 이동 기록에 남기고, 승인된 제휴 링크가 있을 때만 제휴 주소로 이동한다(봇·운영자·테스트 방문은 일반 판매처 주소).
	target := en.Meta.URL
	if visit, ok := s.track(w, r, "go", "", false); ok && visit.Kind == growth.KindHuman {
		pagePath, group := "", ""
		if page != nil {
			pagePath = page.Path
			if exp, _ := growth.ActiveFor(ctx, s.DB, page.CategoryID, page.Path, now); exp != nil && s.Cfg.AdsActive {
				group = growth.AssignedGroup(ctx, s.DB, exp.ID, visit.VisitorID)
			}
		}
		var token string
		var linkID int64
		if s.Cfg.AffiliateActive {
			res, err := growth.ResolveLink(ctx, s.DB, id, now)
			if err != nil {
				s.serverError(w, r, err)
				return
			}
			if res != nil {
				token = growth.NewClickToken()
				if u, err := growth.WithClickID(res.Link.URL, res.Partner.ClickParam, token); err == nil {
					target, linkID = u, res.Link.ID
				} else {
					token = ""
				}
			}
		}
		if err := s.Tracker.ClickWithAffiliate(ctx, visit, id, pagePath, qty, group, token, linkID, now); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, target, http.StatusFound)
}
