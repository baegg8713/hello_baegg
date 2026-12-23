package pages

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"

	"searchproxy/internal/catalog"
	"searchproxy/internal/core"
	"searchproxy/internal/offer"
)

// PageInput 은 질문 생성·수정 입력이다.
type PageInput struct {
	CategoryID    int64               `json:"category_id"`
	Path          string              `json:"path"`
	Question      string              `json:"question"`
	Calculator    string              `json:"calculator"`
	Params        Params              `json:"params"`
	Conditions    []catalog.Condition `json:"conditions"`
	Selection     string              `json:"selection"`
	TitleTemplate string              `json:"title_template"`
	Description   string              `json:"description"`
	AdsAllowed    bool                `json:"ads_allowed"`
	VariantIDs    []int64             `json:"variant_ids"`
}

var pathRe = regexp.MustCompile(`^([a-z0-9]+(?:-[a-z0-9]+)*)/([a-z0-9]+(?:-[a-z0-9]+)*)$`)

// validate 는 입력을 검사한다. 상품군 slug 와 경로 앞부분이 같아야 /compare/{category}/{question} 에 맞는다.
func (e Engine) validate(ctx context.Context, q sqlx.QueryerContext, in *PageInput) error {
	if utf8.RuneCountInString(strings.TrimSpace(in.Question)) == 0 || utf8.RuneCountInString(in.Question) > 200 {
		return offer.Invalid("질문 문구가 필요합니다(200자 이하)")
	}
	if utf8.RuneCountInString(in.Description) > 300 {
		return offer.Invalid("검색 설명은 300자 이하여야 합니다")
	}
	m := pathRe.FindStringSubmatch(in.Path)
	if m == nil {
		return offer.Invalid("경로는 '상품군/질문' 형식의 소문자·숫자·하이픈이어야 합니다")
	}
	var cat struct {
		Slug   string `db:"slug"`
		Active bool   `db:"active"`
	}
	if err := sqlx.GetContext(ctx, q, &cat, `SELECT slug, active FROM categories WHERE id = $1`, in.CategoryID); err != nil || !cat.Active {
		return offer.Invalid("상품군을 찾을 수 없습니다")
	}
	if m[1] != cat.Slug {
		return offer.Invalid("경로의 앞부분은 상품군 코드(%s)여야 합니다", cat.Slug)
	}
	if in.Selection == "" {
		in.Selection = SelectExplicit
	}
	if in.Selection != SelectExplicit && in.Selection != SelectAttribute {
		return offer.Invalid("후보 선택 방식이 올바르지 않습니다")
	}
	if in.Selection == SelectAttribute && len(in.Conditions) == 0 {
		return offer.Invalid("속성 조건 기반 선택에는 조건이 하나 이상 필요합니다")
	}
	if len(in.VariantIDs) > 0 {
		var n int
		if err := sqlx.GetContext(ctx, q, &n, `SELECT count(*) FROM variants v JOIN products p ON p.id = v.product_id WHERE v.id = ANY($1) AND p.category_id = $2`, pq.Array(in.VariantIDs), in.CategoryID); err != nil {
			return err
		}
		if n != len(in.VariantIDs) {
			return offer.Invalid("비교 대상 규격이 이 상품군의 것이 아닙니다")
		}
	}
	defs, err := catalog.DefsByCode(ctx, q)
	if err != nil {
		return err
	}
	return ValidateParams(e.Units, defs, in.Calculator, in.Params, in.Conditions, in.TitleTemplate)
}

func snapshotOf(in PageInput) []byte {
	b, _ := json.Marshal(in)
	return b
}

func (in PageInput) marshal() (params, conds []byte, err error) {
	if params, err = json.Marshal(in.Params); err != nil {
		return
	}
	cs := in.Conditions
	if cs == nil {
		cs = []catalog.Condition{}
	}
	conds, err = json.Marshal(cs)
	return
}

