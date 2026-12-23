package catalog

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"searchproxy/internal/catalog/unit"
)

// 조건 연산자.
const (
	OpEq  = "eq"
	OpGte = "gte"
	OpLte = "lte"
	OpIn  = "in" // Value 는 쉼표로 구분한 목록
)

// Condition 은 질문이 거는 속성 조건이다(JSON 으로 compare_pages.conditions 에 저장).
type Condition struct {
	Attr  string `json:"attr"`
	Op    string `json:"op"`
	Value string `json:"value"`
	Unit  string `json:"unit,omitempty"`
}

var ErrInvalidCondition = errors.New("속성 조건이 올바르지 않습니다")

// Compiled 는 정의와 단위를 반영해 검증을 마친 조건이다.
type Compiled struct {
	Cond Condition
	Def  AttrDef
	Ints []int64
	Strs []string
	Bool *bool
	Date *time.Time
}

// Compile 은 조건을 검증하고 비교용 값으로 변환한다.
func Compile(units *unit.Registry, defs map[string]AttrDef, conds []Condition) ([]Compiled, error) {
	var out []Compiled
	for _, c := range conds {
		d, ok := defs[c.Attr]
		if !ok {
			return nil, fmt.Errorf("%w: 알 수 없는 속성 %q", ErrInvalidCondition, c.Attr)
		}
		if c.Op != OpEq && c.Op != OpGte && c.Op != OpLte && c.Op != OpIn {
			return nil, fmt.Errorf("%w: 연산자 %q", ErrInvalidCondition, c.Op)
		}
		if (c.Op == OpGte || c.Op == OpLte) && d.DataType != TypeInt && d.DataType != TypeDecimal && d.DataType != TypeDate {
			return nil, fmt.Errorf("%w: %s 에는 범위 조건을 쓸 수 없습니다", ErrInvalidCondition, c.Attr)
		}
		cc := Compiled{Cond: c, Def: d}
		values := []string{c.Value}
		if c.Op == OpIn {
			values = strings.Split(c.Value, ",")
		}
		for _, raw := range values {
			v, err := d.Parse(units, RawValue{Value: strings.TrimSpace(raw), Unit: c.Unit})
			if err != nil {
				// 조건 값은 속성 허용 범위 밖이어도 되므로 범위 오류만 따로 허용하지 않고 그대로 오류로 본다.
				return nil, fmt.Errorf("%w: %v", ErrInvalidCondition, err)
			}
			switch {
			case v.Int != nil:
				cc.Ints = append(cc.Ints, *v.Int)
			case v.Str != nil:
				cc.Strs = append(cc.Strs, *v.Str)
			case v.Bool != nil:
				cc.Bool = v.Bool
			case v.Date != nil:
				cc.Date = v.Date
			}
		}
		out = append(out, cc)
	}
	return out, nil
}

// SQL 은 변형 테이블 별칭 alias 에 대한 EXISTS 절들을 만든다. 인자 번호는 startArg 부터 시작한다.
func SQL(alias string, cs []Compiled, startArg int) (clause string, args []any) {
	var parts []string
	n := startArg
	for _, c := range cs {
		sub := fmt.Sprintf("EXISTS (SELECT 1 FROM variant_attributes va JOIN attribute_definitions ad ON ad.id = va.attribute_id WHERE va.variant_id = %s.id AND ad.code = $%d", alias, n)
		args = append(args, c.Def.Code)
		n++
		col := "va.int_value"
		switch c.Def.DataType {
		case TypeString, TypeEnum:
			col = "va.str_value"
		case TypeBool:
			col = "va.bool_value"
		case TypeDate:
			col = "va.date_value"
		}
		var val any
		switch {
		case len(c.Ints) > 0:
			if c.Cond.Op == OpIn {
				sub += fmt.Sprintf(" AND %s = ANY($%d::bigint[])", col, n)
				val = intArray(c.Ints)
			} else {
				sub += fmt.Sprintf(" AND %s %s $%d", col, sqlOp(c.Cond.Op), n)
				val = c.Ints[0]
			}
		case len(c.Strs) > 0:
			if c.Cond.Op == OpIn {
				sub += fmt.Sprintf(" AND %s = ANY($%d::text[])", col, n)
				val = strArray(c.Strs)
			} else {
				sub += fmt.Sprintf(" AND %s = $%d", col, n)
				val = c.Strs[0]
			}
		case c.Bool != nil:
			sub += fmt.Sprintf(" AND %s = $%d", col, n)
			val = *c.Bool
		case c.Date != nil:
			sub += fmt.Sprintf(" AND %s %s $%d", col, sqlOp(c.Cond.Op), n)
			val = *c.Date
		}
		args = append(args, val)
		n++
		parts = append(parts, sub+")")
	}
	if len(parts) == 0 {
		return "", nil
	}
	return " AND " + strings.Join(parts, " AND "), args
}

func sqlOp(op string) string {
	switch op {
	case OpGte:
		return ">="
	case OpLte:
		return "<="
	}
	return "="
}

// intArray, strArray 는 PostgreSQL 배열 리터럴로 바꾼다(드라이버 독립).
func intArray(v []int64) string {
	s := make([]string, len(v))
	for i, x := range v {
		s[i] = strconv.FormatInt(x, 10)
	}
	return "{" + strings.Join(s, ",") + "}"
}

func strArray(v []string) string {
	s := make([]string, len(v))
	for i, x := range v {
		s[i] = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(x) + `"`
	}
	return "{" + strings.Join(s, ",") + "}"
}
