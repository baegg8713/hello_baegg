package offer

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jmoiron/sqlx"

	"searchproxy/internal/core"
)

// RegionRule 은 정책의 지역별 규칙이다. Surcharge nil 은 미확인이다.
type RegionRule struct {
	Region      string `db:"region" json:"region"`
	Deliverable bool   `db:"deliverable" json:"deliverable"`
	Surcharge   *int64 `db:"surcharge" json:"surcharge"`
}

// Policy 는 판매처의 배송 정책 한 버전이다. 같은 Key 의 행들이 버전이며 덮어쓰지 않는다.
type Policy struct {
	ID            int64        `db:"id" json:"id"`
	SellerID      int64        `db:"seller_id" json:"seller_id"`
	Key           string       `db:"policy_key" json:"key"`
	Name          string       `db:"name" json:"name"`
	Version       int          `db:"version" json:"version"`
	Bundled       bool         `db:"bundled" json:"bundled"`
	PerOrder      *int64       `db:"per_order" json:"per_order"`
	PerUnit       *int64       `db:"per_bundle" json:"per_unit"`
	PerBox        *int64       `db:"per_box" json:"per_box"`
	BundlesPerBox int          `db:"bundles_per_box" json:"bundles_per_box"`
	PerWeight     *int64       `db:"per_weight" json:"per_weight"`
	WeightStepG   int          `db:"weight_step_g" json:"weight_step_g"`
	FreeOver      *int64       `db:"free_over" json:"free_over"`
	Evidence      string       `db:"evidence" json:"evidence"`
	ValidFrom     time.Time    `db:"valid_from" json:"valid_from"`
	ValidTo       *time.Time   `db:"valid_to" json:"valid_to"`
	SupersedesID  *int64       `db:"supersedes_id" json:"supersedes_id"`
	Active        bool         `db:"active" json:"active"`
	Regions       []RegionRule `db:"-" json:"regions,omitempty"`
}

// PolicyInput 은 정책 등록·새 버전 입력이다. 값이 nil 이면 미확인이다.
type PolicyInput struct {
	SellerID      int64        `json:"seller_id"`
	Name          string       `json:"name"`
	Bundled       bool         `json:"bundled"`
	PerOrder      *int64       `json:"per_order"`
	PerUnit       *int64       `json:"per_unit"`
	PerBox        *int64       `json:"per_box"`
	BundlesPerBox int          `json:"bundles_per_box"`
	PerWeight     *int64       `json:"per_weight"`
	WeightStepG   int          `json:"weight_step_g"`
	FreeOver      *int64       `json:"free_over"`
	Evidence      string       `json:"evidence"`
	ValidFrom     *time.Time   `json:"valid_from"`
	ValidTo       *time.Time   `json:"valid_to"`
	Regions       []RegionRule `json:"regions"` // nil 이면 새 버전에서 이전 규칙을 이어받는다
}

var regionRe = regexp.MustCompile(`^(\*|[^\s,]{1,30})$`)

// Validate 는 정책 입력을 검사한다.
func (in PolicyInput) Validate() error {
	if strings.TrimSpace(in.Name) == "" || utf8.RuneCountInString(in.Name) > 100 {
		return Invalid("정책 이름이 필요합니다(100자 이하)")
	}
	for _, v := range []*int64{in.PerOrder, in.PerUnit, in.PerBox, in.PerWeight, in.FreeOver} {
		if v != nil && *v < 0 {
			return Invalid("금액은 음수일 수 없습니다")
		}
	}
	if in.FreeOver != nil && *in.FreeOver == 0 {
		return Invalid("무료배송 기준 금액은 0보다 커야 합니다")
	}
	if in.BundlesPerBox < 0 || in.WeightStepG < 0 {
		return Invalid("상자당 수량과 무게 단계는 음수일 수 없습니다")
	}
	if in.BundlesPerBox > 0 && in.PerBox == nil {
		return Invalid("상자당 수량을 쓰려면 상자당 요금(미확인이 아닌 값)이 필요합니다")
	}
	if in.WeightStepG > 0 && in.PerWeight == nil {
		return Invalid("무게 단계를 쓰려면 단계당 요금이 필요합니다")
	}
	if in.ValidFrom != nil && in.ValidTo != nil && !in.ValidTo.After(*in.ValidFrom) {
		return Invalid("적용 종료 시각은 시작 시각보다 늦어야 합니다")
	}
	seen := map[string]bool{}
	for _, r := range in.Regions {
		if !regionRe.MatchString(r.Region) {
			return Invalid("지역 이름이 올바르지 않습니다: %q", r.Region)
		}
		if seen[r.Region] {
			return Invalid("지역 규칙 중복: %s", r.Region)
		}
		seen[r.Region] = true
		if r.Surcharge != nil && *r.Surcharge < 0 {
			return Invalid("추가 배송비는 음수일 수 없습니다")
		}
	}
	return nil
}

