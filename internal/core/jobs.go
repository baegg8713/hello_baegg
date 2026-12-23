package core

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jmoiron/sqlx"
)

// Handler 는 작업 종류별 처리 함수다. 오류를 반환하면 지수 백오프로 재시도한다.
type Handler func(ctx context.Context, payload json.RawMessage) error

// Enqueue 는 작업을 저장한다.
func Enqueue(ctx context.Context, ex sqlx.ExecerContext, kind string, payload any, runAt time.Time) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = ex.ExecContext(ctx, `INSERT INTO jobs (kind, payload, run_at) VALUES ($1,$2,$3)`, kind, b, runAt)
	return err
}

// RunDue 는 실행 시각이 된 작업을 처리하고 처리한 건수를 반환한다.
// 실패한 작업은 attempts 를 올리고 다음 시도 시각을 뒤로 미뤄 저장한다(재시도).
func RunDue(ctx context.Context, db *sqlx.DB, now time.Time, handlers map[string]Handler) (int, error) {
	done := 0
	for {
		tx, err := db.BeginTxx(ctx, nil)
		if err != nil {
			return done, err
		}
		var j struct {
			ID       int64           `db:"id"`
			Kind     string          `db:"kind"`
			Payload  json.RawMessage `db:"payload"`
			Attempts int             `db:"attempts"`
		}
		err = tx.GetContext(ctx, &j, `SELECT id, kind, payload, attempts FROM jobs
			WHERE done_at IS NULL AND run_at <= $1 ORDER BY run_at, id LIMIT 1 FOR UPDATE SKIP LOCKED`, now)
		if err != nil {
			tx.Rollback()
			if isNoRows(err) {
				return done, nil
			}
			return done, err
		}
		h, ok := handlers[j.Kind]
		var herr error
		if !ok {
			herr = fmt.Errorf("처리기가 없는 작업 종류: %s", j.Kind)
		} else {
			herr = h(ctx, j.Payload)
		}
		if herr != nil {
			backoff := time.Minute << min(j.Attempts, 6)
			_, err = tx.ExecContext(ctx, `UPDATE jobs SET attempts = attempts + 1, last_error = $2, run_at = $3 WHERE id = $1`, j.ID, herr.Error(), now.Add(backoff))
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE jobs SET done_at = $2, attempts = attempts + 1, last_error = NULL WHERE id = $1`, j.ID, now)
		}
		if err != nil {
			tx.Rollback()
			return done, err
		}
		if err := tx.Commit(); err != nil {
			return done, err
		}
		done++
		if herr != nil && done > 1000 {
			return done, nil
		}
	}
}
