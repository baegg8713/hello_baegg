package feed

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"

	"searchproxy/internal/catalog"
	"searchproxy/internal/core"
	"searchproxy/internal/offer"
)

// SourceInput 은 피드 원천 등록 입력이다.
type SourceInput struct {
	Name             string `json:"name"`
	Kind             string `json:"kind"` // manual | csv | json | api
	SellerID         int64  `json:"seller_id"`
	LicenseID        int64  `json:"license_id"`
	ShippingPolicyID *int64 `json:"shipping_policy_id"`
	AutoCreate       bool   `json:"auto_create"`
}

// CreateSource 는 피드 원천을 등록한다. 원천 권한이 저장을 허용하지 않으면 등록할 수 없다.
func CreateSource(ctx context.Context, db *sqlx.DB, adminID int64, in SourceInput) (int64, error) {
	if strings.TrimSpace(in.Name) == "" {
		return 0, core.Invalid("원천 이름이 필요합니다")
	}
	switch in.Kind {
	case "manual", "csv", "json", "api":
	default:
		return 0, core.Invalid("종류는 manual, csv, json, api 중 하나여야 합니다")
	}
	lic, err := offer.GetLicense(ctx, db, in.LicenseID)
	if err != nil {
		return 0, core.Invalid("데이터 원천(권한)을 찾을 수 없습니다")
	}
	if err := lic.CheckStore(); err != nil {
		return 0, core.Invalid("%v", err)
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var n int
	if err := tx.GetContext(ctx, &n, `SELECT count(*) FROM sellers WHERE id = $1 AND active`, in.SellerID); err != nil || n == 0 {
		return 0, core.Invalid("판매처를 찾을 수 없습니다")
	}
	var id int64
	if err := tx.GetContext(ctx, &id, `INSERT INTO feed_sources (name, kind, seller_id, license_id, shipping_policy_id, auto_create) VALUES ($1,$2,$3,$4,$5,$6) RETURNING id`,
		strings.TrimSpace(in.Name), in.Kind, in.SellerID, in.LicenseID, in.ShippingPolicyID, in.AutoCreate); err != nil {
		var pe interface{ SQLState() string }
		if errors.As(err, &pe) && pe.SQLState() == "23505" {
			return 0, core.Conflict("같은 이름의 원천이 이미 있습니다")
		}
		return 0, core.Invalid("배송 정책이 이 판매처의 것이 아닙니다")
	}
	if err := core.Audit(ctx, tx, adminID, "feed.source.create", "feed_source", id, nil, in); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// SourceRow 는 원천 목록 한 줄이다.
type SourceRow struct {
	ID         int64  `db:"id"`
	Name       string `db:"name"`
	Kind       string `db:"kind"`
	Seller     string `db:"seller"`
	License    string `db:"license"`
	AutoCreate bool   `db:"auto_create"`
	Active     bool   `db:"active"`
	Linked     int    `db:"linked"`
}

// ListSources 는 피드 원천 목록이다.
func ListSources(ctx context.Context, q sqlx.QueryerContext) ([]SourceRow, error) {
	var rs []SourceRow
	err := sqlx.SelectContext(ctx, q, &rs, `SELECT f.id, f.name, f.kind, s.name AS seller, l.name AS license, f.auto_create, f.active,
		(SELECT count(*) FROM offer_feed_links x WHERE x.source_id = f.id) AS linked
		FROM feed_sources f JOIN sellers s ON s.id = f.seller_id JOIN source_licenses l ON l.id = f.license_id ORDER BY f.id`)
	return rs, err
}

// SetSourceActive 는 원천을 켜거나 끈다.
func SetSourceActive(ctx context.Context, db *sqlx.DB, adminID, id int64, active bool) error {
	res, err := db.ExecContext(ctx, `UPDATE feed_sources SET active = $2 WHERE id = $1`, id, active)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return core.ErrNotFound
	}
	return core.Audit(ctx, db, adminID, "feed.source.set_active", "feed_source", id, nil, map[string]bool{"active": active})
}

// BatchRow 는 배치 목록 한 줄이다.
type BatchRow struct {
	ID         int64        `db:"id"`
	SourceID   int64        `db:"source_id"`
	Kind       string       `db:"kind"`
	Complete   bool         `db:"complete"`
	Status     string       `db:"status"`
	Error      string       `db:"error"`
	Stats      []byte       `db:"stats"`
	ReceivedAt time.Time    `db:"received_at"`
	FinishedAt sql.NullTime `db:"finished_at"`
}

// ListBatches 는 최근 배치를 최신순으로 반환한다.
func ListBatches(ctx context.Context, q sqlx.QueryerContext, sourceID int64, limit int) ([]BatchRow, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var rs []BatchRow
	err := sqlx.SelectContext(ctx, q, &rs, `SELECT id, source_id, kind, complete, status, error, stats, received_at, finished_at FROM feed_batches
		WHERE ($1 = 0 OR source_id = $1) ORDER BY id DESC LIMIT $2`, sourceID, limit)
	return rs, err
}

// ReviewItem 은 운영자 검토 대기 항목이다.
type ReviewItem struct {
	ID          int64     `db:"id"`
	BatchID     int64     `db:"batch_id"`
	SourceID    int64     `db:"source_id"`
	Source      string    `db:"source"`
	ListingID   string    `db:"listing_id"`
	OptionID    string    `db:"option_id"`
	Raw         []byte    `db:"raw"`
	Candidates  []byte    `db:"candidates"`
	MatchReason string    `db:"match_reason"`
	CreatedAt   time.Time `db:"created_at"`
	Item        Item      `db:"-"`
	Cands       []Cand    `db:"-"`
}

// ListReview 는 검토 대기 항목을 오래된 순으로 반환한다.
func ListReview(ctx context.Context, q sqlx.QueryerContext, page core.PageReq) (core.Paged[ReviewItem], error) {
	page = page.Normalize()
	out := core.Paged[ReviewItem]{Page: page.Page, PerPage: page.PerPage}
	if err := sqlx.GetContext(ctx, q, &out.Total, `SELECT count(*) FROM feed_items WHERE status = 'needs_review'`); err != nil {
		return out, err
	}
	if err := sqlx.SelectContext(ctx, q, &out.Items, `SELECT i.id, i.batch_id, b.source_id, f.name AS source, i.listing_id, i.option_id, i.raw, i.candidates, i.match_reason, i.created_at
		FROM feed_items i JOIN feed_batches b ON b.id = i.batch_id JOIN feed_sources f ON f.id = b.source_id
		WHERE i.status = 'needs_review' ORDER BY i.id LIMIT $1 OFFSET $2`, page.Limit(), page.Offset()); err != nil {
		return out, err
	}
	for i := range out.Items {
		json.Unmarshal(out.Items[i].Raw, &out.Items[i].Item)
		json.Unmarshal(out.Items[i].Candidates, &out.Items[i].Cands)
	}
	return out, nil
}

// 검토 처리 동작.
const (
	ResolveMatch  = "match"  // 지정한 기존 규격과 같은 상품으로 확정
	ResolveCreate = "create" // 새 상품·규격으로 등록
	ResolveReject = "reject" // 거부(같은 항목이 다시 와도 대기열에 올리지 않는다)
)

// Resolve 는 검토 대기 항목을 처리한다. 항목은 한 번만 처리할 수 있다.
func (p Pipeline) Resolve(ctx context.Context, adminID, itemID int64, action string, variantID int64, now time.Time) error {
	var row struct {
		ID       int64  `db:"id"`
		BatchID  int64  `db:"batch_id"`
		SourceID int64  `db:"source_id"`
		Raw      []byte `db:"raw"`
		Status   string `db:"status"`
	}
	if err := p.DB.GetContext(ctx, &row, `SELECT i.id, i.batch_id, b.source_id, i.raw, i.status FROM feed_items i JOIN feed_batches b ON b.id = i.batch_id WHERE i.id = $1`, itemID); err != nil {
		return core.ErrNotFound
	}
	if row.Status != StatusNeedsReview {
		return core.Conflict("이미 처리한 항목입니다")
	}
	var it Item
	if err := json.Unmarshal(row.Raw, &it); err != nil {
		return err
	}
	src, err := loadSource(ctx, p.DB, row.SourceID)
	if err != nil {
		return err
	}
	cat := &catCache{p: p, ctx: ctx, defs: map[string][]catalog.CategoryAttr{}}
	category, defs, err := cat.get(it.Category)
	if err != nil {
		return err
	}
	policy := it.ShippingPolicyID
	if policy == nil {
		policy = src.policy()
	}
	var offerID, vid int64
	switch action {
	case ResolveMatch:
		var pv struct {
			Product    string `db:"product"`
			Label      string `db:"label"`
			CategoryID int64  `db:"category_id"`
		}
		if err := p.DB.GetContext(ctx, &pv, `SELECT pr.name AS product, v.label, pr.category_id FROM variants v JOIN products pr ON pr.id = v.product_id WHERE v.id = $1 AND v.active`, variantID); err != nil {
			return core.Invalid("규격을 찾을 수 없습니다")
		}
		if pv.CategoryID != category.ID {
			return core.Invalid("규격이 이 항목의 상품군이 아닙니다")
		}
		if offerID, err = p.register(ctx, adminID, src, it, category.Slug, pv.Product, pv.Label, nil, policy, row.BatchID, now); err != nil {
			return err
		}
		vid = variantID
	case ResolveCreate:
		name, label := strings.TrimSpace(it.ProductName), strings.TrimSpace(it.VariantLabel)
		if name == "" || label == "" {
			return core.Invalid("새로 등록하려면 product_name 과 variant_label 이 필요합니다")
		}
		if offerID, err = p.register(ctx, adminID, src, it, category.Slug, name, label, p.attrsWithIdentity(defs, it), policy, row.BatchID, now); err != nil {
			return err
		}
	case ResolveReject:
		if _, err := p.DB.ExecContext(ctx, `INSERT INTO feed_rejections (source_id, listing_id, option_id, reason) VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING`, src.ID, it.ListingID, it.OptionID, "운영자 거부"); err != nil {
			return err
		}
	default:
		return core.Invalid("처리 동작이 올바르지 않습니다")
	}
	status := StatusApplied
	if action == ResolveReject {
		status = StatusRejected
	}
	if _, err := p.DB.ExecContext(ctx, `UPDATE feed_items SET status=$2, offer_id=$3, variant_id=$4, reviewed_by=$5, reviewed_at=$6 WHERE id=$1`,
		itemID, status, nullIf(offerID), nullIf(vid), nullIf(adminID), now); err != nil {
		return err
	}
	return core.Audit(ctx, p.DB, adminID, "feed.review."+action, "feed_item", itemID, nil, map[string]any{"variant_id": variantID, "offer_id": offerID})
}
