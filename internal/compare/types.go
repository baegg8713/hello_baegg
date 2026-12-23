// Package compare 는 결제 총액 비교 계산을 담당한다.
//
// 이 패키지는 DB, HTTP, 외부 API, 현재 시각에 의존하지 않는다. 계산에 필요한 값은
// 모두 Input 으로 전달받는다. 계산 방식은 Calculator 로 등록해 확장한다(registry.go).
package compare

import (
	"time"
)

// 입력 상한과 기본 계산량 상한.
const (
	MaxTarget        = int64(1_000_000_000_000_000) // 지표량(기본 단위) 상한
	MaxBudgetWon     = int64(1_000_000_000)         // 10억 원
	MaxQuantity      = int64(1000)                  // lowest_total 의 구매 수량 상한
	MaxUnitsPerGroup = int64(5000)                  // 한 판매 조건에서 계산할 최대 구매 단위 수

	DefaultMaxSellers  = 2
	DefaultMaxResults  = 50
	DefaultMaxVectors  = 200_000   // 한 주문 그룹에서 열거할 수량 조합 수
	DefaultMaxFrontier = 20_000    // 판매처 프런티어 크기
	DefaultMaxWork     = 8_000_000 // 요청당 비용 계산 횟수
	DefaultMaxItems    = 5_000     // 요청당 판매 조건 수
)

// 제외 사유. 화면에 그대로 표시한다.
const (
	ReasonSoldOut         = "품절"
	ReasonExpired         = "확인 유효 시간 경과"
	ReasonRevoked         = "데이터 사용 권한 없음"
	ReasonShippingUnknown = "배송비 미확인"
	ReasonMismatch        = "조건 불일치"
	ReasonOverBudget      = "예산 초과"
	ReasonStock           = "재고 부족"
	ReasonNoMetric        = "규격 정보 부족"
	ReasonNoShipping      = "배송 불가 지역"
	ReasonUnknownRegion   = "지역별 배송비 미확인"
)

// CostLabel 은 비용 종류의 표시 이름이다. 목록에 없는 종류는 코드 그대로 보여 준다.
var CostLabel = map[string]string{
	"option":     "필수 옵션비",
	"install":    "설치비",
	"removal":    "수거비",
	"assembly":   "조립비",
	"extra_work": "추가 작업비",
	"kit":        "호환 키트 비용",
	"region":     "지역 추가 비용",
	"component":  "필수 구성품 비용",
}

// ReasonCostUnknown 은 필수 비용이 미확인일 때의 제외 사유다.
func ReasonCostUnknown(kind string) string {
	l, ok := CostLabel[kind]
	if !ok {
		l = kind
	}
	return l + " 미확인"
}

// 비용 적용 기준.
const (
	BasisPerOrder = "per_order" // 주문당 1회(같은 주문 안의 같은 종류는 가장 큰 금액 1회)
	BasisPerLine  = "per_line"  // 판매 조건당 1회
	BasisPerUnit  = "per_unit"  // 구매 단위(묶음·대·수량) 당
)

// Cost 는 판매 조건에 붙는 부가 비용이다. Amount nil 은 미확인, 0 은 무료로 확인.
type Cost struct {
	Kind      string
	Basis     string
	Amount    *int64
	Required  bool   // true 이면 질문이 고르지 않아도 포함한다
	WaiveOver *int64 // 판매 조건의 상품 금액이 이 값 이상이면 면제
}

// Shipping 은 한 판매 조건에 적용되는 배송 정책이다. Known 이 false 이면 미확인이다.
type Shipping struct {
	Known         bool
	PolicyID      int64
	PolicyVersion int
	PerOrder      int64  // 주문당 고정비
	PerUnit       int64  // 구매 단위(묶음·수량)당
	PerBox        int64  // 상자당
	BundlesPerBox int64  // 상자당 구매 단위 수. 0 이면 상자 요금 없음
	PerWeight     int64  // 무게 단계당
	WeightStepG   int64  // 무게 단계(g). 0 이면 무게 요금 없음
	FreeOver      *int64 // 주문 상품 금액이 이 값 이상이면 기본 배송비 0
	Surcharge     int64  // 확정된 지역 추가 배송비(주문당). 무료배송이어도 부과한다
}

// Item 은 비교 후보(판매 조건 하나)다. 제휴 여부와 수수료는 의도적으로 포함하지 않는다.
type Item struct {
	OfferID  int64
	SellerID int64
	Seller   string
	Name     string

	// GroupKey 가 같은 같은 판매처의 판매 조건은 한 주문으로 묶여 주문당 비용을 공유한다.
	// 비어 있으면 판매 조건마다 독립된 주문이다.
	GroupKey string

	Price   int64  // 구매 단위(묶음 또는 1대) 가격, 원
	Metric  int64  // 구매 단위당 지표량(기본 단위). 단품 비교에서는 0 이어도 된다
	WeightG int64  // 구매 단위당 무게(g). 무게 요금 정책에서만 필요
	Stock   *int64 // nil 이면 제한 없음
	SoldOut bool

	Shipping Shipping
	Costs    []Cost

	VerifiedAt time.Time
	TTL        time.Duration // 원천과 상품군의 유효 시간 중 짧은 쪽
	Licensed   bool          // false 면 원천 권한 철회 등으로 공개 불가
	AdsAllowed bool

	// Mismatch 가 비어 있지 않으면 그 사유로 제외한다(모델·지역·설치 유형·호환 근거 불일치 등).
	Mismatch string
}

