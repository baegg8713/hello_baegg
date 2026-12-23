package catalog

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"

	"searchproxy/internal/catalog/unit"
	"searchproxy/internal/core"
)

// --- 상품군 ----------------------------------------------------------------

// Category 는 상품군이다. ProductType 과 RequiredPolicies 로 상품군의 성격을 명시한다.
type Category struct {
	ID               int64          `db:"id"`
	Slug             string         `db:"slug"`
	Name             string         `db:"name"`
	TTLSeconds       int            `db:"ttl_seconds"`
	ProductType      string         `db:"product_type"`
	RequiredPolicies pq.StringArray `db:"required_policies"`
	Active           bool           `db:"active"`
}

// CategoryInput 은 상품군 등록·수정 입력이다.
type CategoryInput struct {
	Slug             string   `json:"slug"`
	Name             string   `json:"name"`
	TTLSeconds       int      `json:"ttl_seconds"`
	ProductType      string   `json:"product_type"`
	RequiredPolicies []string `json:"required_policies"`
}

var slugRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// ProductTypes 는 허용되는 상품 유형이다.
var ProductTypes = map[string]bool{"general": true, "consumable": true, "appliance": true, "component": true}

// RequiredPolicyKinds 는 허용되는 필수 정책 종류다.
var RequiredPolicyKinds = map[string]bool{"shipping": true, "installation": true}

func (in *CategoryInput) validate() error {
	if !slugRe.MatchString(in.Slug) || len(in.Slug) > 40 {
		return core.Invalid("상품군 코드는 소문자·숫자·하이픈이어야 합니다(40자 이하)")
	}
	if strings.TrimSpace(in.Name) == "" || utf8.RuneCountInString(in.Name) > 60 {
		return core.Invalid("상품군 이름이 필요합니다(60자 이하)")
	}
	if in.TTLSeconds < 60 || in.TTLSeconds > 30*24*3600 {
		return core.Invalid("가격 확인 유효 시간은 60초 이상 30일 이하여야 합니다")
	}
	if in.ProductType == "" {
		in.ProductType = "general"
	}
	if !ProductTypes[in.ProductType] {
		return core.Invalid("상품 유형이 올바르지 않습니다: %q", in.ProductType)
	}
	if in.RequiredPolicies == nil {
		in.RequiredPolicies = []string{"shipping"}
	}
	for _, p := range in.RequiredPolicies {
		if !RequiredPolicyKinds[p] {
			return core.Invalid("필수 정책 종류가 올바르지 않습니다: %q", p)
		}
	}
	return nil
}

// ListCategories 는 상품군 목록이다.
func ListCategories(ctx context.Context, q sqlx.QueryerContext, includeInactive bool) ([]Category, error) {
	var cs []Category
	err := sqlx.SelectContext(ctx, q, &cs, `SELECT id, slug, name, ttl_seconds, product_type, required_policies, active FROM categories WHERE active OR $1 ORDER BY id`, includeInactive)
	return cs, err
}

// GetCategory 는 상품군 하나를 읽는다.
func GetCategory(ctx context.Context, q sqlx.QueryerContext, id int64) (Category, error) {
	var c Category
	err := sqlx.GetContext(ctx, q, &c, `SELECT id, slug, name, ttl_seconds, product_type, required_policies, active FROM categories WHERE id = $1`, id)
	if errors.Is(err, sql.ErrNoRows) {
		return c, core.ErrNotFound
	}
	return c, err
}

// CategoryBySlug 는 코드로 상품군을 읽는다.
func CategoryBySlug(ctx context.Context, q sqlx.QueryerContext, slug string) (Category, error) {
	var c Category
	err := sqlx.GetContext(ctx, q, &c, `SELECT id, slug, name, ttl_seconds, product_type, required_policies, active FROM categories WHERE slug = $1`, slug)
	if errors.Is(err, sql.ErrNoRows) {
		return c, core.ErrNotFound
	}
	return c, err
}

