package web

import (
	"net/http"
	"sync"
	"time"
)

type cacheEntry struct {
	status  int
	body    []byte
	expires time.Time
	gen     uint64
}

// pageCache 는 공개 비교 페이지의 메모리 캐시다.
// 가격·재고·권한이 바뀌면 Invalidate 로 모든 조건 주소를 한꺼번에 비운다.
type pageCache struct {
	mu      sync.Mutex
	gen     uint64
	entries map[string]cacheEntry
}

const maxCacheEntries = 500

func newPageCache() *pageCache { return &pageCache{entries: map[string]cacheEntry{}} }

func (c *pageCache) get(key string, now time.Time) (body []byte, status int, ttl time.Duration, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, found := c.entries[key]
	if !found {
		return nil, 0, 0, false
	}
	if e.gen != c.gen || !now.Before(e.expires) {
		delete(c.entries, key)
		return nil, 0, 0, false
	}
	return e.body, e.status, e.expires.Sub(now), true
}

// put 은 ttl 이 0 이하이면 저장하지 않는다. gen 은 계산을 시작하기 전에 읽은 세대여야 한다.
func (c *pageCache) put(key string, status int, body []byte, ttl time.Duration, now time.Time, gen uint64) {
	if ttl <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if gen != c.gen {
		return // 계산 도중 데이터가 바뀌었다
	}
	if len(c.entries) >= maxCacheEntries {
		c.entries = map[string]cacheEntry{}
	}
	c.entries[key] = cacheEntry{status: status, body: body, expires: now.Add(ttl), gen: gen}
}

func (c *pageCache) generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gen
}

// Invalidate 는 캐시된 모든 결과를 무효화한다.
func (c *pageCache) Invalidate() {
	c.mu.Lock()
	c.gen++
	c.entries = map[string]cacheEntry{}
	c.mu.Unlock()
}

// InvalidateCache 는 외부(작업 실행기 등)에서 호출할 수 있다.
func (s *Server) InvalidateCache() { s.cache.Invalidate() }

func writeCached(w http.ResponseWriter, status int, body []byte, ttl time.Duration) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	setCacheControl(w, ttl)
	w.WriteHeader(status)
	w.Write(body)
}

// setCacheControl 은 브라우저와 CDN 에도 같은 수명을 알린다. 수명이 없으면 저장하지 않게 한다.
func setCacheControl(w http.ResponseWriter, ttl time.Duration) {
	if ttl <= 0 {
		w.Header().Set("Cache-Control", "no-store")
		return
	}
	scope := "public"
	if w.Header().Get("Set-Cookie") != "" {
		scope = "private" // 쿠키가 붙은 응답을 공유 캐시가 저장하지 않게 한다
	}
	w.Header().Set("Cache-Control", scope+", max-age="+itoa(int64(ttl.Seconds())))
}