// ExpiresAt 은 확인 시각에 유효 시간을 더한 값이다.
func (c Item) ExpiresAt() time.Time { return c.VerifiedAt.Add(c.TTL) }

// EffectiveTTL 은 원천과 상품군 유효 시간 중 짧은 쪽을 고른다.
func EffectiveTTL(source, category time.Duration) time.Duration {
	if source <= 0 {
		return category
	}
	if category <= 0 || source < category {
		return source
	}
	return category
}

// Limits 는 요청당 계산량 상한이다. 0 값은 기본값을 쓴다.
type Limits struct {
	MaxItems    int
	MaxVectors  int
	MaxFrontier int
	MaxWork     int64
	MaxResults  int
}

func (l Limits) withDefaults() Limits {
	if l.MaxItems <= 0 {
		l.MaxItems = DefaultMaxItems
	}
	if l.MaxVectors <= 0 {
		l.MaxVectors = DefaultMaxVectors
	}
	if l.MaxFrontier <= 0 {
		l.MaxFrontier = DefaultMaxFrontier
	}
	if l.MaxWork <= 0 {
		l.MaxWork = DefaultMaxWork
	}
	if l.MaxResults <= 0 {
		l.MaxResults = DefaultMaxResults
	}
	return l
}

// Cond 는 사용자가 입력한 조건과 질문 설정이다.
type Cond struct {
	Target     int64    // min_requirement, unit_price: 필요한 최소 지표량(기본 단위)
	Budget     *int64   // budget_max: 예산 / 그 밖: 총액 상한
	Quantity   int64    // lowest_total, unit_price(Target 이 0일 때): 구매 수량. 0 이면 1
	CostKinds  []string // 질문이 포함하기로 한 부가 비용 종류(필수 표시된 비용은 항상 포함)
	MaxSellers int      // 조합할 최대 판매처 수. 0 이면 2
	DisplayDiv int64    // 표시 단위 1개에 해당하는 기본 단위 수(예: L 이면 1000). 0 이면 1
	Limits     Limits
}

// Input 은 계산기 입력이다.
type Input struct {
	Items []Item
	Cond  Cond
	Now   time.Time
}

// CostLine 은 한 판매 조건에 적용된 부가 비용 한 줄이다.
type CostLine struct {
	Kind   string
	Basis  string
	Amount int64
}

// Line 은 한 주문 안의 한 판매 조건 구매 내역이다.
type Line struct {
	OfferID    int64
	Name       string
	Units      int64 // 구매 수량(묶음·대)
	Goods      int64 // 상품 금액
	Costs      []CostLine
	CostTotal  int64
	Metric     int64 // 구매한 지표량 합(기본 단위)
	VerifiedAt time.Time
}

// Order 는 한 판매처의 한 주문(배송 그룹) 구성이다.
type Order struct {
	SellerID      int64
	Seller        string
	GroupKey      string
	Lines         []Line
	Goods         int64
	Shipping      int64 // 지역 추가 배송비 포함
	Surcharge     int64 // Shipping 중 지역 추가분
	CostTotal     int64
	Total         int64
	PolicyID      int64
	PolicyVersion int
}

// Combo 는 순위표의 한 행(한 판매처 또는 여러 판매처 구성)이다.
type Combo struct {
	Orders         []Order
	Total          int64
	Goods          int64
	Shipping       int64
	CostTotal      int64
	TotalMetric    int64
	UnitPrice      int64 // 표시 단위당 가격(순위 계산 후 반올림한 표시용 값)
	OldestVerified time.Time
	Rank           int
}

// Lines 는 모든 주문의 구매 내역을 순서대로 펼친다.
func (c Combo) Lines() []Line {
	var out []Line
	for _, o := range c.Orders {
		out = append(out, o.Lines...)
	}
	return out
}

// Sellers 는 구성에 포함된 서로 다른 판매처 수다.
func (c Combo) Sellers() int {
	seen := map[int64]bool{}
	for _, o := range c.Orders {
		seen[o.SellerID] = true
	}
	return len(seen)
}

// Exclusion 은 제외된 후보와 사유다.
type Exclusion struct {
	OfferID int64
	Seller  string
	Name    string
	Reason  string
}

// Result 는 계산 결과다.
type Result struct {
	Calculator string
	Ranked     []Combo
	Excluded   []Exclusion
	// Eligible 은 검사를 통과한 후보 수다. 1개이면 단독 후보로 안내한다.
	Eligible int
	// AdsAllowed 는 검사를 통과한 모든 후보가 광고 병행을 허용할 때만 true 다.
	AdsAllowed bool
	// NextExpiry 는 이 결과를 바꿀 수 있는 가장 이른 가격 만료 시각이다. 없으면 zero.
	NextExpiry time.Time
	// Truncated 는 계산량 상한 때문에 일부 후보를 줄여 계산했음을 뜻한다.
	Truncated bool
	// CostKinds 는 결과에 나타난 부가 비용 종류(표시 순서).
	CostKinds []string
	// Work 는 이 계산에 쓴 작업량(비용 계산 횟수)이다. 요청당 상한(Limits.MaxWork)과 비교한다.
	Work int64
}
