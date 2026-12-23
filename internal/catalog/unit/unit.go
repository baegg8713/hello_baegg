// Package unit 은 단위 정의와 정확한 정수 변환을 제공한다.
//
// 모든 변환은 정수 분수로만 계산하며 부동소수점을 쓰지 않는다.
// 같은 차원(dimension)의 단위끼리만 변환할 수 있다. 십진 데이터 단위(MB, GB, TB)와
// 이진 데이터 단위(MiB, GiB, TiB)는 서로 다른 차원이라 변환할 수 없다.
// 개·병·묶음·롤도 서로 다른 차원이다.
package unit

import (
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
)

var (
	ErrUnknownUnit   = errors.New("알 수 없는 단위입니다")
	ErrDimension     = errors.New("서로 다른 종류의 단위는 변환할 수 없습니다")
	ErrNotIntegral   = errors.New("기본 단위의 정수로 표현할 수 없습니다(정밀도 초과)")
	ErrOutOfRange    = errors.New("값의 범위를 벗어났습니다")
	ErrInvalidNumber = errors.New("숫자 형식이 올바르지 않습니다")
	maxDecimalDigits = 9
)

// Unit 은 한 단위의 정의다. 1 Unit = Num/Den 기본 단위.
type Unit struct {
	Code      string
	Name      string
	Dimension string
	Num, Den  int64
	Base      bool // 이 차원의 기본 단위인가
}

// Registry 는 단위 모음이다.
type Registry struct {
	units map[string]Unit
	base  map[string]string // 차원 → 기본 단위 코드
}

// New 는 단위 목록으로 레지스트리를 만든다. 차원마다 기본 단위가 하나여야 한다.
func New(units []Unit) (*Registry, error) {
	r := &Registry{units: map[string]Unit{}, base: map[string]string{}}
	for _, u := range units {
		if u.Code == "" || u.Dimension == "" || u.Num <= 0 || u.Den <= 0 {
			return nil, fmt.Errorf("단위 정의가 올바르지 않습니다: %+v", u)
		}
		if _, dup := r.units[u.Code]; dup {
			return nil, fmt.Errorf("단위 코드 중복: %s", u.Code)
		}
		r.units[u.Code] = u
		if u.Base {
			if prev, ok := r.base[u.Dimension]; ok {
				return nil, fmt.Errorf("차원 %s 의 기본 단위가 둘 이상입니다: %s, %s", u.Dimension, prev, u.Code)
			}
			if u.Num != 1 || u.Den != 1 {
				return nil, fmt.Errorf("기본 단위 %s 의 비율은 1 이어야 합니다", u.Code)
			}
			r.base[u.Dimension] = u.Code
		}
	}
	for _, u := range r.units {
		if _, ok := r.base[u.Dimension]; !ok {
			return nil, fmt.Errorf("차원 %s 에 기본 단위가 없습니다", u.Dimension)
		}
	}
	return r, nil
}

// DefaultUnits 는 migrations 의 units 시드와 같은 내용이다(테스트가 일치를 검사한다).
func DefaultUnits() []Unit {
	return []Unit{
		{"mL", "밀리리터", "volume", 1, 1, true},
		{"L", "리터", "volume", 1000, 1, false},
		{"g", "그램", "mass", 1, 1, true},
		{"kg", "킬로그램", "mass", 1000, 1, false},
		{"mm", "밀리미터", "length", 1, 1, true},
		{"cm", "센티미터", "length", 10, 1, false},
		{"m", "미터", "length", 1000, 1, false},
		{"개", "개", "item", 1, 1, true},
		{"병", "병", "bottle", 1, 1, true},
		{"묶음", "묶음", "pack", 1, 1, true},
		{"롤", "롤", "roll", 1, 1, true},
		{"B", "바이트", "data_decimal", 1, 1, true},
		{"KB", "킬로바이트", "data_decimal", 1_000, 1, false},
		{"MB", "메가바이트", "data_decimal", 1_000_000, 1, false},
		{"GB", "기가바이트", "data_decimal", 1_000_000_000, 1, false},
		{"TB", "테라바이트", "data_decimal", 1_000_000_000_000, 1, false},
		{"iB", "바이트(이진)", "data_binary", 1, 1, true},
		{"KiB", "키비바이트", "data_binary", 1 << 10, 1, false},
		{"MiB", "메비바이트", "data_binary", 1 << 20, 1, false},
		{"GiB", "기비바이트", "data_binary", 1 << 30, 1, false},
		{"TiB", "테비바이트", "data_binary", 1 << 40, 1, false},
		{"원", "원", "currency", 1, 1, true},
	}
}

