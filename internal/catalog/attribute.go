// Package catalog 는 상품군별 속성 정의와 속성값 검증, 속성 조건 검색을 담당한다.
//
// 속성은 타입 컬럼 EAV(attribute_definitions + variant_attributes)로 저장한다. 값은 항상
// 기본 단위의 int64(고정소수점은 decimal_scale 만큼 곱한 정수)이며, 입력은 허용 단위로 받아
// 정확한 정수 변환(catalog/unit)으로 바꾼다.
package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"

	"searchproxy/internal/catalog/unit"
)

// DataType 은 속성 자료형이다.
type DataType string

const (
	TypeInt     DataType = "int"
	TypeDecimal DataType = "decimal"
	TypeString  DataType = "string"
	TypeBool    DataType = "bool"
	TypeEnum    DataType = "enum"
	TypeDate    DataType = "date"
)

var (
	ErrInvalidValue    = errors.New("속성값이 올바르지 않습니다")
	ErrMissingRequired = errors.New("필수 속성이 없습니다")
	ErrUnknownAttr     = errors.New("알 수 없는 속성입니다")
)

var codeRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// AttrDef 는 속성 정의다.
type AttrDef struct {
	ID           int64          `db:"id"`
	Code         string         `db:"code"`
	Name         string         `db:"name"`
	DataType     DataType       `db:"data_type"`
	Dimension    sql.NullString `db:"dimension"`
	BaseUnit     sql.NullString `db:"base_unit"`
	AllowedUnits pq.StringArray `db:"allowed_units"`
	DecimalScale int            `db:"decimal_scale"`
	MinValue     sql.NullInt64  `db:"min_value"`
	MaxValue     sql.NullInt64  `db:"max_value"`
	EnumValues   pq.StringArray `db:"enum_values"`
	Searchable   bool           `db:"searchable"`
	Comparable   bool           `db:"comparable"`
	Sortable     bool           `db:"sortable"`
	Description  string         `db:"description"`
}

// CategoryAttr 는 상품군에 연결된 속성이다.
type CategoryAttr struct {
	AttrDef
	Required     bool `db:"required"`
	DisplayOrder int  `db:"display_order"`
}

// Value 는 검증을 마친 속성값이다. 자료형에 맞는 필드 하나만 채워진다.
type Value struct {
	Int  *int64
	Str  *string
	Bool *bool
	Date *time.Time
}

// RawValue 는 운영자가 입력한 값이다. Unit 이 비어 있으면 기본 단위로 본다.
type RawValue struct {
	Value string
	Unit  string
}

// Validate 는 정의 자체가 올바른지 검사한다.
func (d AttrDef) Validate(units *unit.Registry) error {
	if !codeRe.MatchString(d.Code) {
		return fmt.Errorf("속성 코드는 영문 소문자로 시작하는 소문자·숫자·밑줄이어야 합니다: %q", d.Code)
	}
	if strings.TrimSpace(d.Name) == "" {
		return errors.New("속성 이름이 필요합니다")
	}
	switch d.DataType {
	case TypeInt, TypeDecimal:
		if !d.Dimension.Valid {
			return errors.New("숫자형 속성은 단위 차원이 필요합니다")
		}
		base, ok := units.BaseOf(d.Dimension.String)
		if !ok {
			return fmt.Errorf("알 수 없는 단위 차원: %s", d.Dimension.String)
		}
		if d.BaseUnit.Valid && d.BaseUnit.String != base {
			return fmt.Errorf("기본 단위는 차원의 기본 단위(%s)여야 합니다", base)
		}
		for _, u := range d.AllowedUnits {
			dim, err := units.Dimension(u)
			if err != nil || dim != d.Dimension.String {
				return fmt.Errorf("허용 단위 %q 가 차원 %s 에 속하지 않습니다", u, d.Dimension.String)
			}
		}
		if d.DataType == TypeInt && d.DecimalScale != 0 {
			return errors.New("정수 속성은 소수 자릿수를 가질 수 없습니다")
		}
		if d.DecimalScale < 0 || d.DecimalScale > 9 {
			return errors.New("소수 자릿수는 0~9 입니다")
		}
		if d.MinValue.Valid && d.MaxValue.Valid && d.MinValue.Int64 > d.MaxValue.Int64 {
			return errors.New("최소값이 최대값보다 큽니다")
		}
	case TypeEnum:
		if len(d.EnumValues) == 0 {
			return errors.New("선택 가능 값이 필요합니다")
		}
	case TypeString, TypeBool, TypeDate:
	default:
		return fmt.Errorf("지원하지 않는 자료형: %q", d.DataType)
	}
	return nil
}

