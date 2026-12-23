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

// check 는 공개 전에 비교 대상과 필수 정보를 검사한다.
func check(ctx context.Context, q sqlx.QueryerContext, p Page, now time.Time) (View, error) {
	var n int
	if err := sqlx.GetContext(ctx, q, &n, `SELECT count(*) FROM compare_page_variants WHERE page_id = $1`, p.ID); err != nil {
		return View{}, err
	}
	if n == 0 {
		return View{}, fmt.Errorf("%w: 비교 대상 규격이 없습니다", ErrNotPublishable)
	}
	if p.Mode == ModeApplStacking && (p.Cfg.KitPrice == nil || p.Cfg.WorkFee == nil || p.Cfg.StackEvidence == "") {
		return View{}, fmt.Errorf("%w: 직렬 설치 호환 근거, 키트 가격, 추가 작업비가 필요합니다", ErrNotPublishable)
	}
	in, err := DefaultInput(p)
	if err != nil {
		return View{}, fmt.Errorf("%w: %v", ErrNotPublishable, err)
	}
	v, err := Evaluate(ctx, q, p, in, now)
	if err != nil {
		return v, err
	}
	if len(v.Result.Ranked) == 0 {
		return v, fmt.Errorf("%w: 기본 조건에서 유효한 후보가 없습니다", ErrNotPublishable)
	}
	return v, nil
}

// SetPublished 는 질문을 공개하거나 비공개로 바꾼다. 공개할 때만 검사한다.
// 변경, 스냅샷, 감사 로그, 후속 작업(색인 알림)은 한 트랜잭션에서 저장한다.
func SetPublished(ctx context.Context, db *sqlx.DB, adminID, pageID int64, publish bool, now time.Time) error {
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
	hash := p.ResultHash
	version := p.Version
	lastmod := p.Lastmod
	if publish {
		v, err := check(ctx, tx, p, now)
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
	before, _ := json.Marshal(map[string]any{"published": p.Published, "version": p.Version})
	after, _ := json.Marshal(map[string]any{"published": publish, "version": version})
	if _, err := tx.ExecContext(ctx, `INSERT INTO audit_logs (admin_id, action, entity, entity_id, before, after) VALUES ($1,$2,'page',$3,$4,$5)`, adminID, action, p.ID, before, after); err != nil {
		return err
	}
	if err := core.Enqueue(ctx, tx, "indexnow", map[string]string{"path": p.Path}, now); err != nil {
		return err
	}
	return tx.Commit()
}

// Refresh 는 공개 질문의 기본 결과를 다시 계산해 실제로 바뀐 질문만 버전과 lastmod 를 갱신한다.
// 가격 변경이 없어도 유효 시간이 지나면 결과가 바뀌므로 주기적으로 호출한다. 바뀐 경로를 반환한다.
func Refresh(ctx context.Context, db *sqlx.DB, now time.Time) ([]string, error) {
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
		v, err := Evaluate(ctx, db, p, in, now)
		if err != nil || v.Hash == p.ResultHash {
			continue
		}
		tx, err := db.BeginTxx(ctx, nil)
		if err != nil {
			return changed, err
		}
		body, _ := json.Marshal(snapshotBody{v.Hash, len(v.Result.Ranked), len(v.Result.Excluded)})
		_, e1 := tx.ExecContext(ctx, `UPDATE compare_pages SET version = version + 1, result_hash = $2, lastmod = $3 WHERE id = $1 AND result_hash = $4`, p.ID, v.Hash, now, p.ResultHash)
		_, e2 := tx.ExecContext(ctx, `INSERT INTO page_snapshots (page_id, version, result_hash, body) VALUES ($1,$2,$3,$4)`, p.ID, p.Version+1, v.Hash, body)
		e3 := core.Enqueue(ctx, tx, "indexnow", map[string]string{"path": p.Path}, now)
		if e1 != nil || e2 != nil || e3 != nil {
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
