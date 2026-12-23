package catalog_test

import (
	"context"
	"testing"

	"searchproxy/internal/catalog/unit"
	"searchproxy/internal/core"
)

// DB 의 units 시드와 코드 내장 사본(unit.DefaultUnits)이 같아야 한다.
func TestUnitsSeedMatchesBuiltin(t *testing.T) {
	db := core.NewTestDB(t)
	var rows []struct {
		Code string `db:"code"`
		Name string `db:"name"`
		Dim  string `db:"dimension"`
		Num  int64  `db:"factor_num"`
		Den  int64  `db:"factor_den"`
		Base bool   `db:"is_base"`
	}
	if err := db.SelectContext(context.Background(), &rows, `SELECT code, name, dimension, factor_num, factor_den, is_base FROM units`); err != nil {
		t.Fatal(err)
	}
	want := map[string]unit.Unit{}
	for _, u := range unit.DefaultUnits() {
		want[u.Code] = u
	}
	if len(rows) != len(want) {
		t.Fatalf("단위 수 DB %d, 내장 %d", len(rows), len(want))
	}
	for _, r := range rows {
		w, ok := want[r.Code]
		if !ok || w.Dimension != r.Dim || w.Num != r.Num || w.Den != r.Den || w.Base != r.Base || w.Name != r.Name {
			t.Errorf("%s: DB=%+v 내장=%+v", r.Code, r, w)
		}
	}
}
