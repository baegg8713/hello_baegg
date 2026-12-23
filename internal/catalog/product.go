package catalog

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jmoiron/sqlx"

	"searchproxy/internal/catalog/unit"
	"searchproxy/internal/core"
)

// ProductRow 는 상품 목록 한 줄이다.
type ProductRow struct {
	ID         int64  `db:"id"`
	CategoryID int64  `db:"category_id"`
	Category   string `db:"category"`
	Name       string `db:"name"`
	Brand      string `db:"brand"`
	Active     bool   `db:"active"`
	Variants   int    `db:"variants"`
	Offers     int    `db:"offers"`
}

// ProductFilter 는 상품 검색 조건이다.
type ProductFilter struct {
	Q          string
	CategoryID int64
	Active     *bool
	Page       core.PageReq
}

// SearchProducts 는 상품을 이름·상품군·활성 여부로 검색한다.
func SearchProducts(ctx context.Context, q sqlx.QueryerContext, f ProductFilter) (core.Paged[ProductRow], error) {
	f.Page = f.Page.Normalize()
	active := any(nil)
	if f.Active != nil {
		active = *f.Active
	}
	where := ` WHERE ($1 = '' OR p.name ILIKE '%' || $1 || '%' OR p.brand ILIKE '%' || $1 || '%') AND ($2 = 0 OR p.category_id = $2) AND ($3::boolean IS NULL OR p.active = $3)`
	args := []any{escapeLike(f.Q), f.CategoryID, active}
	out := core.Paged[ProductRow]{Page: f.Page.Page, PerPage: f.Page.PerPage}
	if err := sqlx.GetContext(ctx, q, &out.Total, `SELECT count(*) FROM products p`+where, args...); err != nil {
		return out, err
	}
	err := sqlx.SelectContext(ctx, q, &out.Items, `SELECT p.id, p.category_id, c.name AS category, p.name, p.brand, p.active,
		(SELECT count(*) FROM variants v WHERE v.product_id = p.id) AS variants,
		(SELECT count(*) FROM offers o JOIN variants v ON v.id = o.variant_id WHERE v.product_id = p.id) AS offers
		FROM products p JOIN categories c ON c.id = p.category_id`+where+` ORDER BY p.id DESC LIMIT $4 OFFSET $5`,
		append(args, f.Page.Limit(), f.Page.Offset())...)
	return out, err
}

// escapeLike 는 LIKE 패턴의 특수 문자를 이스케이프한다.
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.TrimSpace(s))
}

// EscapeLike 는 다른 패키지의 검색 쿼리에서도 쓸 수 있게 공개한다.
func EscapeLike(s string) string { return escapeLike(s) }

// ProductInput 은 상품 등록·수정 입력이다.
type ProductInput struct {
	CategoryID int64  `json:"category_id" db:"category_id"`
	Name       string `json:"name" db:"name"`
	Brand      string `json:"brand" db:"brand"`
}

func (in ProductInput) validate() error {
	if strings.TrimSpace(in.Name) == "" || utf8.RuneCountInString(in.Name) > 120 {
		return core.Invalid("상품명이 필요합니다(120자 이하)")
	}
	if utf8.RuneCountInString(in.Brand) > 60 {
		return core.Invalid("제조사는 60자 이하여야 합니다")
	}
	return nil
}

