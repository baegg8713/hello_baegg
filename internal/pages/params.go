package pages

import (
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"searchproxy/internal/catalog"
	"searchproxy/internal/catalog/unit"
	"searchproxy/internal/compare"
	"searchproxy/internal/offer"
)

// InputSpec 은 사용자가 바꿀 수 있는 숫자 입력 하나의 정의다(GET 매개변수 이름, 단위, 기본값, 범위).
type InputSpec struct {
	Param   string  `json:"param"`
	Label   string  `json:"label"`
	Unit    string  `json:"unit"`
	Default int64   `json:"default"`
	Min     int64   `json:"min"`
	Max     int64   `json:"max"`
	Presets []int64 `json:"presets,omitempty"`
}

// RegionSpec 은 지역 입력 정의다. Options 가 있으면 그 안에서만 고를 수 있다.
type RegionSpec struct {
	Param   string   `json:"param"`
	Label   string   `json:"label"`
	Options []string `json:"options,omitempty"`
	Default string   `json:"default,omitempty"`
}

// Params 는 질문의 계산 설정이다(compare_pages.params).
type Params struct {
	Target     *InputSpec  `json:"target,omitempty"`      // 필요한 최소 수량(지표)
	Cap        *InputSpec  `json:"cap,omitempty"`         // 총액 상한(선택 입력)
	Budget     *InputSpec  `json:"budget,omitempty"`      // 예산(budget_max)
	Region     *RegionSpec `json:"region,omitempty"`      // 배송·설치 지역
	Metric     []string    `json:"metric,omitempty"`      // 합산 지표를 만드는 속성 코드(곱)
	MetricUnit string      `json:"metric_unit,omitempty"` // 표시 단위 코드
	CostKinds  []string    `json:"cost_kinds,omitempty"`
	MaxSellers int         `json:"max_sellers,omitempty"`
	Quantity   int64       `json:"quantity,omitempty"`
	Compat     *compat     `json:"compat,omitempty"`
}

// Input 은 검증을 마친 사용자 입력이다. Values 는 폼에 다시 채우고 캐시 키를 만드는 정규화된 값이다.
type Input struct {
	Target int64  // 표시 단위 값
	Cap    *int64 // 원
	Budget *int64 // 원
	Region string
	Values map[string]string
}

var paramRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// specs 는 설정된 숫자 입력 정의 목록이다.
func (pr Params) specs() []*InputSpec {
	var out []*InputSpec
	for _, s := range []*InputSpec{pr.Target, pr.Cap, pr.Budget} {
		if s != nil {
			out = append(out, s)
		}
	}
	return out
}

// ParseInput 은 쿼리 매개변수를 검증한다. 정의에 없는 매개변수는 무시한다(캐시 키에 들어가지 않는다).
// 오류 메시지는 사용자에게 보여 줄 수정 안내다.
func ParseInput(p Page, q url.Values) (Input, error) {
	in := Input{Values: map[string]string{}}
	intParam := func(s *InputSpec) (int64, bool, error) {
		raw := strings.TrimSpace(q.Get(s.Param))
		if raw == "" {
			return s.Default, false, nil
		}
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < s.Min || v > s.Max {
			return 0, true, fmt.Errorf("%s 값은 %d 이상 %d 이하의 정수여야 합니다", s.Param, s.Min, s.Max)
		}
		return v, true, nil
	}
	pr := p.Params
	if s := pr.Target; s != nil {
		v, _, err := intParam(s)
		if err != nil {
			return in, err
		}
		in.Target = v
		in.Values[s.Param] = strconv.FormatInt(v, 10)
	}
	if s := pr.Cap; s != nil {
		if strings.TrimSpace(q.Get(s.Param)) != "" {
			v, _, err := intParam(s)
			if err != nil {
				return in, err
			}
			in.Cap = &v
			in.Values[s.Param] = strconv.FormatInt(v, 10)
		}
	}
	if s := pr.Budget; s != nil {
		v, _, err := intParam(s)
		if err != nil {
			return in, err
		}
		in.Budget = &v
		in.Values[s.Param] = strconv.FormatInt(v, 10)
	}
	if s := pr.Region; s != nil {
		v := strings.TrimSpace(q.Get(s.Param))
		if v == "" {
			v = s.Default
		}
		if v != "" {
			if len(s.Options) > 0 {
				ok := false
				for _, o := range s.Options {
					ok = ok || o == v
				}
				if !ok {
					return in, fmt.Errorf("%s 값은 목록 중 하나여야 합니다", s.Param)
				}
			} else if len([]rune(v)) > 30 || strings.ContainsAny(v, ", \t\n") {
				return in, fmt.Errorf("%s 값이 올바르지 않습니다", s.Param)
			}
			in.Region = v
			in.Values[s.Param] = v
		}
	}
	return in, nil
}

// DefaultInput 은 질문의 기본 입력이다.
func DefaultInput(p Page) (Input, error) { return ParseInput(p, url.Values{}) }

// CanonicalQuery 는 정규화된 조건 문자열이다. 기본값을 명시한 주소와 생략한 주소가 같은 캐시 키를 쓰도록
// 정의된 매개변수만 정렬해 담는다.
func (in Input) CanonicalQuery() string {
	keys := make([]string, 0, len(in.Values))
	for k := range in.Values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	v := url.Values{}
	for _, k := range keys {
		v.Set(k, in.Values[k])
	}
	return v.Encode()
}

