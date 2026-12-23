package web

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"searchproxy/internal/compare"
	"searchproxy/internal/pages"
)

// 공개 비교 API 응답. HTML 과 같은 pages.View(같은 계산 결과)에서 만든다.
type apiCost struct {
	Kind      string `json:"kind"`
	Basis     string `json:"basis"`
	AmountWon int64  `json:"amount_won"`
}

type apiLine struct {
	OfferID      int64     `json:"offer_id"`
	Name         string    `json:"name"`
	Units        int64     `json:"units"`
	GoodsWon     int64     `json:"goods_won"`
	Costs        []apiCost `json:"costs"`
	CostTotalWon int64     `json:"cost_total_won"`
	VerifiedAt   time.Time `json:"verified_at"`
	ValidUntil   time.Time `json:"valid_until"`
	BuyURL       string    `json:"buy_url"`
}

type apiPolicy struct {
	ID      int64 `json:"id"`
	Version int   `json:"version"`
}

type apiOrder struct {
	Seller         string     `json:"seller"`
	GroupKey       string     `json:"group_key"`
	Lines          []apiLine  `json:"lines"`
	GoodsWon       int64      `json:"goods_won"`
	ShippingWon    int64      `json:"shipping_won"`
	SurchargeWon   int64      `json:"surcharge_won"`
	CostTotalWon   int64      `json:"cost_total_won"`
	TotalWon       int64      `json:"total_won"`
	ShippingPolicy *apiPolicy `json:"shipping_policy"`
}

type apiCombo struct {
	Rank           int        `json:"rank"`
	TotalWon       int64      `json:"total_won"`
	GoodsWon       int64      `json:"goods_won"`
	ShippingWon    int64      `json:"shipping_won"`
	CostTotalWon   int64      `json:"cost_total_won"`
	TotalMetric    int64      `json:"total_metric"`
	UnitPriceWon   int64      `json:"unit_price_won"`
	SellerCount    int        `json:"seller_count"`
	OldestVerified time.Time  `json:"oldest_verified_at"`
	Orders         []apiOrder `json:"orders"`
}

type apiExcluded struct {
	OfferID int64  `json:"offer_id"`
	Seller  string `json:"seller"`
	Name    string `json:"name"`
	Reason  string `json:"reason"`
}

type apiCompare struct {
	Question      string            `json:"question"`
	Title         string            `json:"title"`
	Path          string            `json:"path"`
	PageURL       string            `json:"page_url"`
	Calculator    string            `json:"calculator"`
	Input         map[string]string `json:"input"`
	ComputedAt    time.Time         `json:"computed_at"`
	ResultVersion int               `json:"result_version"`
	NextExpiry    *time.Time        `json:"next_expiry"`
	Currency      string            `json:"currency"`
	MetricUnit    string            `json:"metric_unit"`
	Ranked        []apiCombo        `json:"ranked"`
	Excluded      []apiExcluded     `json:"excluded"`
	Sources       []string          `json:"sources"`
	Truncated     bool              `json:"truncated"`
}

// apiCompare 는 GET /api/compare/{category}/{question} 이다. 비공개 질문과 권한이 철회된 데이터는 응답하지 않는다.
func (s *Server) apiCompare(w http.ResponseWriter, r *http.Request) {
	path := chi.URLParam(r, "category") + "/" + chi.URLParam(r, "question")
	page, v, err := s.compareResult(r, path, r.URL.Query())
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	writeJSON(w, http.StatusOK, s.buildAPI(page, v))
}

func (s *Server) buildAPI(p pages.Page, v pages.View) apiCompare {
	out := apiCompare{
		Question: p.Question, Title: pages.Title(p, v.Input), Path: p.Path, PageURL: s.absURL("/compare/" + p.Path),
		Calculator: p.Calculator, Input: v.Input.Values, ComputedAt: v.Now.UTC(), ResultVersion: p.Version,
		Currency: "KRW", MetricUnit: p.Params.MetricUnit, Ranked: []apiCombo{}, Excluded: []apiExcluded{},
		Sources: v.Attributions, Truncated: v.Result.Truncated,
	}
	if out.Input == nil {
		out.Input = map[string]string{}
	}
	if out.Sources == nil {
		out.Sources = []string{}
	}
	if !v.NextExpiry.IsZero() {
		t := v.NextExpiry.UTC()
		out.NextExpiry = &t
	}
	for _, c := range v.Result.Ranked {
		ac := apiCombo{Rank: c.Rank, TotalWon: c.Total, GoodsWon: c.Goods, ShippingWon: c.Shipping, CostTotalWon: c.CostTotal,
			TotalMetric: c.TotalMetric, UnitPriceWon: c.UnitPrice, SellerCount: c.Sellers(), OldestVerified: c.OldestVerified.UTC()}
		for _, o := range c.Orders {
			ao := apiOrder{Seller: o.Seller, GroupKey: o.GroupKey, GoodsWon: o.Goods, ShippingWon: o.Shipping, SurchargeWon: o.Surcharge,
				CostTotalWon: o.CostTotal, TotalWon: o.Total}
			if o.PolicyID != 0 {
				ao.ShippingPolicy = &apiPolicy{ID: o.PolicyID, Version: o.PolicyVersion}
			}
			for _, l := range o.Lines {
				al := apiLine{OfferID: l.OfferID, Name: l.Name, Units: l.Units, GoodsWon: l.Goods, CostTotalWon: l.CostTotal, Costs: []apiCost{},
					VerifiedAt: l.VerifiedAt.UTC(), BuyURL: s.absURL(s.buyURL(p, v.Input, l.OfferID, l.Units))}
				if en, ok := v.Entries[l.OfferID]; ok {
					al.ValidUntil = en.Item.ExpiresAt().UTC()
				}
				for _, cl := range l.Costs {
					al.Costs = append(al.Costs, apiCost{Kind: cl.Kind, Basis: cl.Basis, AmountWon: cl.Amount})
				}
				ao.Lines = append(ao.Lines, al)
			}
			ac.Orders = append(ac.Orders, ao)
		}
		out.Ranked = append(out.Ranked, ac)
	}
	for _, e := range v.Result.Excluded {
		if e.Reason == compare.ReasonRevoked {
			continue
		}
		out.Excluded = append(out.Excluded, apiExcluded{OfferID: e.OfferID, Seller: e.Seller, Name: e.Name, Reason: e.Reason})
	}
	return out
}
