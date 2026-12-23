// Package pages 는 질문(비교 페이지) 설정을 읽고 쓰며 조건에 맞는 비교 결과를 만든다.
// 질문은 계산 방식(calculator)과 입력·조건 설정을 데이터로 가지므로, 기존 계산 방식으로 풀 수 있는
// 상품군은 코드 변경 없이 설정만으로 추가할 수 있다. 계산 자체는 internal/compare 에 있다.
package pages

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/jmoiron/sqlx"

	"searchproxy/internal/catalog"
	"searchproxy/internal/offer"
)

// MaxCacheAge 는 공개 결과 서버 캐시의 최대 수명이다.
const MaxCacheAge = 5 * time.Minute

var (
	ErrNotFound = errors.New("페이지를 찾을 수 없습니다")
	// ErrNotPublishable 는 공개에 필요한 정보가 모자랄 때 반환한다.
	ErrNotPublishable = errors.New("공개에 필요한 정보가 부족합니다")
)

// 후보 선택 방식.
const (
	SelectExplicit  = "explicit"  // compare_page_variants 에 연결한 규격
	SelectAttribute = "attribute" // 상품군 전체에서 속성 조건으로 선택
)

// Page 는 질문 한 건이다.
type Page struct {
	ID            int64               `db:"id"`
	CategoryID    int64               `db:"category_id"`
	Category      string              `db:"category_name"`
	CategorySlug  string              `db:"category_slug"`
	Path          string              `db:"path"`
	Question      string              `db:"question"`
	Calculator    string              `db:"calculator"`
	RawParams     json.RawMessage     `db:"params"`
	RawConditions json.RawMessage     `db:"conditions"`
	Selection     string              `db:"selection"`
	TitleTemplate string              `db:"title_template"`
	Description   string              `db:"description"`
	AdsAllowed    bool                `db:"ads_allowed"`
	Published     bool                `db:"published"`
	Version       int                 `db:"version"`
	ResultHash    string              `db:"result_hash"`
	Lastmod       time.Time           `db:"lastmod"`
	Params        Params              `db:"-"`
	Conditions    []catalog.Condition `db:"-"`
}

const pageSelect = `SELECT p.id, p.category_id, c.name AS category_name, c.slug AS category_slug, p.path, p.question, p.calculator, p.params, p.conditions,
	p.selection, p.title_template, p.description, p.ads_allowed, p.published, p.version, p.result_hash, p.lastmod
FROM compare_pages p JOIN categories c ON c.id = p.category_id `

func decode(p *Page) error {
	if err := json.Unmarshal(p.RawParams, &p.Params); err != nil {
		return err
	}
	if len(p.RawConditions) > 0 {
		return json.Unmarshal(p.RawConditions, &p.Conditions)
	}
	return nil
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

// compat 은 offer.Compat 별칭이다(질문 설정 JSON 에서 사용).
type compat = offer.Compat