const policyCols = `id, seller_id, policy_key, name, version, bundled, per_order, per_bundle, per_box, bundles_per_box, per_weight, weight_step_g, free_over, evidence, valid_from, valid_to, supersedes_id, active`

func loadRules(ctx context.Context, q sqlx.QueryerContext, policyID int64) ([]RegionRule, error) {
	var rs []RegionRule
	err := sqlx.SelectContext(ctx, q, &rs, `SELECT region, deliverable, surcharge FROM shipping_region_rules WHERE policy_id = $1 ORDER BY region`, policyID)
	return rs, err
}

func insertRules(ctx context.Context, ex sqlx.ExecerContext, policyID int64, rs []RegionRule) error {
	for _, r := range rs {
		if _, err := ex.ExecContext(ctx, `INSERT INTO shipping_region_rules (policy_id, region, deliverable, surcharge) VALUES ($1,$2,$3,$4)`,
			policyID, r.Region, r.Deliverable, r.Surcharge); err != nil {
			return err
		}
	}
	return nil
}

// GetPolicy 는 정책 한 버전을 지역 규칙과 함께 읽는다.
func GetPolicy(ctx context.Context, q sqlx.QueryerContext, id int64) (Policy, error) {
	var p Policy
	if err := sqlx.GetContext(ctx, q, &p, `SELECT `+policyCols+` FROM shipping_policies WHERE id = $1`, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return p, ErrNotFound
		}
		return p, err
	}
	rs, err := loadRules(ctx, q, id)
	p.Regions = rs
	return p, err
}

// CurrentPolicies 는 판매처의 정책 키별 최신 버전(활성 여부 무관)을 반환한다. 판매처 0 이면 전체.
func CurrentPolicies(ctx context.Context, q sqlx.QueryerContext, sellerID int64) ([]Policy, error) {
	var ps []Policy
	err := sqlx.SelectContext(ctx, q, &ps, `SELECT `+policyCols+` FROM shipping_policies sp
		WHERE ($1 = 0 OR seller_id = $1) AND version = (SELECT max(version) FROM shipping_policies x WHERE x.seller_id = sp.seller_id AND x.policy_key = sp.policy_key)
		ORDER BY seller_id, id`, sellerID)
	return ps, err
}

// PolicyHistory 는 정책의 모든 버전을 최신순으로 반환한다.
func PolicyHistory(ctx context.Context, q sqlx.QueryerContext, sellerID int64, key string) ([]Policy, error) {
	var ps []Policy
	err := sqlx.SelectContext(ctx, q, &ps, `SELECT `+policyCols+` FROM shipping_policies WHERE seller_id = $1 AND policy_key = $2 ORDER BY version DESC`, sellerID, key)
	return ps, err
}

