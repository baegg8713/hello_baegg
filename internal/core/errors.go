package core

import (
	"errors"
	"fmt"
)

// 도메인 공통 오류. 웹 계층이 HTTP 상태로 매핑한다(400, 409, 404).
var (
	ErrInvalid  = errors.New("입력이 올바르지 않습니다")
	ErrConflict = errors.New("이미 있는 항목입니다")
	ErrNotFound = errors.New("대상을 찾을 수 없습니다")
)

// Invalid 는 ErrInvalid 를 감싼 검증 오류를 만든다.
func Invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// Conflict 는 ErrConflict 를 감싼 충돌 오류를 만든다.
func Conflict(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrConflict, fmt.Sprintf(format, a...))
}