var defaultRegistry = func() *Registry {
	r, err := New(DefaultUnits())
	if err != nil {
		panic(err)
	}
	return r
}()

// Default 는 내장 단위 레지스트리다.
func Default() *Registry { return defaultRegistry }

// Get 은 단위를 찾는다.
func (r *Registry) Get(code string) (Unit, bool) {
	u, ok := r.units[code]
	return u, ok
}

// BaseOf 는 차원의 기본 단위 코드를 반환한다.
func (r *Registry) BaseOf(dimension string) (string, bool) {
	b, ok := r.base[dimension]
	return b, ok
}

// Dimension 은 단위의 차원을 반환한다.
func (r *Registry) Dimension(code string) (string, error) {
	u, ok := r.units[code]
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrUnknownUnit, code)
	}
	return u.Dimension, nil
}

// Decimal 은 정수 가수와 소수 자릿수로 표현한 십진수다. 값 = Int / 10^Scale.
type Decimal struct {
	Int   int64
	Scale int
}

// ParseDecimal 은 "1.5", "20", "-3" 같은 십진수 문자열을 정확히 읽는다. 지수 표기는 허용하지 않는다.
func ParseDecimal(s string) (Decimal, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Decimal{}, ErrInvalidNumber
	}
	neg := false
	if s[0] == '-' || s[0] == '+' {
		neg = s[0] == '-'
		s = s[1:]
	}
	intPart, frac, hasDot := strings.Cut(s, ".")
	if intPart == "" && frac == "" {
		return Decimal{}, ErrInvalidNumber
	}
	if hasDot && frac == "" {
		return Decimal{}, ErrInvalidNumber
	}
	for _, p := range []string{intPart, frac} {
		for _, c := range p {
			if c < '0' || c > '9' {
				return Decimal{}, ErrInvalidNumber
			}
		}
	}
	if len(frac) > maxDecimalDigits {
		return Decimal{}, ErrNotIntegral
	}
	n, err := strconv.ParseInt(intPart+frac, 10, 64)
	if err != nil {
		return Decimal{}, ErrOutOfRange
	}
	if neg {
		n = -n
	}
	return Decimal{n, len(frac)}, nil
}

func pow10(n int) *big.Int { return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil) }

// ToBase 는 d 단위의 값을 기본 단위 정수로 바꾼다. 나누어떨어지지 않으면 ErrNotIntegral.
func (r *Registry) ToBase(d Decimal, code string) (int64, error) {
	u, ok := r.units[code]
	if !ok {
		return 0, fmt.Errorf("%w: %q", ErrUnknownUnit, code)
	}
	num := new(big.Int).Mul(big.NewInt(d.Int), big.NewInt(u.Num))
	den := new(big.Int).Mul(big.NewInt(u.Den), pow10(d.Scale))
	q, rem := new(big.Int).QuoRem(num, den, new(big.Int))
	if rem.Sign() != 0 {
		return 0, ErrNotIntegral
	}
	if !q.IsInt64() {
		return 0, ErrOutOfRange
	}
	return q.Int64(), nil
}

// ParseToBase 는 문자열 값과 단위를 받아 기본 단위 정수로 바꾼다.
func (r *Registry) ParseToBase(value, code string) (int64, error) {
	d, err := ParseDecimal(value)
	if err != nil {
		return 0, err
	}
	return r.ToBase(d, code)
}

