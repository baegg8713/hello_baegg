package pages

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jmoiron/sqlx"

	"searchproxy/internal/core"
)

type snapshotBody struct {
	Hash     string `json:"hash"`
	Ranked   int    `json:"ranked"`
	Excluded int    `json:"excluded"`
}

// check 는 공개 전에 설정·비교 대상·필수 정보를 검사하고 기본 입력의 결과를 반환한다.
func (e Engine) check(ctx context.Context, q sqlx.QueryerContext, p Page, now time.Time) (View, error) {
	in, err := DefaultInput(p)
	if err != nil {
		return View{}, fmt.Errorf("%w: %v", ErrNotPublishable, err)
	}
	v, err := e.Evaluate(ctx, q, p, in, now)
	if err != nil {
		return v, err
	}
	if len(v.Result.Ranked) == 0 {
		return v, fmt.Errorf("%w: 기본 조건에서 유효한 후보가 없습니다", ErrNotPublishable)
	}
	return v, nil
}

// Check 는 공개하지 않고 공개 가능 여부만 검사한다(미리보기·발행 전 검증용).
func (e Engine) Check(ctx context.Context, q sqlx.QueryerContext, p Page, now time.Time) (View, error) {
	return e.check(ctx, q, p, now)
}

// SetPublished 는 질문을 공개하거나 비공개로 바꾼다. 공개할 때만 검사한다.
// 변경, 스냅샷, 감사 로그, 후속 작업(색인 알림)은 한 트랜잭션에서 저장한다.
func (e Engine) SetPublished(ctx context.Context, db *sqlx.DB, adminID, pageID int64, publish bool, now time.Time) error {
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var locked int64
	if err := tx.GetContext(ctx, &locked, `SELECT id FROM compare_pages WHERE id = $1 FOR UPDATE`, pageID); err != nil {
		return ErrNotFound
	}
	p, err := PageByID(ctx, tx, pageID)
	if err != nil {
		return err
	}
	hash, version, lastmod := p.ResultHash, p.Version, p.Lastmod
	if publish {
		v, err := e.check(ctx, tx, p, now)
		if err != nil {
			return err
		}
		if v.Hash != p.ResultHash || !p.Published {
			hash, version, lastmod = v.Hash, p.Version+1, now
			body, _ := json.Marshal(snapshotBody{v.Hash, len(v.Result.Ranked), len(v.Result.Excluded)})
			if _, err := tx.ExecContext(ctx, `INSERT INTO page_snapshots (page_id, version, result_hash, body) VALUES ($1,$2,$3,$4)`, p.ID, version, hash, body); err != nil {
				return err
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE compare_pages SET published=$2, version=$3, result_hash=$4, lastmod=$5 WHERE id=$1`, p.ID, publish, version, hash, lastmod); err != nil {
		return err
	}
	action := "page.unpublish"
	if publish {
		action = "page.publish"
	}
	if err := core.Audit(ctx, tx, adminID, action, "page", p.ID, map[string]any{"published": p.Published, "version": p.Version}, map[string]any{"published": publish, "version": version}); err != nil {
		return err
	}
	if err := revision(ctx, tx, p.ID, adminID, action, snapshotOf(e.inputOf(ctx, tx, p))); err != nil {
		return err
	}
	if err := core.Enqueue(ctx, tx, "indexnow", map[string]string{"path": p.Path}, now); err != nil {
		return err
	}
	return tx.Commit()
}

// Refresh 는 공개 질문의 기본 결과를 다시 계산해 실제로 바뀐 질문만 버전과 lastmod 를 갱신한다.
// 가격 변경이 없어도 유효 시간이 지나면 결과가 바뀌므로 주기적으로 호출한다. 바뀐 경로를 반환한다.
func (e Engine) Refresh(ctx context.Context, db *sqlx.DB, now time.Time) ([]string, error) {
	ps, err := ListPages(ctx, db, true)
	if err != nil {
		return nil, err
	}
	var changed []string
	for _, p := range ps {
		in, err := DefaultInput(p)
		if err != nil {
			continue
		}
		v, err := e.Evaluate(ctx, db, p, in, now)
		if err != nil || v.Hash == p.ResultHash {
			continue
		}
		tx, err := db.BeginTxx(ctx, nil)
		if err != nil {
			return changed, err
		}
		body, _ := json.Marshal(snapshotBody{v.Hash, len(v.Result.Ranked), len(v.Result.Excluded)})
		res, e1 := tx.ExecContext(ctx, `UPDATE compare_pages SET version = version + 1, result_hash = $2, lastmod = $3 WHERE id = $1 AND result_hash = $4`, p.ID, v.Hash, now, p.ResultHash)
		var n int64
		if e1 == nil {
			n, _ = res.RowsAffected()
		}
		if e1 != nil || n == 0 { // 다른 갱신이 먼저 반영했다
			tx.Rollback()
			continue
		}
		_, e2 := tx.ExecContext(ctx, `INSERT INTO page_snapshots (page_id, version, result_hash, body) VALUES ($1,$2,$3,$4)`, p.ID, p.Version+1, v.Hash, body)
		e3 := core.Enqueue(ctx, tx, "indexnow", map[string]string{"path": p.Path}, now)
		if e2 != nil || e3 != nil {
			tx.Rollback()
			continue
		}
		if err := tx.Commit(); err != nil {
			return changed, err
		}
		changed = append(changed, p.Path)
	}
	return changed, nil
}
