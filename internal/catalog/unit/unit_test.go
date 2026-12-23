package unit

import (
	"errors"
	"testing"
)

func TestToBase(t *testing.T) {
	r := Default()
	cases := []struct {
		val, unit string
		want      int64
		err       error
	}{
		{"500", "mL", 500, nil},
		{"20", "L", 20_000, nil},
		{"1.5", "L", 1_500, nil},
		{"0.5", "L", 500, nil},
		{"0.0005", "L", 0, ErrNotIntegral}, // 0.5 mL 는 정수 mL 가 아니다
		{"2", "TB", 2_000_000_000_000, nil},
		{"2", "TiB", 2 << 40, nil},
		{"1", "GB", 1_000_000_000, nil},
		{"1", "GiB", 1 << 30, nil},
		{"1.2", "kg", 1_200, nil},
		{"60", "m", 60_000, nil},
		{"3", "롤", 3, nil},
		{"-1", "L", -1000, nil},
		{"9223372036854775807", "L", 0, ErrOutOfRange},
		{"1e3", "L", 0, ErrInvalidNumber},
		{"", "L", 0, ErrInvalidNumber},
		{"1.", "L", 0, ErrInvalidNumber},
		{"abc", "L", 0, ErrInvalidNumber},
		{"1", "파섹", 0, ErrUnknownUnit},
	}
	for _, c := range cases {
		got, err := r.ParseToBase(c.val, c.unit)
		if !errors.Is(err, c.err) || (c.err == nil && got != c.want) {
			t.Errorf("%s %s: got %d err=%v, want %d err=%v", c.val, c.unit, got, err, c.want, c.err)
		}
	}
}

func TestConvert(t *testing.T) {
	r := Default()
	if v, err := r.Convert(2, "L", "mL"); err != nil || v != 2000 {
		t.Fatal(v, err)
	}
	if v, err := r.Convert(2500, "mL", "L"); !errors.Is(err, ErrNotIntegral) {
		t.Fatalf("정밀도: %d %v", v, err)
	}
	if v, err := r.Convert(2000, "mL", "L"); err != nil || v != 2 {
		t.Fatal(v, err)
	}
	// 서로 다른 종류의 단위는 변환할 수 없다.
	for _, p := range [][2]string{{"L", "kg"}, {"GB", "GiB"}, {"병", "롤"}, {"개", "병"}, {"원", "g"}, {"TB", "TiB"}} {
		if _, err := r.Convert(1, p[0], p[1]); !errors.Is(err, ErrDimension) {
			t.Errorf("%v → 차단되어야 함: %v", p, err)
		}
	}
	if _, err := r.Convert(1, "L", "x"); !errors.Is(err, ErrUnknownUnit) {
		t.Fatal("알 수 없는 단위")
	}
	if _, err := r.Convert(1<<62, "TB", "B"); !errors.Is(err, ErrOutOfRange) {
		t.Fatalf("오버플로 %v", err)
	}
}

func TestFormat(t *testing.T) {
	r := Default()
	cases := []struct {
		base int64
		unit string
		want string
	}{
		{500, "L", "0.5L"}, {20_000, "L", "20L"}, {24_000, "L", "24L"}, {1_250, "L", "1.25L"},
		{2_000_000_000_000, "TB", "2TB"}, {1 << 30, "GiB", "1GiB"}, {5, "mL", "5mL"}, {0, "L", "0L"}, {-1500, "L", "-1.5L"}, {1, "L", "0.001L"},
	}
	for _, c := range cases {
		got, err := r.Format(c.base, c.unit)
		if err != nil || got != c.want {
			t.Errorf("%d %s: %q %v want %q", c.base, c.unit, got, err, c.want)
		}
	}
}

// 500mL × 40병 = 20,000mL. 2L × 10병도 20,000mL 이지만 규격 조건(병당 용량)으로 구분되어야 한다.
func TestBottleExample(t *testing.T) {
	r := Default()
	per, _ := r.ParseToBase("500", "mL")
	total, err := MulChecked(per, 40)
	if err != nil || total != 20_000 {
		t.Fatal(total, err)
	}
	per2, _ := r.ParseToBase("2", "L")
	total2, _ := MulChecked(per2, 10)
	if total2 != total {
		t.Fatal("총용량은 같다")
	}
	if per == per2 {
		t.Fatal("병당 용량은 다르다")
	}
}

func TestMulChecked(t *testing.T) {
	if _, err := MulChecked(1<<62, 4); !errors.Is(err, ErrOutOfRange) {
		t.Fatal("오버플로")
	}
	if _, err := MulChecked(-1, 4); !errors.Is(err, ErrOutOfRange) {
		t.Fatal("음수")
	}
}

func TestRegistryValidation(t *testing.T) {
	if _, err := New([]Unit{{"a", "a", "d", 1, 1, true}, {"b", "b", "d", 1, 1, true}}); err == nil {
		t.Fatal("기본 단위 중복")
	}
	if _, err := New([]Unit{{"b", "b", "d", 2, 1, false}}); err == nil {
		t.Fatal("기본 단위 없음")
	}
	if _, err := New([]Unit{{"a", "a", "d", 1, 1, true}, {"a", "a", "d", 1, 1, false}}); err == nil {
		t.Fatal("코드 중복")
	}
}