func isUnique(err error) bool {
	var pe interface{ SQLState() string }
	return errors.As(err, &pe) && pe.SQLState() == "23505"
}

// CreateCategory 는 상품군을 등록한다.
func CreateCategory(ctx context.Context, db *sqlx.DB, adminID int64, in CategoryInput) (int64, error) {
	if err := in.validate(); err != nil {
		return 0, err
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var id int64
	if err := tx.GetContext(ctx, &id, `INSERT INTO categories (slug, name, ttl_seconds, product_type, required_policies) VALUES ($1,$2,$3,$4,$5) RETURNING id`,
		in.Slug, strings.TrimSpace(in.Name), in.TTLSeconds, in.ProductType, pq.Array(in.RequiredPolicies)); err != nil {
		if isUnique(err) {
			return 0, core.Conflict("같은 코드의 상품군이 이미 있습니다")
		}
		return 0, err
	}
	if err := core.Audit(ctx, tx, adminID, "category.create", "category", id, nil, in); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// UpdateCategory 는 상품군을 수정한다. 코드(slug)는 질문 경로와 묶여 있어 바꿀 수 없다.
func UpdateCategory(ctx context.Context, db *sqlx.DB, adminID, id int64, in CategoryInput, now time.Time) error {
	if err := in.validate(); err != nil {
		return err
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var before Category
	if err := tx.GetContext(ctx, &before, `SELECT id, slug, name, ttl_seconds, product_type, required_policies, active FROM categories WHERE id = $1 FOR UPDATE`, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return core.ErrNotFound
		}
		return err
	}
	if in.Slug != before.Slug {
		return core.Invalid("상품군 코드는 바꿀 수 없습니다(질문 경로가 이 코드로 시작합니다)")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE categories SET name=$2, ttl_seconds=$3, product_type=$4, required_policies=$5 WHERE id=$1`,
		id, strings.TrimSpace(in.Name), in.TTLSeconds, in.ProductType, pq.Array(in.RequiredPolicies)); err != nil {
		return err
	}
	if err := core.Audit(ctx, tx, adminID, "category.update", "category", id, before, in); err != nil {
		return err
	}
	// 유효 시간이 바뀌면 공개 결과가 달라질 수 있다.
	if err := core.Enqueue(ctx, tx, "page.refresh", map[string]int64{"category_id": id}, now); err != nil {
		return err
	}
	return tx.Commit()
}

// SetCategoryActive 는 상품군을 비활성화하거나 다시 켠다. 공개 질문이 남아 있으면 끌 수 없다.
func SetCategoryActive(ctx context.Context, db *sqlx.DB, adminID, id int64, active bool, now time.Time) error {
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var cur bool
	if err := tx.GetContext(ctx, &cur, `SELECT active FROM categories WHERE id = $1 FOR UPDATE`, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return core.ErrNotFound
		}
		return err
	}
	if !active {
		var n int
		if err := tx.GetContext(ctx, &n, `SELECT count(*) FROM compare_pages WHERE category_id = $1 AND published`, id); err != nil {
			return err
		}
		if n > 0 {
			return core.Invalid("공개 중인 질문이 %d개 있어 비활성화할 수 없습니다. 먼저 비공개로 바꾸세요", n)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE categories SET active = $2 WHERE id = $1`, id, active); err != nil {
		return err
	}
	if err := core.Audit(ctx, tx, adminID, "category.set_active", "category", id, map[string]bool{"active": cur}, map[string]bool{"active": active}); err != nil {
		return err
	}
	return tx.Commit()
}

// CategoryAttrInput 은 상품군에 속성을 연결하는 입력이다.
type CategoryAttrInput struct {
	Code     string `json:"code"`
	Required bool   `json:"required"`
	Order    int    `json:"order"`
}

// SetCategoryAttrs 는 상품군의 속성 목록 전체를 교체한다. 이미 값이 있는 속성을 빼려면 값이 없어야 한다.
func SetCategoryAttrs(ctx context.Context, db *sqlx.DB, adminID, categoryID int64, in []CategoryAttrInput) error {
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var locked int64
	if err := tx.GetContext(ctx, &locked, `SELECT id FROM categories WHERE id = $1 FOR UPDATE`, categoryID); err != nil {
		return core.ErrNotFound
	}
	defs, err := DefsByCode(ctx, tx)
	if err != nil {
		return err
	}
	keep := map[int64]bool{}
	for _, a := range in {
		d, ok := defs[a.Code]
		if !ok {
			return core.Invalid("알 수 없는 속성입니다: %q", a.Code)
		}
		if keep[d.ID] {
			return core.Invalid("속성이 중복되었습니다: %q", a.Code)
		}
		keep[d.ID] = true
	}
	var cur []int64
	if err := tx.SelectContext(ctx, &cur, `SELECT attribute_id FROM category_attributes WHERE category_id = $1`, categoryID); err != nil {
		return err
	}
	for _, id := range cur {
		if keep[id] {
			continue
		}
		var n int
		if err := tx.GetContext(ctx, &n, `SELECT count(*) FROM variant_attributes va JOIN variants v ON v.id = va.variant_id JOIN products p ON p.id = v.product_id WHERE p.category_id = $1 AND va.attribute_id = $2`, categoryID, id); err != nil {
			return err
		}
		if n > 0 {
			return core.Invalid("이미 값이 입력된 속성은 상품군에서 뺄 수 없습니다")
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM category_attributes WHERE category_id = $1`, categoryID); err != nil {
		return err
	}
	for _, a := range in {
		if _, err := tx.ExecContext(ctx, `INSERT INTO category_attributes (category_id, attribute_id, required, display_order) VALUES ($1,$2,$3,$4)`,
			categoryID, defs[a.Code].ID, a.Required, a.Order); err != nil {
			return err
		}
	}
	if err := core.Audit(ctx, tx, adminID, "category.set_attrs", "category", categoryID, cur, in); err != nil {
		return err
	}
	return tx.Commit()
}

// --- 속성 정의 ---------------------------------------------------------------

// AttrDefInput 은 속성 정의 등록 입력이다.
type AttrDefInput struct {
	Code         string   `json:"code"`
	Name         string   `json:"name"`
	DataType     string   `json:"data_type"`
	Dimension    string   `json:"dimension"`
	AllowedUnits []string `json:"allowed_units"`
	DecimalScale int      `json:"decimal_scale"`
	MinValue     *int64   `json:"min_value"`
	MaxValue     *int64   `json:"max_value"`
	EnumValues   []string `json:"enum_values"`
	Searchable   bool     `json:"searchable"`
	Comparable   bool     `json:"comparable"`
	Sortable     bool     `json:"sortable"`
	Description  string   `json:"description"`
}

func (in AttrDefInput) def(units *unit.Registry) (AttrDef, error) {
	d := AttrDef{Code: in.Code, Name: in.Name, DataType: DataType(in.DataType), AllowedUnits: in.AllowedUnits, DecimalScale: in.DecimalScale,
		EnumValues: in.EnumValues, Searchable: in.Searchable, Comparable: in.Comparable, Sortable: in.Sortable, Description: in.Description}
	if in.Dimension != "" {
		d.Dimension = sql.NullString{String: in.Dimension, Valid: true}
		if base, ok := units.BaseOf(in.Dimension); ok {
			d.BaseUnit = sql.NullString{String: base, Valid: true}
		}
	}
	if in.MinValue != nil {
		d.MinValue = sql.NullInt64{Int64: *in.MinValue, Valid: true}
	}
	if in.MaxValue != nil {
		d.MaxValue = sql.NullInt64{Int64: *in.MaxValue, Valid: true}
	}
	return d, d.Validate(units)
}

// CreateAttrDef 는 속성 정의를 등록한다(새 속성은 코드 변경 없이 추가한다).
func CreateAttrDef(ctx context.Context, db *sqlx.DB, units *unit.Registry, adminID int64, in AttrDefInput) (int64, error) {
	d, err := in.def(units)
	if err != nil {
		return 0, core.Invalid("%v", err)
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var id int64
	err = tx.GetContext(ctx, &id, `INSERT INTO attribute_definitions (code, name, data_type, dimension, base_unit, allowed_units, decimal_scale, min_value, max_value, enum_values, searchable, comparable, sortable, description)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14) RETURNING id`,
		d.Code, d.Name, d.DataType, d.Dimension, d.BaseUnit, nonNil(d.AllowedUnits), d.DecimalScale, d.MinValue, d.MaxValue, nonNil(d.EnumValues), d.Searchable, d.Comparable, d.Sortable, d.Description)
	if err != nil {
		if isUnique(err) {
			return 0, core.Conflict("같은 코드의 속성이 이미 있습니다")
		}
		return 0, err
	}
	if err := core.Audit(ctx, tx, adminID, "attribute.create", "attribute", id, nil, in); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// UpdateAttrDef 는 속성 정의의 이름·허용 단위·범위·표시 옵션을 수정한다.
// 이미 값이 저장된 속성은 코드, 자료형, 차원, 소수 자릿수를 바꿀 수 없다.
func UpdateAttrDef(ctx context.Context, db *sqlx.DB, units *unit.Registry, adminID, id int64, in AttrDefInput) error {
	d, err := in.def(units)
	if err != nil {
		return core.Invalid("%v", err)
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var before AttrDef
	if err := tx.GetContext(ctx, &before, `SELECT `+defCols+` FROM attribute_definitions WHERE id = $1 FOR UPDATE`, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return core.ErrNotFound
		}
		return err
	}
	var used int
	if err := tx.GetContext(ctx, &used, `SELECT count(*) FROM variant_attributes WHERE attribute_id = $1`, id); err != nil {
		return err
	}
	if used > 0 && (before.Code != d.Code || before.DataType != d.DataType || before.Dimension != d.Dimension || before.DecimalScale != d.DecimalScale) {
		return core.Invalid("값이 저장된 속성의 코드·자료형·단위 차원·소수 자릿수는 바꿀 수 없습니다")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE attribute_definitions SET code=$2, name=$3, data_type=$4, dimension=$5, base_unit=$6, allowed_units=$7, decimal_scale=$8, min_value=$9, max_value=$10,
		enum_values=$11, searchable=$12, comparable=$13, sortable=$14, description=$15 WHERE id=$1`,
		id, d.Code, d.Name, d.DataType, d.Dimension, d.BaseUnit, nonNil(d.AllowedUnits), d.DecimalScale, d.MinValue, d.MaxValue, nonNil(d.EnumValues), d.Searchable, d.Comparable, d.Sortable, d.Description); err != nil {
		if isUnique(err) {
			return core.Conflict("같은 코드의 속성이 이미 있습니다")
		}
		return err
	}
	if err := core.Audit(ctx, tx, adminID, "attribute.update", "attribute", id, before, in); err != nil {
		return err
	}
	return tx.Commit()
}

// ListAttrDefs 는 모든 속성 정의를 코드순으로 반환한다.
func ListAttrDefs(ctx context.Context, q sqlx.QueryerContext) ([]AttrDef, error) {
	var ds []AttrDef
	err := sqlx.SelectContext(ctx, q, &ds, `SELECT `+defCols+` FROM attribute_definitions ORDER BY code`)
	return ds, err
}

// nonNil 은 NULL 이 아닌 빈 배열을 보장한다(컬럼이 NOT NULL 이다).
func nonNil(v []string) any {
	if v == nil {
		v = []string{}
	}
	return pq.Array(v)
}
