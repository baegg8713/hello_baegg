package compare

import (
	"context"
	"fmt"
	"sort"
	"sync"
)

// Calculator 는 한 가지 비교 계산 방식이다. 상품군과는 독립이며 질문이 이름으로 고른다.
// 구현은 DB·HTTP·현재 시각에 의존하지 않고 Input 만으로 결과를 만들어야 한다.
type Calculator interface {
	// Name 은 질문 설정(compare_pages.calculator)에 저장하는 식별자다.
	Name() string
	// Validate 는 이 방식이 요구하는 조건 범위를 검사한다.
	Validate(c Cond) error
	Calculate(ctx context.Context, in Input) (Result, error)
}

var (
	regMu sync.RWMutex
	reg   = map[string]Calculator{}
)

// Register 는 계산 방식을 등록한다. 이름이 겹치면 panic 한다(초기화 시점의 개발 오류).
func Register(c Calculator) {
	regMu.Lock()
	defer regMu.Unlock()
	if _, dup := reg[c.Name()]; dup {
		panic(fmt.Sprintf("compare: 계산 방식 중복 등록: %s", c.Name()))
	}
	reg[c.Name()] = c
}

// Get 은 이름으로 계산 방식을 찾는다.
func Get(name string) (Calculator, bool) {
	regMu.RLock()
	defer regMu.RUnlock()
	c, ok := reg[name]
	return c, ok
}

// Names 는 등록된 계산 방식 이름을 정렬해 반환한다.
func Names() []string {
	regMu.RLock()
	defer regMu.RUnlock()
	out := make([]string, 0, len(reg))
	for n := range reg {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Calculate 는 이름으로 계산 방식을 찾아 실행한다.
func Calculate(ctx context.Context, name string, in Input) (Result, error) {
	c, ok := Get(name)
	if !ok {
		return Result{}, fmt.Errorf("%w: %q", ErrUnknownCalculator, name)
	}
	if err := c.Validate(in.Cond); err != nil {
		return Result{}, err
	}
	if len(in.Items) > in.Cond.Limits.withDefaults().MaxItems {
		return Result{}, ErrTooComplex
	}
	return c.Calculate(ctx, in)
}

func init() {
	Register(minRequirement{})
	Register(budgetMax{})
	Register(lowestTotal{})
	Register(unitPrice{})
}
