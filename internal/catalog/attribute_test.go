package catalog

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/lib/pq"

	"searchproxy/internal/catalog/unit"
)

func ns(s string) sql.NullString { return sql.NullString{String: s, Valid: true} }
func ni(i int64) sql.NullInt64   { return sql.NullInt64{Int64: i, Valid: true} }

var u = unit.Default()

func volumeDef() AttrDef {
	return AttrDef{ID: 1, Code: "pack_volume", Name: "총용량", DataType: TypeInt, Dimension: ns("volume"), BaseUnit: ns("mL"),
		AllowedUnits: pq.StringArray{"mL", "L"}, MinValue: ni(1), MaxValue: ni(1_000_000)}
}

func TestParseInt(t *testing.T) {
	d := volumeDef()
	cases := []struct {
		in   RawValue
		want int64
		err  bool
	}{
		{RawValue{"500", "mL"}, 500, false},
		{RawValue{"500", ""}, 500, false},
		{RawValue{"2", "L"}, 2000, false},
		{RawValue{"1.5", "L"}, 1500, false},
		{RawValue{"0", "mL"}, 0, true},                   // 최소값 미만
		{RawValue{"2000", "L"}, 0, true},                 // 최대값 초과
		{RawValue{"-5", "mL"}, 0, true},                  // 음수
		{RawValue{"2", "kg"}, 0, true},                   // 다른 종류 단위
		{RawValue{"2", "TB"}, 0, true},                   // 허용되지 않은 단위
		{RawValue{"0.0004", "L"}, 0, true},               // 정밀도 초과
		{RawValue{"abc", "L"}, 0, true},                  //
		{RawValue{"", "L"}, 0, true},                     //
		{RawValue{"9999999999999999999", "mL"}, 0, true}, // 범위 초과
	}
	for _, c := range cases {
		v, err := d.Parse(u, c.in)
		if c.err != (err != nil) || (!c.err && *v.Int != c.want) {
			t.Errorf("%+v: %v %v", c.in, v, err)
		}
		if err != nil && !errors.Is(err, ErrInvalidValue) {
			t.Errorf("%+v: 오류 종류 %v", c.in, err)
		}
	}
}

func TestParseTypes(t *testing.T) {
	dec := AttrDef{Code: "screen", Name: "화면", DataType: TypeDecimal, Dimension: ns("length"), BaseUnit: ns("mm"), AllowedUnits: pq.StringArray{"mm", "cm"}, DecimalScale: 1}
	v, err := dec.Parse(u, RawValue{"68.5", "cm"}) // 685 mm → 스케일 1 → 6850
	if err != nil || *v.Int != 6850 {
		t.Fatalf("decimal: %v %v", v, err)
	}
	if got := dec.Format(u, v, ""); got != "685.0mm" {
		t.Fatalf("format %q", got)
	}
	if _, err := dec.Parse(u, RawValue{"0.01", "mm"}); err == nil {
		t.Fatal("스케일 초과 정밀도")
	}
	enum := AttrDef{Code: "iface", Name: "인터페이스", DataType: TypeEnum, EnumValues: pq.StringArray{"NVMe", "SATA"}}
	if v, err := enum.Parse(u, RawValue{Value: "NVMe"}); err != nil || *v.Str != "NVMe" {
		t.Fatal(err)
	}
	if _, err := enum.Parse(u, RawValue{Value: "IDE"}); err == nil {
		t.Fatal("enum 외 값")
	}
	str := AttrDef{Code: "model", Name: "모델", DataType: TypeString}
	if _, err := str.Parse(u, RawValue{Value: "  "}); err == nil {
		t.Fatal("빈 문자열")
	}
	long := make([]rune, 201)
	for i := range long {
		long[i] = '가'
	}
	if _, err := str.Parse(u, RawValue{Value: string(long)}); err == nil {
		t.Fatal("길이 초과")
	}
	b := AttrDef{Code: "b", Name: "b", DataType: TypeBool}
	if v, err := b.Parse(u, RawValue{Value: "true"}); err != nil || !*v.Bool {
		t.Fatal("bool")
	}
	if _, err := b.Parse(u, RawValue{Value: "maybe"}); err == nil {
		t.Fatal("bool 오류")
	}
	dt := AttrDef{Code: "d", Name: "d", DataType: TypeDate}
	if _, err := dt.Parse(u, RawValue{Value: "2026-02-30"}); err == nil {
		t.Fatal("없는 날짜")
	}
	if v, err := dt.Parse(u, RawValue{Value: "2026-12-23"}); err != nil || v.Date.Day() != 23 {
		t.Fatal(err)
	}
}

