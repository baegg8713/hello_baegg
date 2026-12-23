package compare

import "errors"

var (
	// ErrInvalidCondition 은 입력 조건이 범위를 벗어났을 때 반환한다. HTTP 400 으로 매핑한다.
	ErrInvalidCondition = errors.New("조건이 올바르지 않습니다")
	// ErrTooComplex 는 요청당 계산량 상한을 넘을 때 반환한다. HTTP 422 로 매핑한다.
	ErrTooComplex = errors.New("조건이 너무 넓어 계산할 수 없습니다. 조건을 좁혀 주세요")
	// ErrUnknownCalculator 는 등록되지 않은 계산 방식일 때 반환한다.
	ErrUnknownCalculator = errors.New("알 수 없는 계산 방식입니다")
)
