// Package feed 는 외부 상품 피드를 수집·검증·매칭·반영하는 파이프라인이다.
//
//	원본 수신 → 원천 권한 확인 → 항목 검증 → 표준 형식 변환 → 상품·규격 매칭 → 변경 비교 → 검수 필요 여부 판단 → 반영 → 관련 질문 재계산
//
// 외부 원천은 기존 상품·판매 조건 테이블에 직접 쓰지 않으며, 새 공급자를 추가해도 비교 계산 모듈은 바뀌지 않는다.
package feed

import (
	"sort"
	"strings"
	"unicode"
)

// Product 는 매칭 후보(기존 규격)다.
type Product struct {
	VariantID int64
	Product   string
	Label     string
	Brand     string
	Model     string
	GTIN      string
	Attrs     map[string]string // 속성 코드 → 표준 문자열(숫자는 기본 단위 정수)
}

// Query 는 외부 항목에서 뽑은 매칭 입력이다.
type Query struct {
	Brand string
	Model string
	GTIN  string
	Name  string
	Label string
	Attrs map[string]string
}

// Decision 은 매칭 판단이다.
type Decision string

const (
	DecisionAuto   Decision = "auto"   // 같은 규격으로 확정
	DecisionReview Decision = "review" // 운영자 검토 필요
	DecisionNew    Decision = "new"    // 기존에 없는 새 상품
)

// Cand 는 검토 화면에 보여 줄 후보다.
type Cand struct {
	VariantID int64  `json:"variant_id"`
	Name      string `json:"name"`
	Score     int    `json:"score"`
	Reason    string `json:"reason"`
}

// Match 는 매칭 결과다.
type Match struct {
	Decision   Decision
	VariantID  int64
	Score      int
	Reason     string
	Candidates []Cand
}

func norm(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func tokens(s string) map[string]bool {
	out := map[string]bool{}
	for _, f := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		out[f] = true
	}
	return out
}

func jaccard(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for k := range a {
		if b[k] {
			inter++
		}
	}
	return float64(inter) / float64(len(a)+len(b)-inter)
}

// attrsAgree 는 양쪽에 모두 있는 속성이 모두 같은지, 그리고 공통 속성이 몇 개인지 돌려준다.
func attrsAgree(a, b map[string]string) (agree bool, shared int) {
	for k, v := range a {
		if w, ok := b[k]; ok {
			shared++
			if v != w {
				return false, shared
			}
		}
	}
	return true, shared
}

// MatchItem 은 외부 항목을 기존 규격과 맞춘다.
//
//   - GTIN 이 일치하면 같은 규격으로 확정한다(중복된 GTIN 은 데이터 오류이므로 검토).
//   - 모델명과 제조사가 일치하고 공통 속성(용량 등)이 충돌하지 않으며 규격 속성이 하나 이상 확인되면 확정한다.
//   - 모델명만 같거나 후보가 둘 이상이면 검토한다.
//   - 상품명 문자열이 비슷한 것만으로는 절대 확정하지 않는다(검토 후보로만 보여 준다).
//   - 근거가 전혀 없으면 새 상품이다.
func MatchItem(q Query, cands []Product) Match {
	var scored []Cand
	add := func(p Product, score int, reason string) {
		scored = append(scored, Cand{VariantID: p.VariantID, Name: strings.TrimSpace(p.Product + " " + p.Label), Score: score, Reason: reason})
	}
	finish := func(m Match) Match {
		sort.SliceStable(scored, func(i, j int) bool { return scored[i].Score > scored[j].Score })
		if len(scored) > 5 {
			scored = scored[:5]
		}
		m.Candidates = scored
		return m
	}

	if g := norm(q.GTIN); g != "" {
		var hit []Product
		for _, p := range cands {
			if norm(p.GTIN) == g {
				hit = append(hit, p)
				add(p, 100, "GTIN 일치")
			}
		}
		switch len(hit) {
		case 1:
			return finish(Match{Decision: DecisionAuto, VariantID: hit[0].VariantID, Score: 100, Reason: "GTIN 일치"})
		case 0:
		default:
			return finish(Match{Decision: DecisionReview, Score: 100, Reason: "같은 GTIN 의 규격이 여러 개 있습니다(데이터 확인 필요)"})
		}
	}

	model := norm(q.Model)
	brand := norm(q.Brand)
	var strong []Product
	if model != "" {
		for _, p := range cands {
			if norm(p.Model) != model {
				continue
			}
			agree, shared := attrsAgree(q.Attrs, p.Attrs)
			if !agree {
				continue // 같은 모델명이라도 용량 등이 다르면 다른 규격이다
			}
			switch {
			case brand != "" && norm(p.Brand) == brand && (shared > 0 || len(p.Attrs) == 0):
				strong = append(strong, p)
				add(p, 90, "모델명·제조사·규격 일치")
			default:
				add(p, 60, "모델명 일치(제조사 또는 규격 확인 불가)")
			}
		}
		if len(strong) == 1 {
			return finish(Match{Decision: DecisionAuto, VariantID: strong[0].VariantID, Score: 90, Reason: "모델명·제조사·규격 일치"})
		}
		if len(scored) > 0 {
			reason := "모델명은 같지만 자동 확정할 근거가 부족합니다"
			if len(strong) > 1 {
				reason = "일치하는 규격이 여러 개입니다"
			}
			return finish(Match{Decision: DecisionReview, Score: scored[0].Score, Reason: reason})
		}
	}

	qt := tokens(q.Name + " " + q.Label)
	for _, p := range cands {
		if j := jaccard(qt, tokens(p.Product+" "+p.Label)); j >= 0.5 {
			add(p, int(j*50), "상품명이 비슷합니다(이름만으로는 확정하지 않습니다)")
		}
	}
	if len(scored) > 0 {
		return finish(Match{Decision: DecisionReview, Score: 0, Reason: "상품명이 비슷한 후보만 있어 자동 확정하지 않습니다"})
	}
	return finish(Match{Decision: DecisionNew, Reason: "일치하는 상품이 없습니다"})
}