func setVariants(ctx context.Context, tx sqlx.ExecerContext, pageID int64, ids []int64) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM compare_page_variants WHERE page_id = $1`, pageID); err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `INSERT INTO compare_page_variants (page_id, variant_id) VALUES ($1,$2) ON CONFLICT DO NOTHING`, pageID, id); err != nil {
			return err
		}
	}
	return nil
}

func revision(ctx context.Context, ex sqlx.ExecerContext, pageID, adminID int64, action string, snap []byte) error {
	_, err := ex.ExecContext(ctx, `INSERT INTO page_revisions (page_id, admin_id, action, snapshot) VALUES ($1,$2,$3,$4)`, pageID, nullID(adminID), action, snap)
	return err
}

func nullID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

// Create 는 비공개 질문을 만든다.
func (e Engine) Create(ctx context.Context, db *sqlx.DB, adminID int64, in PageInput, now time.Time) (int64, error) {
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if err := e.validate(ctx, tx, &in); err != nil {
		return 0, err
	}
	params, conds, err := in.marshal()
	if err != nil {
		return 0, err
	}
	var id int64
	err = tx.GetContext(ctx, &id, `INSERT INTO compare_pages (category_id, path, question, calculator, params, conditions, selection, title_template, description, ads_allowed, published, updated_by, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,false,$11,$12) RETURNING id`,
		in.CategoryID, in.Path, strings.TrimSpace(in.Question), in.Calculator, params, conds, in.Selection, in.TitleTemplate, in.Description, in.AdsAllowed, nullID(adminID), now)
	if err != nil {
		if isUnique(err) {
			return 0, offer.ErrConflict
		}
		return 0, err
	}
	if err := setVariants(ctx, tx, id, in.VariantIDs); err != nil {
		return 0, err
	}
	snap := snapshotOf(in)
	if err := revision(ctx, tx, id, adminID, "create", snap); err != nil {
		return 0, err
	}
	if err := core.Audit(ctx, tx, adminID, "page.create", "page", id, nil, in); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// Update 는 질문 설정을 바꾼다. 공개 중인 질문은 변경 후에도 공개 검사를 통과해야 하며 경로는 바꿀 수 없다.
func (e Engine) Update(ctx context.Context, db *sqlx.DB, adminID, id int64, in PageInput, now time.Time) error {
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var locked int64
	if err := tx.GetContext(ctx, &locked, `SELECT id FROM compare_pages WHERE id = $1 FOR UPDATE`, id); err != nil {
		return ErrNotFound
	}
	cur, err := PageByID(ctx, tx, id)
	if err != nil {
		return err
	}
	if cur.Published && in.Path != cur.Path {
		return offer.Invalid("공개 중인 질문의 경로는 바꿀 수 없습니다(주소가 바뀌면 기존 링크가 끊깁니다)")
	}
	if err := e.validate(ctx, tx, &in); err != nil {
		return err
	}
	params, conds, err := in.marshal()
	if err != nil {
		return err
	}
	before := e.inputOf(ctx, tx, cur)
	if _, err := tx.ExecContext(ctx, `UPDATE compare_pages SET category_id=$2, path=$3, question=$4, calculator=$5, params=$6, conditions=$7, selection=$8,
		title_template=$9, description=$10, ads_allowed=$11, updated_by=$12, updated_at=$13 WHERE id=$1`,
		id, in.CategoryID, in.Path, strings.TrimSpace(in.Question), in.Calculator, params, conds, in.Selection, in.TitleTemplate, in.Description, in.AdsAllowed, nullID(adminID), now); err != nil {
		if isUnique(err) {
			return offer.ErrConflict
		}
		return err
	}
	if err := setVariants(ctx, tx, id, in.VariantIDs); err != nil {
		return err
	}
	if cur.Published {
		np, err := PageByID(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := e.check(ctx, tx, np, now); err != nil {
			return err
		}
	}
	if err := revision(ctx, tx, id, adminID, "update", snapshotOf(in)); err != nil {
		return err
	}
	if err := core.Audit(ctx, tx, adminID, "page.update", "page", id, before, in); err != nil {
		return err
	}
	if err := core.Enqueue(ctx, tx, "page.refresh", map[string]int64{"page_id": id}, now); err != nil {
		return err
	}
	return tx.Commit()
}

// inputOf 는 저장된 질문을 PageInput 으로 되돌린다(변경 이력용).
func (e Engine) inputOf(ctx context.Context, q sqlx.QueryerContext, p Page) PageInput {
	var vids []int64
	sqlx.SelectContext(ctx, q, &vids, `SELECT variant_id FROM compare_page_variants WHERE page_id = $1 ORDER BY variant_id`, p.ID)
	return PageInput{CategoryID: p.CategoryID, Path: p.Path, Question: p.Question, Calculator: p.Calculator, Params: p.Params, Conditions: p.Conditions,
		Selection: p.Selection, TitleTemplate: p.TitleTemplate, Description: p.Description, AdsAllowed: p.AdsAllowed, VariantIDs: vids}
}

// Clone 은 질문을 새 경로로 복제한다(비공개로 생성).
func (e Engine) Clone(ctx context.Context, db *sqlx.DB, adminID, id int64, newPath string, now time.Time) (int64, error) {
	p, err := PageByID(ctx, db, id)
	if err != nil {
		return 0, err
	}
	in := e.inputOf(ctx, db, p)
	in.Path = newPath
	return e.Create(ctx, db, adminID, in, now)
}

// Revision 은 질문 변경 이력 한 건이다.
type Revision struct {
	ID        int64           `db:"id"`
	AdminID   sql.NullInt64   `db:"admin_id"`
	Action    string          `db:"action"`
	Snapshot  json.RawMessage `db:"snapshot"`
	CreatedAt time.Time       `db:"created_at"`
}

// Revisions 는 질문 변경 이력을 최신순으로 반환한다.
func Revisions(ctx context.Context, q sqlx.QueryerContext, pageID int64) ([]Revision, error) {
	var rs []Revision
	err := sqlx.SelectContext(ctx, q, &rs, `SELECT id, admin_id, action, snapshot, created_at FROM page_revisions WHERE page_id = $1 ORDER BY id DESC LIMIT 100`, pageID)
	return rs, err
}

func isUnique(err error) bool {
	var pe interface{ SQLState() string }
	return errors.As(err, &pe) && pe.SQLState() == "23505"
}
