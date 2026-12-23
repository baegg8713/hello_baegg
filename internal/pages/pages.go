// Package pages 는 질문(비교 페이지) 설정을 읽고 조건에 맞는 비교 결과를 만든다.
// 순수 계산은 internal/compare 에 있으며 여기서는 DB 에서 후보를 읽어 연결만 한다.
package pages

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"

	"searchproxy/internal/compare"
	"searchproxy/internal/offer"
)

// 모드. compare_pages.mode 와 같다.
const (
	ModeWaterMin     = "water_min"
	ModeWaterSmall   = "water_small"
	ModeWaterBudget  = "water_budget"
	ModeApplInstall  = "appliance_install"
	ModeApplRemoval  = "appliance_removal"
	ModeApplStacking = "appliance_stacking"
)

// MaxCacheAge 는 공개 결과 캐시의 최대 수명이다.
const MaxCacheAge = 5 * time.Minute

var (
	ErrNotFound = errors.New("페이지를 찾을 수 없습니다")
	// ErrNotPublishable 는 공개에 필요한 정보가 모자랄 때 반환한다.
	ErrNotPublishable = errors.New("공개에 필요한 정보가 부족합니다")
)

// Config 는 질문별 기본값과 허용 입력이다.
type Config struct {
	DefaultMinL    int64   `json:"default_min_l"`
	MinLOptions    []int64 `json:"min_l_options"`
	BottleML       int64   `json:"bottle_ml"`
	DefaultBottles int64   `json:"default_bottles"`
	MinBottles     int64   `json:"min_bottles"`
	DefaultBudget  int64   `json:"default_budget"`
	Model          string  `json:"model"`
	Region         string  `json:"region"`
	Dryer          string  `json:"dryer"`
	KitPrice       *int64  `json:"kit_price"`
	WorkFee        *int64  `json:"work_fee"`
	StackEvidence  string  `json:"stack_evidence"`
}

// Page 는 질문 한 건이다.
type Page struct {
	ID           int64           `db:"id"`
	CategoryID   int64           `db:"category_id"`
	Category     string          `db:"category_name"`
	CategorySlug string          `db:"category_slug"`
	Path         string          `db:"path"`
	Question     string          `db:"question"`
	Mode         string          `db:"mode"`
	RawConfig    json.RawMessage `db:"config"`
	Published    bool            `db:"published"`
	Version      int             `db:"version"`
	ResultHash   string          `db:"result_hash"`
	Lastmod      time.Time       `db:"lastmod"`
	Cfg          Config          `db:"-"`
}

// IsAppliance 는 가전(단품) 질문인지 알려 준다.
func (p Page) IsAppliance() bool {
	return strings.HasPrefix(p.Mode, "appliance_")
}

const pageSelect = `SELECT p.id, p.category_id, c.name AS category_name, c.slug AS category_slug, p.path, p.question, p.mode, p.config, p.published, p.version, p.result_hash, p.lastmod
FROM compare_pages p JOIN categories c ON c.id = p.category_id `

func decode(p *Page) error {
	return json.Unmarshal(p.RawConfig, &p.Cfg)
}

// PageByPath 는 /compare/ 아래 경로로 질문을 찾는다. 비공개는 includeDraft 일 때만 반환한다.
func PageByPath(ctx context.Context, q sqlx.QueryerContext, path string, includeDraft bool) (Page, error) {
	var p Page
	err := sqlx.GetContext(ctx, q, &p, pageSelect+`WHERE p.path = $1`, path)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	if err != nil {
		return p, err
	}
	if !p.Published && !includeDraft {
		return p, ErrNotFound
	}
	return p, decode(&p)
}

// PageByID 는 id 로 질문을 찾는다(운영자용).
func PageByID(ctx context.Context, q sqlx.QueryerContext, id int64) (Page, error) {
	var p Page
	err := sqlx.GetContext(ctx, q, &p, pageSelect+`WHERE p.id = $1`, id)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	if err != nil {
		return p, err
	}
	return p, decode(&p)
}

// ListPages 는 질문 목록을 반환한다.
func ListPages(ctx context.Context, q sqlx.QueryerContext, publishedOnly bool) ([]Page, error) {
	var ps []Page
	cond := ""
	if publishedOnly {
		cond = "WHERE p.published "
	}
	if err := sqlx.SelectContext(ctx, q, &ps, pageSelect+cond+"ORDER BY c.id, p.id"); err != nil {
		return nil, err
	}
	for i := range ps {
		if err := decode(&ps[i]); err != nil {
			return nil, err
		}
	}
	return ps, nil
}

// Input 은 정규화된 사용자 입력이다. 폼에 다시 채워 넣는다.
type Input struct {
	MinL      int64  // 생수: 최소 용량(L)
	Bottles   int64  // 소형 생수: 최소 병 수
	BudgetWon *int64 // 총액 상한(최소 용량 질문) 또는 예산(예산 질문)
}

// View 는 한 번의 계산 결과와 화면에 필요한 부가 정보다.
type View struct {
	Page         Page
	Input        Input
	Result       compare.Result
	Rows         map[int64]offer.Row
	Now          time.Time
	Attributions []string
	// NextExpiry 는 이 결과를 바꿀 수 있는 가장 이른 가격 만료 시각이다. 없으면 zero.
	NextExpiry time.Time
	Hash       string
}

// CacheTTL 은 캐시 수명이다. 최대 5분과 다음 가격 만료까지 남은 시간 중 짧은 값이다.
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

