package core

// PageReq 는 목록 조회의 페이지 요청이다. 1 부터 시작한다.
type PageReq struct {
	Page    int
	PerPage int
}

// Normalize 는 범위를 벗어난 값을 기본값으로 바꾼다(페이지당 기본 25, 최대 200).
func (p PageReq) Normalize() PageReq {
	if p.Page < 1 {
		p.Page = 1
	}
	if p.PerPage < 1 {
		p.PerPage = 25
	}
	if p.PerPage > 200 {
		p.PerPage = 200
	}
	return p
}

// Offset 은 SQL OFFSET 값이다.
func (p PageReq) Offset() int { p = p.Normalize(); return (p.Page - 1) * p.PerPage }

// Limit 은 SQL LIMIT 값이다.
func (p PageReq) Limit() int { return p.Normalize().PerPage }

// Paged 는 한 페이지 분량의 목록과 전체 건수다.
type Paged[T any] struct {
	Items   []T
	Total   int
	Page    int
	PerPage int
}

// Pages 는 전체 페이지 수다.
func (p Paged[T]) Pages() int {
	if p.PerPage <= 0 {
		return 1
	}
	n := (p.Total + p.PerPage - 1) / p.PerPage
	if n < 1 {
		n = 1
	}
	return n
}

// HasPrev, HasNext, PrevPage, NextPage 는 템플릿용 도우미다.
func (p Paged[T]) HasPrev() bool { return p.Page > 1 }
func (p Paged[T]) HasNext() bool { return p.Page < p.Pages() }
func (p Paged[T]) PrevPage() int { return p.Page - 1 }
func (p Paged[T]) NextPage() int { return p.Page + 1 }