func TestDefValidate(t *testing.T) {
	good := volumeDef()
	if err := good.Validate(u); err != nil {
		t.Fatal(err)
	}
	bad := []AttrDef{
		{Code: "Bad-Code", Name: "x", DataType: TypeString},
		{Code: "x", Name: "", DataType: TypeString},
		{Code: "x", Name: "x", DataType: TypeInt},                                             // 차원 없음
		{Code: "x", Name: "x", DataType: TypeInt, Dimension: ns("nope")},                      // 알 수 없는 차원
		{Code: "x", Name: "x", DataType: TypeInt, Dimension: ns("volume"), BaseUnit: ns("L")}, // 기본 단위 아님
		{Code: "x", Name: "x", DataType: TypeInt, Dimension: ns("volume"), AllowedUnits: pq.StringArray{"kg"}},
		{Code: "x", Name: "x", DataType: TypeInt, Dimension: ns("volume"), DecimalScale: 2},
		{Code: "x", Name: "x", DataType: TypeInt, Dimension: ns("volume"), MinValue: ni(5), MaxValue: ni(1)},
		{Code: "x", Name: "x", DataType: TypeEnum},
		{Code: "x", Name: "x", DataType: "blob"},
	}
	for i, d := range bad {
		if err := d.Validate(u); err == nil {
			t.Errorf("case %d: 오류여야 함", i)
		}
	}
}

func TestValidateSet(t *testing.T) {
	defs := []CategoryAttr{
		{AttrDef: volumeDef(), Required: true},
		{AttrDef: AttrDef{ID: 2, Code: "brand", Name: "제조사", DataType: TypeString}, Required: false},
	}
	vals, err := ValidateSet(u, defs, map[string]RawValue{"pack_volume": {"20", "L"}, "brand": {"삼다수", ""}})
	if err != nil || *vals[1].Int != 20000 || *vals[2].Str != "삼다수" {
		t.Fatalf("%v %v", vals, err)
	}
	if _, err := ValidateSet(u, defs, map[string]RawValue{"brand": {"x", ""}}); !errors.Is(err, ErrMissingRequired) {
		t.Fatalf("필수 누락: %v", err)
	}
	if _, err := ValidateSet(u, defs, map[string]RawValue{"pack_volume": {"", ""}}); !errors.Is(err, ErrMissingRequired) {
		t.Fatalf("빈 필수: %v", err)
	}
	if _, err := ValidateSet(u, defs, map[string]RawValue{"pack_volume": {"20", "L"}, "color": {"red", ""}}); !errors.Is(err, ErrUnknownAttr) {
		t.Fatalf("정의 없는 속성: %v", err)
	}
	if _, err := ValidateSet(u, defs, map[string]RawValue{"pack_volume": {"20", "kg"}}); !errors.Is(err, ErrInvalidValue) {
		t.Fatalf("단위 오류: %v", err)
	}
}

func TestCompileConditions(t *testing.T) {
	defs := map[string]AttrDef{
		"pack_volume": volumeDef(),
		"iface":       {ID: 3, Code: "iface", Name: "i", DataType: TypeEnum, EnumValues: pq.StringArray{"NVMe", "SATA"}},
		"model":       {ID: 4, Code: "model", Name: "m", DataType: TypeString},
	}
	cs, err := Compile(u, defs, []Condition{{Attr: "pack_volume", Op: OpGte, Value: "2", Unit: "L"}, {Attr: "iface", Op: OpIn, Value: "NVMe,SATA"}})
	if err != nil || cs[0].Ints[0] != 2000 || len(cs[1].Strs) != 2 {
		t.Fatalf("%+v %v", cs, err)
	}
	clause, args := SQL("v", cs, 5)
	if len(args) != 4 || clause == "" {
		t.Fatalf("%q %v", clause, args)
	}
	for _, bad := range []Condition{
		{Attr: "nope", Op: OpEq, Value: "1"},
		{Attr: "pack_volume", Op: "like", Value: "1"},
		{Attr: "model", Op: OpGte, Value: "a"},
		{Attr: "iface", Op: OpEq, Value: "IDE"},
		{Attr: "pack_volume", Op: OpEq, Value: "2", Unit: "kg"},
	} {
		if _, err := Compile(u, defs, []Condition{bad}); !errors.Is(err, ErrInvalidCondition) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	if c, a := SQL("v", nil, 1); c != "" || a != nil {
		t.Fatal("조건 없음")
	}
}
