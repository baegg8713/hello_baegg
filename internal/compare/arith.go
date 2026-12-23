package compare

import "math/big"

// 안전한 정수 연산. 음수와 오버플로는 ok=false 로 알린다.

func mul(a, b int64) (int64, bool) {
	if a == 0 || b == 0 {
		return 0, true
	}
	if a < 0 || b < 0 || a > (1<<63-1)/b {
		return 0, false
	}
	return a * b, true
}

func add(a, b int64) (int64, bool) {
	if a < 0 || b < 0 || a > (1<<63-1)-b {
		return 0, false
	}
	return a + b, true
}

func ceilDiv(a, b int64) int64 { return (a + b - 1) / b }

// roundDiv 는 total*scale/div 를 반올림한다(원/표시 단위). 중간 곱은 big 으로 계산한다.
func roundDiv(total, scale, div int64) int64 {
	if div <= 0 {
		return 0
	}
	n := new(big.Int).Mul(big.NewInt(total), big.NewInt(scale))
	n.Mul(n, big.NewInt(2))
	n.Add(n, big.NewInt(div))
	n.Div(n, new(big.Int).Mul(big.NewInt(div), big.NewInt(2)))
	if !n.IsInt64() {
		return 0
	}
	return n.Int64()
}

// cmpFrac 은 a1/b1 과 a2/b2 를 정확히 비교한다(-1, 0, 1). b 는 양수여야 한다.
func cmpFrac(a1, b1, a2, b2 int64) int {
	l := new(big.Int).Mul(big.NewInt(a1), big.NewInt(b2))
	r := new(big.Int).Mul(big.NewInt(a2), big.NewInt(b1))
	return l.Cmp(r)
}