// Convert 는 같은 차원의 단위 사이에서 정수 값을 변환한다. 정수로 표현할 수 없으면 ErrNotIntegral.
func (r *Registry) Convert(v int64, from, to string) (int64, error) {
	f, ok := r.units[from]
	if !ok {
		return 0, fmt.Errorf("%w: %q", ErrUnknownUnit, from)
	}
	t, ok := r.units[to]
	if !ok {
		return 0, fmt.Errorf("%w: %q", ErrUnknownUnit, to)
	}
	if f.Dimension != t.Dimension {
		return 0, fmt.Errorf("%w: %s(%s) → %s(%s)", ErrDimension, from, f.Dimension, to, t.Dimension)
	}
	num := new(big.Int).Mul(big.NewInt(v), new(big.Int).Mul(big.NewInt(f.Num), big.NewInt(t.Den)))
	den := new(big.Int).Mul(big.NewInt(f.Den), big.NewInt(t.Num))
	q, rem := new(big.Int).QuoRem(num, den, new(big.Int))
	if rem.Sign() != 0 {
		return 0, ErrNotIntegral
	}
	if !q.IsInt64() {
		return 0, ErrOutOfRange
	}
	return q.Int64(), nil
}

// Format 은 기본 단위 값을 표시 단위로 정확히 바꿔 "0.5L", "2TB" 같은 문자열로 만든다.
// 소수점 이하 자릿수는 필요한 만큼만(최대 9자리) 쓰고, 정확히 표현할 수 없으면 오류다.
func (r *Registry) Format(base int64, code string) (string, error) {
	u, ok := r.units[code]
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrUnknownUnit, code)
	}
	// base 기본 단위 = base * Den / Num 표시 단위
	num := new(big.Int).Mul(big.NewInt(base), big.NewInt(u.Den))
	den := big.NewInt(u.Num)
	for scale := 0; scale <= maxDecimalDigits; scale++ {
		n := new(big.Int).Mul(num, pow10(scale))
		q, rem := new(big.Int).QuoRem(n, den, new(big.Int))
		if rem.Sign() != 0 {
			continue
		}
		return withScale(q, scale) + code, nil
	}
	return "", ErrNotIntegral
}

func withScale(q *big.Int, scale int) string {
	s := q.String()
	neg := strings.HasPrefix(s, "-")
	if neg {
		s = s[1:]
	}
	if scale > 0 {
		for len(s) <= scale {
			s = "0" + s
		}
		s = s[:len(s)-scale] + "." + s[len(s)-scale:]
	}
	if neg {
		s = "-" + s
	}
	return s
}

// MulChecked 는 오버플로를 검사한 곱셈이다. 음수 인자는 허용하지 않는다.
func MulChecked(a, b int64) (int64, error) {
	if a < 0 || b < 0 {
		return 0, ErrOutOfRange
	}
	if a == 0 || b == 0 {
		return 0, nil
	}
	if a > (1<<63-1)/b {
		return 0, ErrOutOfRange
	}
	return a * b, nil
}

// ToScaled 는 d 단위의 값을 기본 단위로 바꾼 뒤 10^scale 을 곱한 정수(고정소수점)로 만든다.
// 예: 27.5 단위 값이 scale 2 이면 기본 단위 값 × 100. 정수로 표현할 수 없으면 ErrNotIntegral.
func (r *Registry) ToScaled(d Decimal, code string, scale int) (int64, error) {
	u, ok := r.units[code]
	if !ok {
		return 0, fmt.Errorf("%w: %q", ErrUnknownUnit, code)
	}
	num := new(big.Int).Mul(big.NewInt(d.Int), big.NewInt(u.Num))
	num.Mul(num, pow10(scale))
	den := new(big.Int).Mul(big.NewInt(u.Den), pow10(d.Scale))
	q, rem := new(big.Int).QuoRem(num, den, new(big.Int))
	if rem.Sign() != 0 {
		return 0, ErrNotIntegral
	}
	if !q.IsInt64() {
		return 0, ErrOutOfRange
	}
	return q.Int64(), nil
}
