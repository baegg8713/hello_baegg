package core

import (
	"context"
	"encoding/json"

	"github.com/jmoiron/sqlx"
)

// Audit 는 변경 이력(수정자, 시각, 변경 전후 값)을 기록한다. 변경과 같은 트랜잭션에서 호출한다.
func Audit(ctx context.Context, ex sqlx.ExecerContext, adminID int64, action, entity string, entityID int64, before, after any) error {
	var bj, aj []byte
	var err error
	if before != nil {
		if bj, err = json.Marshal(before); err != nil {
			return err
		}
	}
	if after != nil {
		if aj, err = json.Marshal(after); err != nil {
			return err
		}
	}
	var admin any
	if adminID != 0 {
		admin = adminID
	}
	_, err = ex.ExecContext(ctx, `INSERT INTO audit_logs (admin_id, action, entity, entity_id, before, after) VALUES ($1,$2,$3,$4,$5,$6)`,
		admin, action, entity, entityID, nullJSON(bj), nullJSON(aj))
	return err
}

func nullJSON(b []byte) any {
	if b == nil {
		return nil
	}
	return b
}
