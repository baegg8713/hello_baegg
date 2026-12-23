package compare

import (
	"context"
	"testing"
)

// 작업량 상한(DefaultMaxWork)이 현실적인 입력은 통과시키고 지나치게 넓은 입력은 막는지 확인한다.
func TestWorkLimitSeparatesRealisticFromExcessive(t *testing.T) {
	big := int64(5_000_000)
	budget := int64(60_000)
	for _, c := range []struct {
		name  string
		calc  string
		n     int
		cond  Cond
		check func(w int64) bool
	}{
		{"현실적 최소량 500개", "min_requirement", 500, Cond{Target: 40_000, DisplayDiv: 1000}, func(w int64) bool { return w < DefaultMaxWork/4 }},
		{"현실적 예산 500개", "budget_max", 500, Cond{Budget: &budget, DisplayDiv: 1000}, func(w int64) bool { return w < DefaultMaxWork/4 }},
		{"최대 목표량(1000L) 100개", "min_requirement", 100, Cond{Target: 1_000_000, DisplayDiv: 1000}, func(w int64) bool { return w < DefaultMaxWork }},
		{"최대 예산(500만 원) 100개", "budget_max", 100, Cond{Budget: &big, DisplayDiv: 1000}, func(w int64) bool { return w < DefaultMaxWork }},
	} {
		r, err := Calculate(context.Background(), c.calc, Input{Items: benchItems(c.n, 5), Cond: c.cond, Now: t0})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		t.Logf("%s: 작업량 %d (상한 %d)", c.name, r.Work, DefaultMaxWork)
		if !c.check(r.Work) {
			t.Errorf("%s: 작업량 %d", c.name, r.Work)
		}
	}
	// 지나치게 넓은 입력은 거절한다.
	if _, err := Calculate(context.Background(), "budget_max", Input{Items: benchItems(500, 5), Cond: Cond{Budget: &big, DisplayDiv: 1000}, Now: t0}); err != ErrTooComplex {
		t.Fatalf("500개 × 500만 원 예산은 거절되어야 함: %v", err)
	}
}