func (d AttrDef) baseUnit() string {
	if d.BaseUnit.Valid {
		return d.BaseUnit.String
	}
	return ""
}

// Parse 는 입력값을 자료형·단위·범위에 맞게 검증하고 저장 값으로 바꾼다.
func (d AttrDef) Parse(units *unit.Registry, raw RawValue) (Value, error) {
	bad := func(format string, a ...any) (Value, error) {
		return Value{}, fmt.Errorf("%w: %s: %s", ErrInvalidValue, d.Code, fmt.Sprintf(format, a...))
	}
	s := strings.TrimSpace(raw.Value)
	if s == "" {
		return bad("값이 비어 있습니다")
	}
	switch d.DataType {
	case TypeInt, TypeDecimal:
		code := raw.Unit
		if code == "" {
			code = d.baseUnit()
		}
		if code != d.baseUnit() {
			ok := false
			for _, u := range d.AllowedUnits {
				if u == code {
					ok = true
				}
			}
			if !ok {
				return bad("허용되지 않는 단위 %q", code)
			}
		}
		dec, err := unit.ParseDecimal(s)
		if err != nil {
			return bad("%v", err)
		}
		var v int64
		if d.DataType == TypeInt {
			v, err = units.ToBase(dec, code)
		} else {
			v, err = units.ToScaled(dec, code, d.DecimalScale)
		}
		if err != nil {
			return bad("%v", err)
		}
		if d.MinValue.Valid && v < d.MinValue.Int64 || d.MaxValue.Valid && v > d.MaxValue.Int64 {
			return bad("허용 범위를 벗어났습니다")
		}
		return Value{Int: &v}, nil
	case TypeString:
		if utf8.RuneCountInString(s) > 200 {
			return bad("200자를 넘을 수 없습니다")
		}
		return Value{Str: &s}, nil
	case TypeEnum:
		for _, e := range d.EnumValues {
			if e == s {
				return Value{Str: &s}, nil
			}
		}
		return bad("선택 가능 값이 아닙니다: %q", s)
	case TypeBool:
		b, err := strconv.ParseBool(strings.ToLower(s))
		if err != nil {
			return bad("true/false 여야 합니다")
		}
		return Value{Bool: &b}, nil
	case TypeDate:
		t, err := time.Parse("2006-01-02", s)
		if err != nil {
			return bad("YYYY-MM-DD 형식이어야 합니다")
		}
		return Value{Date: &t}, nil
	}
	return bad("지원하지 않는 자료형")
}

// Format 은 저장 값을 표시용 문자열로 바꾼다. unitCode 가 비어 있으면 기본 단위로 표시한다.
func (d AttrDef) Format(units *unit.Registry, v Value, unitCode string) string {
	switch {
	case v.Int != nil && d.DataType == TypeDecimal:
		return scaledString(*v.Int, d.DecimalScale) + d.baseUnit()
	case v.Int != nil:
		if unitCode == "" {
			unitCode = d.displayUnit(units, *v.Int)
		}
		if s, err := units.Format(*v.Int, unitCode); err == nil {
			return s
		}
		return strconv.FormatInt(*v.Int, 10) + d.baseUnit()
	case v.Str != nil:
		return *v.Str
	case v.Bool != nil:
		if *v.Bool {
			return "예"
		}
		return "아니오"
	case v.Date != nil:
		return v.Date.Format("2006-01-02")
	}
	return ""
}

// displayUnit 은 허용 단위 중 값이 1 이상이 되는 가장 큰 단위를 고른다(예: 2,000,000,000,000B → TB). 없으면 기본 단위.
func (d AttrDef) displayUnit(units *unit.Registry, base int64) string {
	best, bestFactor := d.baseUnit(), int64(1)
	for _, c := range d.AllowedUnits {
		u, ok := units.Get(c)
		if !ok || u.Den != 1 || u.Num <= bestFactor || base < u.Num {
			continue
		}
		if _, err := units.Format(base, c); err == nil {
			best, bestFactor = c, u.Num
		}
	}
	return best
}

func scaledString(v int64, scale int) string {
	s := strconv.FormatInt(v, 10)
	if scale == 0 {
		return s
	}
	neg := strings.HasPrefix(s, "-")
	if neg {
		s = s[1:]
	}
	for len(s) <= scale {
		s = "0" + s
	}
	s = s[:len(s)-scale] + "." + s[len(s)-scale:]
	if neg {
		s = "-" + s
	}
	return s
}

