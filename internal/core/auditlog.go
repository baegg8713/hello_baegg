package core

import (
	"context"
	"database/sql"
	"time"

	"github.com/jmoiron/sqlx"
)

// AuditEntry 는 변경 이력 한 건이다.
type AuditEntry struct {
	ID        int64          `db:"id"`
	AdminID   sql.NullInt64  `db:"admin_id"`
	Admin     sql.NullString `db:"admin_name"`
	Action    string         `db:"action"`
	Entity    string         `db:"entity"`
	EntityID  sql.NullInt64  `db:"entity_id"`
	Before    []byte         `db:"before"`
	After     []byte         `db:"after"`
	CreatedAt time.Time      `db:"created_at"`
}

// AuditFilter 는 변경 이력 검색 조건이다. 빈 값은 조건 없음이다.
type AuditFilter struct {
	Entity   string
	EntityID int64
	Action   string
	AdminID  int64
	Page     PageReq
}

// SearchAudit 는 변경 이력을 최신순으로 조회한다.
func SearchAudit(ctx context.Context, q sqlx.QueryerContext, f AuditFilter) (Paged[AuditEntry], error) {
	f.Page = f.Page.Normalize()
	where := ` WHERE ($1 = '' OR a.entity = $1) AND ($2 = 0 OR a.entity_id = $2) AND ($3 = '' OR a.action LIKE $3 || '%') AND ($4 = 0 OR a.admin_id = $4)`
	args := []any{f.Entity, f.EntityID, f.Action, f.AdminID}
	out := Paged[AuditEntry]{Page: f.Page.Page, PerPage: f.Page.PerPage}
	if err := sqlx.GetContext(ctx, q, &out.Total, `SELECT count(*) FROM audit_logs a`+where, args...); err != nil {
		return out, err
	}
	err := sqlx.SelectContext(ctx, q, &out.Items, `SELECT a.id, a.admin_id, ad.username AS admin_name, a.action, a.entity, a.entity_id, a.before, a.after, a.created_at
		FROM audit_logs a LEFT JOIN admins ad ON ad.id = a.admin_id`+where+` ORDER BY a.id DESC LIMIT $5 OFFSET $6`,
		append(args, f.Page.Limit(), f.Page.Offset())...)
	return out, err
}