// CreatePolicy 는 새 정책(버전 1)을 등록한다.
func CreatePolicy(ctx context.Context, db *sqlx.DB, adminID int64, in PolicyInput, now time.Time) (Policy, error) {
	if err := in.Validate(); err != nil {
		return Policy{}, err
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return Policy{}, err
	}
	defer tx.Rollback()
	var n int
	if err := tx.GetContext(ctx, &n, `SELECT count(*) FROM sellers WHERE id = $1 AND active`, in.SellerID); err != nil || n == 0 {
		return Policy{}, Invalid("판매처를 찾을 수 없습니다")
	}
	from := now
	if in.ValidFrom != nil {
		from = *in.ValidFrom
	}
	var id int64
	if err := tx.GetContext(ctx, &id, `INSERT INTO shipping_policies (seller_id, policy_key, name, version, bundled, per_order, per_bundle, per_box, bundles_per_box, per_weight, weight_step_g, free_over, evidence, valid_from, valid_to, created_at, created_by)
		VALUES ($1,'tmp',$2,1,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15) RETURNING id`,
		in.SellerID, strings.TrimSpace(in.Name), in.Bundled, in.PerOrder, in.PerUnit, in.PerBox, in.BundlesPerBox, in.PerWeight, in.WeightStepG, in.FreeOver, in.Evidence, from, in.ValidTo, now, nullID(adminID)); err != nil {
		return Policy{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE shipping_policies SET policy_key = 'p' || id WHERE id = $1`, id); err != nil {
		return Policy{}, err
	}
	if err := insertRules(ctx, tx, id, in.Regions); err != nil {
		return Policy{}, err
	}
	if err := core.Audit(ctx, tx, adminID, "shipping.create", "shipping_policy", id, nil, in); err != nil {
		return Policy{}, err
	}
	if err := tx.Commit(); err != nil {
		return Policy{}, err
	}
	return GetPolicy(ctx, db, id)
}

func nullID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

// NewPolicyVersion 은 기존 정책(어느 버전이든)의 새 버전을 만든다. 이전 버전은 삭제·수정하지 않고
// 적용 종료 시각만 새 버전 시작 시각으로 닫는다. 판매 조건이 참조하는 이전 행과 가격 확인 이력은 그대로 남는다.
func NewPolicyVersion(ctx context.Context, db *sqlx.DB, adminID, policyID int64, in PolicyInput, now time.Time) (Policy, error) {
	if err := in.Validate(); err != nil {
		return Policy{}, err
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return Policy{}, err
	}
	defer tx.Rollback()
	var base Policy
	if err := tx.GetContext(ctx, &base, `SELECT `+policyCols+` FROM shipping_policies WHERE id = $1`, policyID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Policy{}, ErrNotFound
		}
		return Policy{}, err
	}
	if in.SellerID != 0 && in.SellerID != base.SellerID {
		return Policy{}, Invalid("정책의 판매처는 바꿀 수 없습니다")
	}
	// 같은 정책의 최신 버전을 잠그고 다음 버전 번호를 정한다.
	var latest Policy
	if err := tx.GetContext(ctx, &latest, `SELECT `+policyCols+` FROM shipping_policies WHERE seller_id = $1 AND policy_key = $2 ORDER BY version DESC LIMIT 1 FOR UPDATE`, base.SellerID, base.Key); err != nil {
		return Policy{}, err
	}
	from := now
	if in.ValidFrom != nil {
		from = *in.ValidFrom
	}
	if _, err := tx.ExecContext(ctx, `UPDATE shipping_policies SET valid_to = $2 WHERE id = $1 AND (valid_to IS NULL OR valid_to > $2)`, latest.ID, from); err != nil {
		return Policy{}, err
	}
	var id int64
	if err := tx.GetContext(ctx, &id, `INSERT INTO shipping_policies (seller_id, policy_key, name, version, bundled, per_order, per_bundle, per_box, bundles_per_box, per_weight, weight_step_g, free_over, evidence, valid_from, valid_to, supersedes_id, created_at, created_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18) RETURNING id`,
		base.SellerID, base.Key, strings.TrimSpace(in.Name), latest.Version+1, in.Bundled, in.PerOrder, in.PerUnit, in.PerBox, in.BundlesPerBox, in.PerWeight, in.WeightStepG, in.FreeOver, in.Evidence, from, in.ValidTo, latest.ID, now, nullID(adminID)); err != nil {
		return Policy{}, err
	}
	regions := in.Regions
	if regions == nil {
		if regions, err = loadRules(ctx, tx, latest.ID); err != nil {
			return Policy{}, err
		}
	}
	if err := insertRules(ctx, tx, id, regions); err != nil {
		return Policy{}, err
	}
	if err := core.Audit(ctx, tx, adminID, "shipping.new_version", "shipping_policy", id, latest, in); err != nil {
		return Policy{}, err
	}
	// 배송비가 바뀌면 공개 결과가 달라질 수 있다.
	if err := core.Enqueue(ctx, tx, "page.refresh", map[string]int64{"shipping_policy_id": id}, now); err != nil {
		return Policy{}, err
	}
	if err := tx.Commit(); err != nil {
		return Policy{}, err
	}
	return GetPolicy(ctx, db, id)
}

// SetPolicyActive 는 정책(모든 버전)의 사용을 켜거나 끈다. 끄면 그 정책을 쓰는 판매 조건은 배송비 미확인으로 제외된다.
func SetPolicyActive(ctx context.Context, db *sqlx.DB, adminID, policyID int64, active bool, now time.Time) error {
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var base Policy
	if err := tx.GetContext(ctx, &base, `SELECT `+policyCols+` FROM shipping_policies WHERE id = $1`, policyID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE shipping_policies SET active = $3 WHERE seller_id = $1 AND policy_key = $2`, base.SellerID, base.Key, active); err != nil {
		return err
	}
	if err := core.Audit(ctx, tx, adminID, "shipping.set_active", "shipping_policy", policyID, map[string]any{"active": base.Active}, map[string]any{"active": active}); err != nil {
		return err
	}
	if err := core.Enqueue(ctx, tx, "page.refresh", map[string]int64{"shipping_policy_id": policyID}, now); err != nil {
		return err
	}
	return tx.Commit()
}
