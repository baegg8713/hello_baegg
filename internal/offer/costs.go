package offer

import (
	"context"
	"database/sql"
	"regexp"
	"time"

	"github.com/jmoiron/sqlx"

	"searchproxy/internal/compare"
	"searchproxy/internal/core"
)

var kindRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// CostInput 은 판매 조건의 부가 비용 입력이다. Amount nil 은 미확인, 0 은 무료로 확인.
type CostInput struct {
	Kind      string `json:"kind"`
	Basis     string `json:"basis"`
	Amount    *int64 `json:"amount"`
	Required  bool   `json:"required"`
	Region    string `json:"region"`
	WaiveOver *int64 `json:"waive_over"`
	Evidence  string `json:"evidence"`
}

// DefaultBasis 는 비용 종류별 기본 적용 기준이다.
func DefaultBasis(kind string) string {
	switch kind {
	case "option", "region":
		return compare.BasisPerOrder
	}
	return compare.BasisPerUnit
}

// Validate 는 비용 입력을 검사한다. 기준이 비어 있으면 기본값을 채운다.
func (c *CostInput) Validate() error {
	if !kindRe.MatchString(c.Kind) {
		return Invalid("비용 종류 코드가 올바르지 않습니다: %q", c.Kind)
	}
	if c.Basis == "" {
		c.Basis = DefaultBasis(c.Kind)
	}
	switch c.Basis {
	case compare.BasisPerOrder, compare.BasisPerLine, compare.BasisPerUnit:
	default:
		return Invalid("적용 기준이 올바르지 않습니다: %q", c.Basis)
	}
	if c.Amount != nil && *c.Amount < 0 {
		return Invalid("비용은 음수일 수 없습니다")
	}
	if c.WaiveOver != nil && *c.WaiveOver <= 0 {
		return Invalid("면제 기준 금액은 0보다 커야 합니다")
	}
	if c.Region == "" {
		c.Region = "*"
	}
	if !regionRe.MatchString(c.Region) {
		return Invalid("지역 이름이 올바르지 않습니다: %q", c.Region)
	}
	return nil
}

// UpsertCost 는 (판매 조건, 종류, 지역) 의 비용을 저장한다.
func UpsertCost(ctx context.Context, ex sqlx.ExecerContext, offerID int64, c CostInput) error {
	if err := c.Validate(); err != nil {
		return err
	}
	_, err := ex.ExecContext(ctx, `INSERT INTO offer_costs (offer_id, kind, basis, amount, required, region, waive_over, evidence, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,now())
		ON CONFLICT (offer_id, kind, region) DO UPDATE SET basis = EXCLUDED.basis, amount = EXCLUDED.amount, required = EXCLUDED.required,
			waive_over = EXCLUDED.waive_over, evidence = EXCLUDED.evidence, updated_at = now()`,
		offerID, c.Kind, c.Basis, c.Amount, c.Required, c.Region, c.WaiveOver, c.Evidence)
	return err
}

// CostRow 는 저장된 부가 비용이다.
type CostRow struct {
	Kind      string        `db:"kind" json:"kind"`
	Basis     string        `db:"basis" json:"basis"`
	Amount    sql.NullInt64 `db:"amount" json:"-"`
	Required  bool          `db:"required" json:"required"`
	Region    string        `db:"region" json:"region"`
	WaiveOver sql.NullInt64 `db:"waive_over" json:"-"`
	Evidence  string        `db:"evidence" json:"evidence"`
}

// ListCosts 는 판매 조건의 부가 비용을 반환한다.
func ListCosts(ctx context.Context, q sqlx.QueryerContext, offerID int64) ([]CostRow, error) {
	var rows []CostRow
	err := sqlx.SelectContext(ctx, q, &rows, `SELECT kind, basis, amount, required, region, waive_over, evidence FROM offer_costs WHERE offer_id = $1 ORDER BY kind, region`, offerID)
	return rows, err
}

// SetCost 는 판매 조건의 부가 비용 하나를 저장하고 변경 이력을 남긴다. 결과를 다시 계산하도록 작업도 남긴다.
func SetCost(ctx context.Context, db *sqlx.DB, adminID, offerID int64, c CostInput, now time.Time) error {
	if err := c.Validate(); err != nil {
		return err
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var locked int64
	if err := tx.GetContext(ctx, &locked, `SELECT id FROM offers WHERE id = $1 FOR UPDATE`, offerID); err != nil {
		return ErrNotFound
	}
	var before sql.NullInt64
	hadRow := true
	if err := tx.GetContext(ctx, &before, `SELECT amount FROM offer_costs WHERE offer_id = $1 AND kind = $2 AND region = $3`, offerID, c.Kind, c.Region); err != nil {
		hadRow = false
	}
	if err := UpsertCost(ctx, tx, offerID, c); err != nil {
		return err
	}
	if err := core.Audit(ctx, tx, adminID, "offer.cost.set", "offer", offerID,
		map[string]any{"kind": c.Kind, "region": c.Region, "existed": hadRow, "amount": nullPtr(before)}, c); err != nil {
		return err
	}
	if err := core.Enqueue(ctx, tx, "page.refresh", map[string]int64{"offer_id": offerID}, now); err != nil {
		return err
	}
	return tx.Commit()
}

// RemoveCost 는 부가 비용 행을 지운다. 지우면 그 종류는 미확인으로 취급되어 해당 비용을 요구하는 질문에서 제외된다.
func RemoveCost(ctx context.Context, db *sqlx.DB, adminID, offerID int64, kind, region string, now time.Time) error {
	if region == "" {
		region = "*"
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `DELETE FROM offer_costs WHERE offer_id = $1 AND kind = $2 AND region = $3`, offerID, kind, region)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if err := core.Audit(ctx, tx, adminID, "offer.cost.remove", "offer", offerID, map[string]any{"kind": kind, "region": region}, nil); err != nil {
		return err
	}
	if err := core.Enqueue(ctx, tx, "page.refresh", map[string]int64{"offer_id": offerID}, now); err != nil {
		return err
	}
	return tx.Commit()
}