// Title 은 입력 값을 반영한 질문 문구다. 제목·H1·결론이 서로 다른 조건을 말하지 않도록 같은 값을 쓴다.
func Title(p Page, in Input) string {
	if p.TitleTemplate == "" {
		return p.Question
	}
	s := p.TitleTemplate
	for k, v := range in.Values {
		s = strings.ReplaceAll(s, "{"+k+"}", v)
	}
	return s
}

// ValidateParams 는 질문 설정이 계산 방식과 속성 정의에 맞는지 검사한다.
func ValidateParams(units *unit.Registry, defs map[string]catalog.AttrDef, calculator string, pr Params, conds []catalog.Condition, titleTemplate string) error {
	if _, ok := compare.Get(calculator); !ok {
		return offer.Invalid("계산 방식 %q 은 등록되어 있지 않습니다(등록된 방식: %s)", calculator, strings.Join(compare.Names(), ", "))
	}
	seen := map[string]bool{}
	checkSpec := func(name string, s *InputSpec, wantUnitDim string) error {
		if s == nil {
			return nil
		}
		if !paramRe.MatchString(s.Param) || seen[s.Param] {
			return offer.Invalid("%s 입력의 매개변수 이름이 올바르지 않거나 중복입니다: %q", name, s.Param)
		}
		seen[s.Param] = true
		dim, err := units.Dimension(s.Unit)
		if err != nil {
			return offer.Invalid("%s 입력의 단위가 올바르지 않습니다: %v", name, err)
		}
		if wantUnitDim != "" && dim != wantUnitDim {
			return offer.Invalid("%s 입력의 단위(%s)가 지표의 종류와 다릅니다", name, s.Unit)
		}
		if s.Min < 1 || s.Max < s.Min || (name != "cap" && (s.Default < s.Min || s.Default > s.Max)) {
			return offer.Invalid("%s 입력의 최소·최대·기본값이 올바르지 않습니다", name)
		}
		return nil
	}
	metricDim := ""
	if len(pr.Metric) > 0 {
		for _, code := range pr.Metric {
			d, ok := defs[code]
			if !ok || (d.DataType != catalog.TypeInt) {
				return offer.Invalid("지표 속성 %q 은 정수 속성이어야 합니다", code)
			}
		}
		if len(pr.Metric) == 1 {
			metricDim = defs[pr.Metric[0]].Dimension.String
		}
	}
	if pr.MetricUnit != "" {
		dim, err := units.Dimension(pr.MetricUnit)
		if err != nil {
			return offer.Invalid("지표 표시 단위가 올바르지 않습니다: %v", err)
		}
		if metricDim != "" && dim != metricDim {
			return offer.Invalid("지표 표시 단위(%s)가 지표 속성의 종류와 다릅니다", pr.MetricUnit)
		}
	}
	needMetric := calculator == "min_requirement" || calculator == "budget_max" || calculator == "unit_price"
	if needMetric && (len(pr.Metric) == 0 || pr.MetricUnit == "") {
		return offer.Invalid("%s 계산에는 지표 속성(metric)과 표시 단위(metric_unit)가 필요합니다", calculator)
	}
	switch calculator {
	case "min_requirement":
		if pr.Target == nil {
			return offer.Invalid("min_requirement 계산에는 목표량(target) 입력이 필요합니다")
		}
		if pr.Budget != nil {
			return offer.Invalid("min_requirement 계산은 예산(budget) 대신 총액 상한(cap)을 씁니다")
		}
	case "budget_max":
		if pr.Budget == nil {
			return offer.Invalid("budget_max 계산에는 예산(budget) 입력이 필요합니다")
		}
	}
	if err := checkSpec("target", pr.Target, metricDim); err != nil {
		return err
	}
	if err := checkSpec("cap", pr.Cap, "currency"); err != nil {
		return err
	}
	if err := checkSpec("budget", pr.Budget, "currency"); err != nil {
		return err
	}
	if r := pr.Region; r != nil {
		if !paramRe.MatchString(r.Param) || seen[r.Param] {
			return offer.Invalid("지역 입력의 매개변수 이름이 올바르지 않거나 중복입니다")
		}
	}
	for _, k := range pr.CostKinds {
		if !paramRe.MatchString(k) {
			return offer.Invalid("비용 종류 코드가 올바르지 않습니다: %q", k)
		}
	}
	if pr.MaxSellers < 0 || pr.MaxSellers > 2 {
		return offer.Invalid("최대 판매처 수는 1 또는 2 입니다")
	}
	if pr.Quantity < 0 || pr.Quantity > compare.MaxQuantity {
		return offer.Invalid("구매 수량이 올바르지 않습니다")
	}
	if pr.Compat != nil {
		if _, ok := defs[pr.Compat.Attr]; !ok || pr.Compat.Relation == "" || pr.Compat.Value == "" {
			return offer.Invalid("호환 조건이 올바르지 않습니다")
		}
	}
	if _, err := catalog.Compile(units, defs, conds); err != nil {
		return offer.Invalid("%v", err)
	}
	// 제목 템플릿의 자리표시자는 정의된 입력이어야 한다.
	for _, ph := range regexp.MustCompile(`\{([a-z0-9_]+)\}`).FindAllStringSubmatch(titleTemplate, -1) {
		if !seen[ph[1]] && (pr.Region == nil || pr.Region.Param != ph[1]) {
			return offer.Invalid("제목 템플릿의 {%s} 는 정의된 입력이 아닙니다", ph[1])
		}
	}
	return nil
}
