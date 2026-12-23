// Package legacy 는 v0.5 의 계산 구현(판매처당 판매 조건 1개, 판매처 쌍마다 수량 이중 루프)을
// 벤치마크 비교용으로 그대로 보존한 사본이다. 서비스 코드는 이 패키지를 사용하지 않는다.
// 이 패키지의 계산 함수는 DB 조회나 외부 요청을 하지 않는다.
package legacy

import "time"

// 입력 상한. 초과하면 ErrInvalidCondition 을 반환한다.
const (
	MaxMinML            = 1_000_000     // 1,000L
	MaxBudgetWon        = 1_000_000_000 // 10억 원
	MaxBundlesPerSeller = 5000          // 판매처당 계산할 최대 묶음 수
)

// 제외 사유. 화면에 그대로 표시한다.
const (
	ReasonSoldOut         = "품절"
	ReasonExpired         = "확인 유효 시간 경과"
	ReasonRevoked         = "데이터 사용 권한 없음"
	ReasonShippingUnknown = "배송비 미확인"
	ReasonOptionUnknown   = "필수 옵션비 미확인"
	ReasonInstallUnknown  = "설치비 미확인"
	ReasonRemovalUnknown  = "수거비 미확인"
	ReasonMismatch        = "조건 불일치"
	ReasonOverBudget      = "예산 초과"
	ReasonStock           = "재고 부족"
)

// Shipping 은 한 판매 조건에 적용되는 배송 정책이다.
// Known 이 false 이면 배송비를 확인하지 못한 것이며 무료(0)와 구분한다.
type Shipping struct {
	Known         bool
	PerOrder      int64  // 주문당 고정비
	PerBundle     int64  // 묶음당 요금
	PerBox        int64  // 상자당 요금
	BundlesPerBox int64  // 상자당 묶음 수. 0 이면 상자 요금 없음
	FreeOver      *int64 // 상품 금액이 이 값 이상이면 배송비 0
}

// Candidate 는 비교 후보 하나(판매 조건 하나)다.
// 제휴 여부와 수수료는 의도적으로 포함하지 않는다.
type Candidate struct {
	OfferID  int64
	SellerID int64
	Seller   string
	Name     string

	// 가전 등 단품은 Appliance 로 표시한다. 한 판매처에서 한 대만 계산한다.
	Appliance bool
	BundleML  int64 // 묶음당 용량(mL). 생수 계산에 사용한다.
	Price     int64 // 묶음(또는 1대) 가격, 원

	Stock   *int64 // nil 이면 제한 없음
	SoldOut bool

	Shipping Shipping

	OptionFee       *int64 // 필수 옵션비. nil 은 미확인, 0 은 무료로 확인
	OptionPerBundle bool   // true 면 묶음당, false 면 주문당

	Install *int64 // 기본 설치비. nil 은 미확인
	Removal *int64 // 수거비. nil 은 미확인

	VerifiedAt time.Time
	TTL        time.Duration // 원천과 상품군의 유효 시간 중 짧은 쪽
	Licensed   bool          // false 면 원천 권한 철회
	AdsAllowed bool

	// 조건 일치 여부는 호출자가 모델·지역·설치 유형 등으로 미리 판정한다.
	Mismatch bool
}

// ExpiresAt 은 확인 시각에 유효 시간을 더한 값이다.
func (c Candidate) ExpiresAt() time.Time { return c.VerifiedAt.Add(c.TTL) }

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

// Cond 는 사용자가 입력한 조건이다.
type Cond struct {
	MinML     int64  // 필요한 최소 용량(mL). 가전은 0
	BudgetWon *int64 // 결제 총액 상한
	Install   bool   // 가전: 기본 설치 포함
	Removal   bool   // 가전: 기존 제품 수거 포함 (설치 포함)
}

// Line 은 구성 중 한 판매처의 구매 내역이다.
type Line struct {
	OfferID    int64
	SellerID   int64
	Seller     string
	Name       string
	Bundles    int64
	Goods      int64
	Shipping   int64
	Option     int64
	Install    int64
	Removal    int64
	Total      int64
	ML         int64
	VerifiedAt time.Time
}

// Combo 는 순위표의 한 행(한 판매처 또는 두 판매처 구성)이다.
type Combo struct {
	Lines          []Line
	Total          int64
	TotalML        int64
	UnitPerL       int64 // 원/L, 순위 계산 후 반올림한 표시용 값
	OldestVerified time.Time
	Rank           int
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
	Ranked   []Combo
	Excluded []Exclusion
	// Eligible 은 검사를 통과한 후보 수다. 1개이면 단독 후보로 안내한다.
	Eligible int
	// AdsAllowed 는 모든 후보가 광고 병행을 허용할 때만 true 다.
	AdsAllowed bool
}
