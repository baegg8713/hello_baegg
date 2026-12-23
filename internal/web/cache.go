package web

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"sync"
	"time"
)

type cacheEntry struct {
	ads     bool // 광고 허용 후보만 있는 결과인가(실험 노출 집계용)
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

func (c *pageCache) get(key string, now time.Time) (body []byte, status int, ttl time.Duration, ads bool, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, found := c.entries[key]
	if !found {
		return nil, 0, 0, false, false
	}
	if e.gen != c.gen || !now.Before(e.expires) {
		delete(c.entries, key)
		return nil, 0, 0, false, false
	}
	return e.body, e.status, e.expires.Sub(now), e.ads, true
}

// put 은 ttl 이 0 이하이면 저장하지 않는다. gen 은 계산을 시작하기 전에 읽은 세대여야 한다.
func (c *pageCache) put(key string, status int, body []byte, ttl time.Duration, now time.Time, gen uint64, ads bool) {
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
	c.entries[key] = cacheEntry{status: status, body: body, expires: now.Add(ttl), gen: gen, ads: ads}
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

// writeCached 는 공개 비교 페이지 응답을 쓴다. 브라우저와 CDN 에는 저장 후 재검증(no-cache)만 허용하고
// ETag 로 변경 여부를 확인하게 한다. 서버 내부 캐시가 5분·가격 만료 중 짧은 쪽을 지키므로,
// 가격·품절·권한이 바뀐 뒤에도 외부 캐시가 이전 응답을 그대로 내보내지 않는다.
func writeCached(w http.ResponseWriter, r *http.Request, status int, body []byte, ttl time.Duration) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	if status != http.StatusOK || ttl <= 0 {
		h.Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		w.Write(body)
		return
	}
	sum := sha256.Sum256(body)
	etag := `W/"` + hex.EncodeToString(sum[:8]) + `"`
	h.Set("ETag", etag)
	h.Set("Cache-Control", "no-cache")
	if match := r.Header.Get("If-None-Match"); match != "" && match == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.WriteHeader(status)
	w.Write(body)
}
