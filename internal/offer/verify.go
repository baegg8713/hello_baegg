package offer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/jmoiron/sqlx"

	"searchproxy/internal/core"
)

// Opt 는 NULL 을 허용하는 값의 수정 요청이다. Set 이 false 면 변경하지 않고,
// Set 이 true 이고 Val 이 nil 이면 NULL(미확인, 재고는 제한 없음)로 바꾼다.
type Opt struct {
	Set bool
	Val *int64
}

// Change 는 판매 조건 수정 요청이다. nil·미설정 필드는 변경하지 않는다.
type Change struct {
	Price  *int64
	Stock  Opt
	Status *string
	// Costs 는 비용 종류별 금액 수정이다(지역 '*' 행). 없는 종류는 기본 적용 기준으로 새로 만든다.
	Costs map[string]Opt
	Note  string
}

// ValidStatus 는 허용되는 판매 상태다.
var ValidStatus = map[string]bool{"active": true, "sold_out": true, "suspended": true}

type snapshot struct {
	Price      int64             `json:"price"`
	Stock      *int64            `json:"stock"`
	Status     string            `json:"status"`
	Costs      map[string]*int64 `json:"costs"`
	VerifiedAt time.Time         `json:"verified_at"`
}

// Verify 는 판매 조건을 수정하고 재확인 시각을 갱신한다.
// 판매 조건, 비용, 확인 이력, 감사 로그, 후속 작업(결과 재계산)을 한 트랜잭션에서 저장하며 하나라도 실패하면 아무것도 저장하지 않는다.
func Verify(ctx context.Context, db *sqlx.DB, adminID, offerID int64, ch Change, now time.Time) error {
	if ch.Price != nil && *ch.Price <= 0 {
		return Invalid("가격은 1원 이상이어야 합니다")
	}
	if ch.Status != nil && !ValidStatus[*ch.Status] {
		return Invalid("상태 값이 올바르지 않습니다")
	}
	if ch.Stock.Val != nil && *ch.Stock.Val < 0 {
		return Invalid("재고는 음수일 수 없습니다")
	}
	for kind, o := range ch.Costs {
		if !kindRe.MatchString(kind) {
			return Invalid("비용 종류 코드가 올바르지 않습니다: %q", kind)
		}
		if o.Val != nil && *o.Val < 0 {
			return Invalid("비용은 음수일 수 없습니다")
		}
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var cur struct {
		Price      int64         `db:"price"`
		Stock      sql.NullInt64 `db:"stock"`
		Status     string        `db:"status"`
		VerifiedAt time.Time     `db:"verified_at"`
		SellerID   int64         `db:"seller_id"`
		PolicyID   sql.NullInt64 `db:"shipping_policy_id"`
	}
	if err := tx.GetContext(ctx, &cur, `SELECT price, stock, status, verified_at, seller_id, shipping_policy_id FROM offers WHERE id = $1 FOR UPDATE`, offerID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	costs := map[string]*int64{}
	var crs []struct {
		Kind   string        `db:"kind"`
		Amount sql.NullInt64 `db:"amount"`
	}
	if err := tx.SelectContext(ctx, &crs, `SELECT kind, amount FROM offer_costs WHERE offer_id = $1 AND region = '*'`, offerID); err != nil {
		return err
	}
	for _, c := range crs {
		costs[c.Kind] = nullPtr(c.Amount)
	}
	before := snapshot{Price: cur.Price, Stock: nullPtr(cur.Stock), Status: cur.Status, Costs: copyCosts(costs), VerifiedAt: cur.VerifiedAt}
	after := snapshot{Price: cur.Price, Stock: before.Stock, Status: cur.Status, Costs: copyCosts(costs), VerifiedAt: now}
	if ch.Price != nil {
		after.Price = *ch.Price
	}
	if ch.Stock.Set {
		after.Stock = ch.Stock.Val
	}
	if ch.Status != nil {
		after.Status = *ch.Status
	}
	for kind, o := range ch.Costs {
		if o.Set {
			after.Costs[kind] = o.Val
		}
	}

	if _, err := tx.ExecContext(ctx, `UPDATE offers SET price=$2, stock=$3, status=$4, verified_at=$5, updated_at=$5 WHERE id=$1`,
		offerID, after.Price, after.Stock, after.Status, now); err != nil {
		return err
	}
	for kind, o := range ch.Costs {
		if !o.Set {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO offer_costs (offer_id, kind, basis, amount, required, region, updated_at) VALUES ($1,$2,$3,$4,$5,'*',$6)
			ON CONFLICT (offer_id, kind, region) DO UPDATE SET amount = EXCLUDED.amount, updated_at = EXCLUDED.updated_at`,
			offerID, kind, DefaultBasis(kind), o.Val, kind == "option", now); err != nil {
			return err
		}
	}
	// 확인 당시 적용 중이던 배송 정책 행을 이력에 남긴다.
	var policyAt sql.NullInt64
	if cur.PolicyID.Valid {
		err := tx.GetContext(ctx, &policyAt, `SELECT sp.id FROM shipping_policies sp
			WHERE sp.seller_id = $1 AND sp.active AND sp.valid_from <= $3 AND (sp.valid_to IS NULL OR sp.valid_to > $3)
			  AND sp.policy_key = (SELECT policy_key FROM shipping_policies WHERE id = $2) ORDER BY sp.version DESC LIMIT 1`, cur.SellerID, cur.PolicyID.Int64, now)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if !policyAt.Valid {
			policyAt = cur.PolicyID
		}
	}
	if err := insertObservation(ctx, tx, offerID, now, after, policyAt, adminID, ch.Note); err != nil {
		return err
	}
	if err := core.Audit(ctx, tx, adminID, "offer.verify", "offer", offerID, before, after); err != nil {
		return err
	}
	if err := core.Enqueue(ctx, tx, "page.refresh", map[string]int64{"offer_id": offerID}, now); err != nil {
		return err
	}
	return tx.Commit()
}

func copyCosts(m map[string]*int64) map[string]*int64 {
	out := make(map[string]*int64, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func insertObservation(ctx context.Context, ex sqlx.ExecerContext, offerID int64, at time.Time, s snapshot, policy sql.NullInt64, adminID int64, note string) error {
	costsJSON, err := jsonOf(s.Costs)
	if err != nil {
		return err
	}
	_, err = ex.ExecContext(ctx, `INSERT INTO offer_observations (offer_id, observed_at, price, stock, status, shipping_policy_id, option_fee, install_fee, removal_fee, costs, admin_id, note)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
		offerID, at, s.Price, s.Stock, s.Status, nullInt(policy), s.Costs["option"], s.Costs["install"], s.Costs["removal"], costsJSON, nullID(adminID), note)
	return err
}

func nullInt(n sql.NullInt64) any {
	if !n.Valid {
		return nil
	}
	return n.Int64
}

func jsonOf(v any) ([]byte, error) { return json.Marshal(v) }
