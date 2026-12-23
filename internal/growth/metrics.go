package growth

import (
	"context"
	"sync"
	"time"

	"github.com/jmoiron/sqlx"
)

type reqKey struct {
	hour   time.Time
	route  string
	status int
}

type reqAgg struct{ n, totalMS, maxMS int64 }

type cacheAgg struct{ hits, misses int64 }

// Metrics 는 요청 수·응답 시간·캐시 적중을 메모리에 모았다가 Flush 로 시간 단위 집계에 더한다.
type Metrics struct {
	mu    sync.Mutex
	req   map[reqKey]*reqAgg
	cache map[time.Time]*cacheAgg
}

// NewMetrics 는 빈 집계기를 만든다.
func NewMetrics() *Metrics {
	return &Metrics{req: map[reqKey]*reqAgg{}, cache: map[time.Time]*cacheAgg{}}
}

func hourOf(t time.Time) time.Time { return t.UTC().Truncate(time.Hour) }

// ObserveRequest 는 라우트 패턴(경로 매개변수 제외) 단위로 요청을 센다.
func (m *Metrics) ObserveRequest(now time.Time, route string, status int, d time.Duration) {
	k := reqKey{hourOf(now), route, status / 100}
	ms := d.Milliseconds()
	m.mu.Lock()
	a := m.req[k]
	if a == nil {
		a = &reqAgg{}
		m.req[k] = a
	}
	a.n++
	a.totalMS += ms
	if ms > a.maxMS {
		a.maxMS = ms
	}
	m.mu.Unlock()
}

// ObserveCache 는 서버 캐시 적중·미적중을 센다.
func (m *Metrics) ObserveCache(now time.Time, hit bool) {
	h := hourOf(now)
	m.mu.Lock()
	a := m.cache[h]
	if a == nil {
		a = &cacheAgg{}
		m.cache[h] = a
	}
	if hit {
		a.hits++
	} else {
		a.misses++
	}
	m.mu.Unlock()
}

// Flush 는 모아 둔 값을 DB 에 더하고 메모리를 비운다. 실패하면 값을 돌려놓아 다음 Flush 에서 다시 시도한다.
func (m *Metrics) Flush(ctx context.Context, db *sqlx.DB) error {
	m.mu.Lock()
	req, cache := m.req, m.cache
	m.req, m.cache = map[reqKey]*reqAgg{}, map[time.Time]*cacheAgg{}
	m.mu.Unlock()
	restore := func() {
		m.mu.Lock()
		for k, a := range req {
			cur := m.req[k]
			if cur == nil {
				m.req[k] = a
				continue
			}
			cur.n += a.n
			cur.totalMS += a.totalMS
			if a.maxMS > cur.maxMS {
				cur.maxMS = a.maxMS
			}
		}
		for k, a := range cache {
			cur := m.cache[k]
			if cur == nil {
				m.cache[k] = a
				continue
			}
			cur.hits += a.hits
			cur.misses += a.misses
		}
		m.mu.Unlock()
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		restore()
		return err
	}
	defer tx.Rollback()
	for k, a := range req {
		if _, err := tx.ExecContext(ctx, `INSERT INTO request_stats (hour, route, status_class, requests, total_ms, max_ms) VALUES ($1,$2,$3,$4,$5,$6)
			ON CONFLICT (hour, route, status_class) DO UPDATE SET requests = request_stats.requests + EXCLUDED.requests,
			total_ms = request_stats.total_ms + EXCLUDED.total_ms, max_ms = GREATEST(request_stats.max_ms, EXCLUDED.max_ms)`,
			k.hour, k.route, k.status, a.n, a.totalMS, a.maxMS); err != nil {
			restore()
			return err
		}
	}
	for h, a := range cache {
		if _, err := tx.ExecContext(ctx, `INSERT INTO cache_stats (hour, hits, misses) VALUES ($1,$2,$3)
			ON CONFLICT (hour) DO UPDATE SET hits = cache_stats.hits + EXCLUDED.hits, misses = cache_stats.misses + EXCLUDED.misses`, h, a.hits, a.misses); err != nil {
			restore()
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		restore()
		return err
	}
	return nil
}