// CreateProduct 는 상품을 등록한다.
func CreateProduct(ctx context.Context, db *sqlx.DB, adminID int64, in ProductInput) (int64, error) {
	if err := in.validate(); err != nil {
		return 0, err
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var n int
	if err := tx.GetContext(ctx, &n, `SELECT count(*) FROM categories WHERE id = $1 AND active`, in.CategoryID); err != nil || n == 0 {
		return 0, core.Invalid("상품군을 찾을 수 없습니다")
	}
	var id int64
	if err := tx.GetContext(ctx, &id, `INSERT INTO products (category_id, name, brand) VALUES ($1,$2,$3) RETURNING id`, in.CategoryID, strings.TrimSpace(in.Name), in.Brand); err != nil {
		if isUnique(err) {
			return 0, core.Conflict("같은 상품군에 같은 이름의 상품이 이미 있습니다")
		}
		return 0, err
	}
	if err := core.Audit(ctx, tx, adminID, "product.create", "product", id, nil, in); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// UpdateProduct 는 상품 이름·제조사를 수정한다(상품군은 바꿀 수 없다).
func UpdateProduct(ctx context.Context, db *sqlx.DB, adminID, id int64, in ProductInput, now time.Time) error {
	if err := in.validate(); err != nil {
		return err
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var before ProductInput
	if err := tx.GetContext(ctx, &before, `SELECT category_id, name, brand FROM products WHERE id = $1 FOR UPDATE`, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return core.ErrNotFound
		}
		return err
	}
	if in.CategoryID != 0 && in.CategoryID != before.CategoryID {
		return core.Invalid("상품의 상품군은 바꿀 수 없습니다")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE products SET name=$2, brand=$3 WHERE id=$1`, id, strings.TrimSpace(in.Name), in.Brand); err != nil {
		if isUnique(err) {
			return core.Conflict("같은 상품군에 같은 이름의 상품이 이미 있습니다")
		}
		return err
	}
	if err := core.Audit(ctx, tx, adminID, "product.update", "product", id, before, in); err != nil {
		return err
	}
	if err := core.Enqueue(ctx, tx, "page.refresh", map[string]int64{"product_id": id}, now); err != nil {
		return err
	}
	return tx.Commit()
}

// SetProductActive 는 상품을 비활성화하거나 다시 켠다(물리 삭제는 하지 않는다).
func SetProductActive(ctx context.Context, db *sqlx.DB, adminID, id int64, active bool, now time.Time) error {
	return setActive(ctx, db, adminID, "products", "product", id, active, now)
}

// SetVariantActive 는 규격을 비활성화하거나 다시 켠다.
func SetVariantActive(ctx context.Context, db *sqlx.DB, adminID, id int64, active bool, now time.Time) error {
	return setActive(ctx, db, adminID, "variants", "variant", id, active, now)
}

func setActive(ctx context.Context, db *sqlx.DB, adminID int64, table, entity string, id int64, active bool, now time.Time) error {
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var cur bool
	if err := tx.GetContext(ctx, &cur, `SELECT active FROM `+table+` WHERE id = $1 FOR UPDATE`, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return core.ErrNotFound
		}
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE `+table+` SET active = $2 WHERE id = $1`, id, active); err != nil {
		return err
	}
	if err := core.Audit(ctx, tx, adminID, entity+".set_active", entity, id, map[string]bool{"active": cur}, map[string]bool{"active": active}); err != nil {
		return err
	}
	if err := core.Enqueue(ctx, tx, "page.refresh", map[string]int64{entity + "_id": id}, now); err != nil {
		return err
	}
	return tx.Commit()
}

// --- 규격 ----------------------------------------------------------------

// AttrDisplay 는 규격 속성의 표시 정보다.
type AttrDisplay struct {
	Code, Name, Text string
}

// VariantRow 는 규격 목록 한 줄이다.
type VariantRow struct {
	ID        int64         `db:"id"`
	ProductID int64         `db:"product_id"`
	Label     string        `db:"label"`
	Active    bool          `db:"active"`
	Offers    int           `db:"offers"`
	Attrs     []AttrDisplay `db:"-"`
}

// ListVariants 는 상품의 규격과 속성값을 반환한다.
func ListVariants(ctx context.Context, q sqlx.QueryerContext, units *unit.Registry, productID int64) ([]VariantRow, error) {
	var vs []VariantRow
	if err := sqlx.SelectContext(ctx, q, &vs, `SELECT v.id, v.product_id, v.label, v.active, (SELECT count(*) FROM offers o WHERE o.variant_id = v.id) AS offers
		FROM variants v WHERE v.product_id = $1 ORDER BY v.id`, productID); err != nil {
		return nil, err
	}
	if len(vs) == 0 {
		return vs, nil
	}
	ids := make([]int64, len(vs))
	for i, v := range vs {
		ids[i] = v.ID
	}
	vals, err := VariantValues(ctx, q, ids)
	if err != nil {
		return nil, err
	}
	defs, err := DefsByCode(ctx, q)
	if err != nil {
		return nil, err
	}
	for i := range vs {
		var codes []string
		for c := range vals[vs[i].ID] {
			codes = append(codes, c)
		}
		sortStrings(codes)
		for _, c := range codes {
			d := defs[c]
			vs[i].Attrs = append(vs[i].Attrs, AttrDisplay{Code: c, Name: d.Name, Text: d.Format(units, vals[vs[i].ID][c], "")})
		}
	}
	return vs, nil
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// VariantInput 은 규격 등록·수정 입력이다.
type VariantInput struct {
	Label string              `json:"label"`
	Attrs map[string]RawValue `json:"attrs"`
}

// CreateVariant 는 규격을 만들고 상품군 속성 정의로 값을 검증해 저장한다.
func CreateVariant(ctx context.Context, db *sqlx.DB, units *unit.Registry, adminID, productID int64, in VariantInput) (int64, error) {
	if strings.TrimSpace(in.Label) == "" || utf8.RuneCountInString(in.Label) > 100 {
		return 0, core.Invalid("규격 이름이 필요합니다(100자 이하)")
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var cat int64
	if err := tx.GetContext(ctx, &cat, `SELECT category_id FROM products WHERE id = $1 AND active`, productID); err != nil {
		return 0, core.Invalid("상품을 찾을 수 없습니다")
	}
	defs, err := CategoryAttrs(ctx, tx, cat)
	if err != nil {
		return 0, err
	}
	vals, err := ValidateSet(units, defs, in.Attrs)
	if err != nil {
		return 0, core.Invalid("%v", err)
	}
	var id int64
	if err := tx.GetContext(ctx, &id, `INSERT INTO variants (product_id, label) VALUES ($1,$2) RETURNING id`, productID, strings.TrimSpace(in.Label)); err != nil {
		if isUnique(err) {
			return 0, core.Conflict("같은 상품에 같은 이름의 규격이 이미 있습니다")
		}
		return 0, err
	}
	if err := SaveValues(ctx, tx, id, vals); err != nil {
		return 0, err
	}
	if err := core.Audit(ctx, tx, adminID, "variant.create", "variant", id, nil, in); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// UpdateVariant 는 규격 이름과 속성값을 수정한다. 속성은 전체를 다시 검증한다.
func UpdateVariant(ctx context.Context, db *sqlx.DB, units *unit.Registry, adminID, id int64, in VariantInput, now time.Time) error {
	if strings.TrimSpace(in.Label) == "" || utf8.RuneCountInString(in.Label) > 100 {
		return core.Invalid("규격 이름이 필요합니다(100자 이하)")
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var row struct {
		Label    string `db:"label"`
		Category int64  `db:"category_id"`
	}
	if err := tx.GetContext(ctx, &row, `SELECT v.label, p.category_id FROM variants v JOIN products p ON p.id = v.product_id WHERE v.id = $1 FOR UPDATE OF v`, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return core.ErrNotFound
		}
		return err
	}
	defs, err := CategoryAttrs(ctx, tx, row.Category)
	if err != nil {
		return err
	}
	vals, err := ValidateSet(units, defs, in.Attrs)
	if err != nil {
		return core.Invalid("%v", err)
	}
	before, err := VariantValues(ctx, tx, []int64{id})
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE variants SET label = $2 WHERE id = $1`, id, strings.TrimSpace(in.Label)); err != nil {
		if isUnique(err) {
			return core.Conflict("같은 상품에 같은 이름의 규격이 이미 있습니다")
		}
		return err
	}
	if err := SaveValues(ctx, tx, id, vals); err != nil {
		return err
	}
	if err := core.Audit(ctx, tx, adminID, "variant.update", "variant", id, map[string]any{"label": row.Label, "attrs": before[id]}, in); err != nil {
		return err
	}
	// 규격이 바뀌면 이 규격을 쓰는 질문의 결과가 달라질 수 있다.
	if err := core.Enqueue(ctx, tx, "page.refresh", map[string]int64{"variant_id": id}, now); err != nil {
		return err
	}
	return tx.Commit()
}

// AddCompat 는 두 규격 사이의 호환 근거를 등록한다. 근거 문구와 확인일이 없으면 등록할 수 없다.
func AddCompat(ctx context.Context, db *sqlx.DB, adminID, variantID, otherID int64, relation, evidence string, confirmed time.Time, now time.Time) error {
	if strings.TrimSpace(evidence) == "" {
		return core.Invalid("호환 근거가 필요합니다")
	}
	if !slugRe.MatchString(strings.ReplaceAll(relation, "_", "-")) {
		return core.Invalid("관계 코드가 올바르지 않습니다")
	}
	if variantID == otherID {
		return core.Invalid("같은 규격끼리는 호환 관계를 만들 수 없습니다")
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO variant_compat (variant_id, other_variant_id, relation, evidence, confirmed_on) VALUES ($1,$2,$3,$4,$5)
		ON CONFLICT (variant_id, other_variant_id, relation) DO UPDATE SET evidence = EXCLUDED.evidence, confirmed_on = EXCLUDED.confirmed_on`,
		variantID, otherID, relation, strings.TrimSpace(evidence), confirmed); err != nil {
		return core.Invalid("규격을 찾을 수 없습니다")
	}
	if err := core.Audit(ctx, tx, adminID, "compat.set", "variant", variantID, nil, map[string]any{"other": otherID, "relation": relation, "evidence": evidence}); err != nil {
		return err
	}
	if err := core.Enqueue(ctx, tx, "page.refresh", map[string]int64{"variant_id": variantID}, now); err != nil {
		return err
	}
	return tx.Commit()
}
