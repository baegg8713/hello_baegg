package feed

import "testing"

func cands() []Product {
	return []Product{
		{VariantID: 1, Product: "삼성 990 PRO", Label: "2TB", Brand: "삼성", Model: "MZ-V9P2T0", GTIN: "8806094000001", Attrs: map[string]string{"storage_capacity": "2000000000000"}},
		{VariantID: 2, Product: "삼성 990 PRO", Label: "1TB", Brand: "삼성", Model: "MZ-V9P1T0", GTIN: "8806094000002", Attrs: map[string]string{"storage_capacity": "1000000000000"}},
		{VariantID: 3, Product: "WD Black SN850X", Label: "2TB", Brand: "WD", Model: "WDS200T2X0E", Attrs: map[string]string{"storage_capacity": "2000000000000"}},
		{VariantID: 4, Product: "WD Black SN850X", Label: "1TB", Brand: "WD", Model: "WDS100T2X0E", Attrs: map[string]string{"storage_capacity": "1000000000000"}},
	}
}

func TestMatchItem(t *testing.T) {
	cases := []struct {
		name string
		q    Query
		want Decision
		id   int64
	}{
		{"GTIN 일치는 이름이 달라도 확정", Query{GTIN: "880-6094-000001", Name: "완전히 다른 이름"}, DecisionAuto, 1},
		{"GTIN 이 맞지 않으면 다른 근거로 간다", Query{GTIN: "0000000000000", Name: "아무 상품"}, DecisionNew, 0},
		{"모델+제조사+규격 일치", Query{Brand: "WD", Model: "WDS200T2X0E", Attrs: map[string]string{"storage_capacity": "2000000000000"}}, DecisionAuto, 3},
		{"모델명 표기(공백·하이픈) 차이는 같게 본다", Query{Brand: "wd", Model: "WDS-200T2X0E", Attrs: map[string]string{"storage_capacity": "2000000000000"}}, DecisionAuto, 3},
		{"같은 모델명이라도 용량이 다르면 후보에서 제외", Query{Brand: "WD", Model: "WDS200T2X0E", Attrs: map[string]string{"storage_capacity": "1000000000000"}}, DecisionNew, 0},
		{"제조사를 모르면 모델명만 일치 → 검토", Query{Model: "WDS200T2X0E", Attrs: map[string]string{"storage_capacity": "2000000000000"}}, DecisionReview, 0},
		{"제조사가 다르면 자동 확정 금지", Query{Brand: "Samsung", Model: "WDS200T2X0E", Attrs: map[string]string{"storage_capacity": "2000000000000"}}, DecisionReview, 0},
		{"상품명이 비슷해도 확정하지 않는다", Query{Name: "삼성 990 PRO NVMe SSD", Label: "2TB"}, DecisionReview, 0},
		{"관계없는 상품은 새 상품", Query{Name: "휴대용 선풍기", Brand: "X", Model: "FAN-1"}, DecisionNew, 0},
		{"입력이 비어 있으면 새 상품", Query{}, DecisionNew, 0},
	}
	for _, c := range cases {
		m := MatchItem(c.q, cands())
		if m.Decision != c.want || (c.id != 0 && m.VariantID != c.id) {
			t.Errorf("%s: got %s #%d (%s) want %s #%d", c.name, m.Decision, m.VariantID, m.Reason, c.want, c.id)
		}
		if m.Decision != DecisionAuto && m.VariantID != 0 {
			t.Errorf("%s: 확정되지 않았는데 VariantID 가 채워짐", c.name)
		}
	}
}

func TestMatchAmbiguousAndDuplicateGTIN(t *testing.T) {
	cs := cands()
	// 같은 모델·제조사 규격이 둘(속성이 같은 중복 등록) → 자동 확정하지 않고 둘 다 후보로 보여 준다.
	cs = append(cs, Product{VariantID: 9, Product: "WD Black SN850X (중복)", Label: "2TB", Brand: "WD", Model: "WDS200T2X0E", Attrs: map[string]string{"storage_capacity": "2000000000000"}})
	m := MatchItem(Query{Brand: "WD", Model: "WDS200T2X0E", Attrs: map[string]string{"storage_capacity": "2000000000000"}}, cs)
	if m.Decision != DecisionReview || len(m.Candidates) < 2 {
		t.Fatalf("%+v", m)
	}
	dup := append(cands(), Product{VariantID: 10, Product: "복제", Label: "x", GTIN: "8806094000001"})
	m = MatchItem(Query{GTIN: "8806094000001"}, dup)
	if m.Decision != DecisionReview || m.VariantID != 0 {
		t.Fatalf("중복 GTIN %+v", m)
	}
	// 후보는 점수순, 최대 5개
	many := make([]Product, 0, 10)
	for i := 0; i < 10; i++ {
		many = append(many, Product{VariantID: int64(i + 1), Product: "삼성 990 PRO SSD", Label: "2TB"})
	}
	m = MatchItem(Query{Name: "삼성 990 PRO SSD 2TB"}, many)
	if m.Decision != DecisionReview || len(m.Candidates) != 5 {
		t.Fatalf("%+v", m)
	}
}