// ParseInput 은 쿼리 매개변수를 검증한다. 오류 메시지는 사용자에게 보여 줄 수정 안내다.
func ParseInput(p Page, q url.Values) (Input, error) {
	var in Input
	var err error
	intParam := func(key string, def, lo, hi int64) (int64, error) {
		s := strings.TrimSpace(q.Get(key))
		if s == "" {
			return def, nil
		}
		v, e := strconv.ParseInt(s, 10, 64)
		if e != nil || v < lo || v > hi {
			return 0, fmt.Errorf("%s 값은 %d 이상 %d 이하의 정수여야 합니다", key, lo, hi)
		}
		return v, nil
	}
	optWon := func(key string) (*int64, error) {
		if strings.TrimSpace(q.Get(key)) == "" {
			return nil, nil
		}
		v, e := intParam(key, 0, 1, compare.MaxBudgetWon)
		if e != nil {
			return nil, e
		}
		return &v, nil
	}
	switch p.Mode {
	case ModeWaterMin:
		def := p.Cfg.DefaultMinL
		if def <= 0 {
			def = 20
		}
		if in.MinL, err = intParam("min_l", def, 1, compare.MaxMinML/1000); err != nil {
			return in, err
		}
		in.BudgetWon, err = optWon("max_won")
	case ModeWaterSmall:
		def, lo := p.Cfg.DefaultBottles, p.Cfg.MinBottles
		if def <= 0 {
			def = 40
		}
		if lo <= 0 {
			lo = 1
		}
		if p.Cfg.BottleML <= 0 {
			return in, ErrNotPublishable
		}
		if in.Bottles, err = intParam("bottles", def, lo, compare.MaxMinML/p.Cfg.BottleML); err != nil {
			return in, err
		}
		in.BudgetWon, err = optWon("max_won")
	case ModeWaterBudget:
		def := p.Cfg.DefaultBudget
		if def <= 0 {
			def = 20000
		}
		var b int64
		if b, err = intParam("budget_won", def, 1, compare.MaxBudgetWon); err != nil {
			return in, err
		}
		in.BudgetWon = &b
	}
	return in, err
}

// Evaluate 는 입력에 대한 비교 결과를 계산한다.
func Evaluate(ctx context.Context, q sqlx.QueryerContext, p Page, in Input, now time.Time) (View, error) {
	rows, err := offer.RowsForPage(ctx, q, p.ID)
	if err != nil {
		return View{}, err
	}
	v := View{Page: p, Input: in, Now: now, Rows: map[int64]offer.Row{}}
	cands := make([]compare.Candidate, 0, len(rows))
	for _, r := range rows {
		v.Rows[r.ID] = r
		c := r.Candidate()
		if p.Mode == ModeApplStacking {
			// 직렬 설치 근거와 비용이 설정에 없으면 후보로 쓰지 않는다.
			if p.Cfg.KitPrice == nil || p.Cfg.WorkFee == nil || p.Cfg.StackEvidence == "" || c.OptionFee == nil {
				c.Mismatch = true
			} else {
				fee := *c.OptionFee + *p.Cfg.KitPrice + *p.Cfg.WorkFee
				c.OptionFee = &fee
			}
		}
		cands = append(cands, c)
	}
	switch p.Mode {
	case ModeWaterMin:
		v.Result, err = compare.Calculate(cands, compare.Cond{MinML: in.MinL * 1000, BudgetWon: in.BudgetWon}, false, now)
	case ModeWaterSmall:
		v.Result, err = compare.Calculate(cands, compare.Cond{MinML: in.Bottles * p.Cfg.BottleML, BudgetWon: in.BudgetWon}, false, now)
	case ModeWaterBudget:
		v.Result, err = compare.CalculateBudget(cands, *in.BudgetWon, now)
	case ModeApplInstall, ModeApplStacking:
		v.Result, err = compare.Calculate(cands, compare.Cond{Install: true}, true, now)
	case ModeApplRemoval:
		v.Result, err = compare.Calculate(cands, compare.Cond{Install: true, Removal: true}, true, now)
	default:
		err = fmt.Errorf("알 수 없는 모드 %q", p.Mode)
	}
	if err != nil {
		return v, err
	}

	seen := map[string]bool{}
	for _, r := range rows {
		c := r.Candidate()
		if c.Licensed && r.Attribution != "" && !seen[r.Attribution] {
			seen[r.Attribution] = true
			v.Attributions = append(v.Attributions, r.Attribution)
		}
		if c.Licensed && !c.SoldOut {
			if e := c.ExpiresAt(); e.After(now) && (v.NextExpiry.IsZero() || e.Before(v.NextExpiry)) {
				v.NextExpiry = e
			}
		}
	}
	v.Hash = resultHash(v.Result)
	return v, nil
}

// resultHash 는 순위와 금액, 제외 사유가 같으면 같은 값을 준다. 확인 시각만 바뀐 경우는 포함하지 않는다.
func resultHash(r compare.Result) string {
	h := sha256.New()
	for _, c := range r.Ranked {
		fmt.Fprintf(h, "R%d:%d:%d;", c.Rank, c.Total, c.TotalML)
		for _, l := range c.Lines {
			fmt.Fprintf(h, "L%d:%d:%d;", l.OfferID, l.Bundles, l.Total)
		}
	}
	for _, e := range r.Excluded {
		fmt.Fprintf(h, "X%d:%s;", e.OfferID, e.Reason)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// DefaultInput 은 질문의 기본 입력이다.
func DefaultInput(p Page) (Input, error) {
	return ParseInput(p, url.Values{})
}