// ValidateSet 은 상품군의 속성 정의에 대해 입력 전체를 검증한다.
// 필수 속성 누락과 정의에 없는 속성은 오류이며, 통과하면 속성 ID 별 저장 값을 반환한다.
func ValidateSet(units *unit.Registry, defs []CategoryAttr, in map[string]RawValue) (map[int64]Value, error) {
	byCode := map[string]CategoryAttr{}
	for _, d := range defs {
		byCode[d.Code] = d
	}
	for code := range in {
		if _, ok := byCode[code]; !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnknownAttr, code)
		}
	}
	out := map[int64]Value{}
	var missing []string
	for _, d := range defs {
		raw, ok := in[d.Code]
		if !ok || strings.TrimSpace(raw.Value) == "" {
			if d.Required {
				missing = append(missing, d.Code)
			}
			continue
		}
		v, err := d.AttrDef.Parse(units, raw)
		if err != nil {
			return nil, err
		}
		out[d.ID] = v
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%w: %s", ErrMissingRequired, strings.Join(missing, ", "))
	}
	return out, nil
}

// --- 저장소 ----------------------------------------------------------------

const defCols = `id, code, name, data_type, dimension, base_unit, allowed_units, decimal_scale, min_value, max_value, enum_values, searchable, comparable, sortable, description`

// DefsByCode 는 모든 속성 정의를 코드로 반환한다.
func DefsByCode(ctx context.Context, q sqlx.QueryerContext) (map[string]AttrDef, error) {
	var ds []AttrDef
	if err := sqlx.SelectContext(ctx, q, &ds, `SELECT `+defCols+` FROM attribute_definitions ORDER BY id`); err != nil {
		return nil, err
	}
	m := make(map[string]AttrDef, len(ds))
	for _, d := range ds {
		m[d.Code] = d
	}
	return m, nil
}

// CategoryAttrs 는 상품군에 연결된 속성을 표시 순서대로 반환한다.
func CategoryAttrs(ctx context.Context, q sqlx.QueryerContext, categoryID int64) ([]CategoryAttr, error) {
	var out []CategoryAttr
	err := sqlx.SelectContext(ctx, q, &out, `SELECT a.id, a.code, a.name, a.data_type, a.dimension, a.base_unit, a.allowed_units, a.decimal_scale,
		a.min_value, a.max_value, a.enum_values, a.searchable, a.comparable, a.sortable, a.description, ca.required, ca.display_order
		FROM category_attributes ca JOIN attribute_definitions a ON a.id = ca.attribute_id
		WHERE ca.category_id = $1 ORDER BY ca.display_order, a.id`, categoryID)
	return out, err
}

// SaveValues 는 변형의 속성값을 저장한다(기존 값은 대체). tx 안에서 호출한다.
func SaveValues(ctx context.Context, tx sqlx.ExtContext, variantID int64, vals map[int64]Value) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM variant_attributes WHERE variant_id = $1`, variantID); err != nil {
		return err
	}
	for attr, v := range vals {
		if _, err := tx.ExecContext(ctx, `INSERT INTO variant_attributes (variant_id, attribute_id, int_value, str_value, bool_value, date_value)
			VALUES ($1,$2,$3,$4,$5,$6)`, variantID, attr, v.Int, v.Str, v.Bool, v.Date); err != nil {
			return err
		}
	}
	return nil
}

// VariantValues 는 변형들의 속성값을 변형 ID → 속성 코드 → 값으로 반환한다.
func VariantValues(ctx context.Context, q sqlx.QueryerContext, variantIDs []int64) (map[int64]map[string]Value, error) {
	out := map[int64]map[string]Value{}
	if len(variantIDs) == 0 {
		return out, nil
	}
	rows, err := q.QueryxContext(ctx, `SELECT va.variant_id, a.code, va.int_value, va.str_value, va.bool_value, va.date_value
		FROM variant_attributes va JOIN attribute_definitions a ON a.id = va.attribute_id WHERE va.variant_id = ANY($1)`, pq.Array(variantIDs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var vid int64
		var code string
		var iv sql.NullInt64
		var sv sql.NullString
		var bv sql.NullBool
		var dv sql.NullTime
		if err := rows.Scan(&vid, &code, &iv, &sv, &bv, &dv); err != nil {
			return nil, err
		}
		var v Value
		if iv.Valid {
			v.Int = &iv.Int64
		}
		if sv.Valid {
			v.Str = &sv.String
		}
		if bv.Valid {
			v.Bool = &bv.Bool
		}
		if dv.Valid {
			v.Date = &dv.Time
		}
		if out[vid] == nil {
			out[vid] = map[string]Value{}
		}
		out[vid][code] = v
	}
	return out, rows.Err()
}
