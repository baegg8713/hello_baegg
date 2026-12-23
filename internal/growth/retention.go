package growth

import (
	"context"
	"time"

	"github.com/jmoiron/sqlx"
)

// DefaultRetention 은 방문 기록 보관 기간이다.
const DefaultRetention = 180 * 24 * time.Hour

// PurgeResult 는 보관 기간이 지나 정리한 건수다.
type PurgeResult struct {
	Sessions, Visitors, Clicks, Crawler, Stats int64
}

// Purge 는 보관 기간이 지난 방문 기록을 지운다.
//   - 세션·페이지 조회·비교 이벤트·방문자: 삭제(연쇄)
//   - 판매처 이동 기록: 수익 집계가 남도록 행은 두고 방문자·세션 식별자만 지운다
//   - 크롤러 기록과 요청 지표: 삭제
//
// 반복 실행해도 같은 결과다(멱등).
func Purge(ctx context.Context, db *sqlx.DB, now time.Time, retention time.Duration) (PurgeResult, error) {
	cut := now.Add(-retention)
	var r PurgeResult
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return r, err
	}
	defer tx.Rollback()
	exec := func(q string) (int64, error) {
		res, err := tx.ExecContext(ctx, q, cut)
		if err != nil {
			return 0, err
		}
		return res.RowsAffected()
	}
	if r.Clicks, err = exec(`UPDATE outbound_clicks SET visitor_id = '', session_id = NULL WHERE created_at < $1 AND (visitor_id <> '' OR session_id IS NOT NULL)`); err != nil {
		return r, err
	}
	if r.Sessions, err = exec(`DELETE FROM visit_sessions WHERE last_seen_at < $1`); err != nil {
		return r, err
	}
	if r.Visitors, err = exec(`DELETE FROM visitors v WHERE v.last_seen < $1 AND NOT EXISTS (SELECT 1 FROM visit_sessions s WHERE s.visitor_id = v.id)`); err != nil {
		return r, err
	}
	if r.Crawler, err = exec(`DELETE FROM crawler_hits WHERE created_at < $1`); err != nil {
		return r, err
	}
	if _, err = exec(`DELETE FROM visits WHERE created_at < $1`); err != nil {
		return r, err
	}
	if r.Stats, err = exec(`DELETE FROM request_stats WHERE hour < $1`); err != nil {
		return r, err
	}
	if _, err = exec(`DELETE FROM cache_stats WHERE hour < $1`); err != nil {
		return r, err
	}
	return r, tx.Commit()
}
