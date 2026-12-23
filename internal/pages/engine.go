package pages

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/jmoiron/sqlx"

	"searchproxy/internal/catalog"
	"searchproxy/internal/catalog/unit"
	"searchproxy/internal/compare"
	"searchproxy/internal/offer"
)

// Engine 은 질문 설정을 읽어 비교 결과를 만드는 서비스다.
type Engine struct {
	Units *unit.Registry
}

// View 는 한 번의 계산 결과와 화면에 필요한 부가 정보다.
type View struct {
	Page         Page
	Input        Input
	Result       compare.Result
	Entries      map[int64]offer.Entry
	Now          time.Time
	Attributions []string
	// NextExpiry 는 이 결과를 바꿀 수 있는 가장 이른 가격 만료 시각이다. 없으면 zero.
	NextExpiry time.Time
	Hash       string
	MetricUnit string
}

// CacheTTL 은 서버 캐시 수명이다. 최대 5분과 다음 가격 만료까지 남은 시간 중 짧은 값이다.
func (v View) CacheTTL() time.Duration {
	ttl := MaxCacheAge
	if !v.NextExpiry.IsZero() {
		if d := v.NextExpiry.Sub(v.Now); d < ttl {
			ttl = d
		}
	}
	if ttl < 0 {
		ttl = 0
	}
	return ttl
}

// Selection 은 질문의 후보 선택 조건(속성 조건 포함)을 만든다.
func (e Engine) Selection(ctx context.Context, q sqlx.QueryerContext, p Page, region string) (offer.Selection, error) {
	defs, err := catalog.DefsByCode(ctx, q)
	if err != nil {
		return offer.Selection{}, err
	}
	compiled, err := catalog.Compile(e.Units, defs, p.Conditions)
	if err != nil {
		return offer.Selection{}, err
	}
	return offer.Selection{
		Explicit: p.Selection == SelectExplicit, PageID: p.ID, CategoryID: p.CategoryID,
		Conditions: compiled, MetricAttrs: p.Params.Metric, CostKinds: p.Params.CostKinds,
		Region: region, Compat: p.Params.Compat,
	}, nil
}

// Cond 는 입력과 질문 설정으로 계산 조건을 만든다. 표시 단위 값은 기본 단위로 정확히 변환한다.
func (e Engine) Cond(p Page, in Input) (compare.Cond, error) {
	pr := p.Params
	c := compare.Cond{CostKinds: pr.CostKinds, MaxSellers: pr.MaxSellers, Quantity: pr.Quantity, DisplayDiv: 1}
	if pr.MetricUnit != "" {
		div, err := e.Units.ToBase(unit.Decimal{Int: 1}, pr.MetricUnit)
		if err != nil {
			return c, err
		}
		c.DisplayDiv = div
	}
	if pr.Target != nil {
		t, err := e.Units.ToBase(unit.Decimal{Int: in.Target}, pr.Target.Unit)
		if err != nil {
			return c, fmt.Errorf("%w: %v", compare.ErrInvalidCondition, err)
		}
		c.Target = t
	}
	c.Budget = in.Cap
	if in.Budget != nil {
		c.Budget = in.Budget
	}
	return c, nil
}

// Evaluate 는 입력에 대한 비교 결과를 계산한다.
func (e Engine) Evaluate(ctx context.Context, q sqlx.QueryerContext, p Page, in Input, now time.Time) (View, error) {
	sel, err := e.Selection(ctx, q, p, in.Region)
	if err != nil {
		return View{}, err
	}
	entries, err := offer.Load(ctx, q, sel, now)
	if err != nil {
		return View{}, err
	}
	cond, err := e.Cond(p, in)
	if err != nil {
		return View{}, err
	}
	v := View{Page: p, Input: in, Now: now, Entries: map[int64]offer.Entry{}, MetricUnit: p.Params.MetricUnit}
	for _, en := range entries {
		v.Entries[en.Meta.OfferID] = en
	}
	v.Result, err = compare.Calculate(ctx, p.Calculator, compare.Input{Items: offer.Items(entries), Cond: cond, Now: now})
	if err != nil {
		return v, err
	}
	seen := map[string]bool{}
	for _, en := range entries {
		if en.Item.Licensed && en.Meta.Attribution != "" && !seen[en.Meta.Attribution] {
			seen[en.Meta.Attribution] = true
			v.Attributions = append(v.Attributions, en.Meta.Attribution)
		}
	}
	v.NextExpiry = v.Result.NextExpiry
	v.Hash = resultHash(v.Result)
	return v, nil
}

// resultHash 는 순위·금액·구성·제외 사유가 같으면 같은 값을 준다. 확인 시각만 바뀐 경우는 포함하지 않는다.
func resultHash(r compare.Result) string {
	h := sha256.New()
	for _, c := range r.Ranked {
		fmt.Fprintf(h, "R%d:%d:%d;", c.Rank, c.Total, c.TotalMetric)
		for _, o := range c.Orders {
			fmt.Fprintf(h, "O%d:%s:%d;", o.SellerID, o.GroupKey, o.Total)
			for _, l := range o.Lines {
				fmt.Fprintf(h, "L%d:%d:%d;", l.OfferID, l.Units, l.Goods+l.CostTotal)
			}
		}
	}
	for _, x := range r.Excluded {
		fmt.Fprintf(h, "X%d:%s;", x.OfferID, x.Reason)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}
