package offer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jmoiron/sqlx"

	"searchproxy/internal/catalog"
	"searchproxy/internal/catalog/unit"
	"searchproxy/internal/core"
)

// NewOffer 는 상품·규격·판매 조건 등록 입력이다. 운영자 화면, CSV, 외부 피드가 같은 검증을 거치도록
// 모든 등록 경로는 Registrar.Register 를 사용한다.
type NewOffer struct {
	CategorySlug string `json:"category"`
	ProductName  string `json:"product_name"`
	VariantLabel string `json:"variant_label"`
	// Attrs 는 규격의 상품군별 속성(속성 코드 → 값·단위). 새 규격을 만들 때 필수 속성을 모두 채워야 한다.
	Attrs map[string]catalog.RawValue `json:"attrs"`

	SellerID          int64       `json:"seller_id"`
	SourceLicenseID   int64       `json:"source_license_id"`
	ShippingPolicyID  *int64      `json:"shipping_policy_id"`
	ExternalListingID string      `json:"external_listing_id"`
	ExternalOptionID  string      `json:"external_option_id"`
	URL               string      `json:"url"`
	Price             int64       `json:"price"`
	Stock             *int64      `json:"stock"`
	Costs             []CostInput `json:"costs"`
	PageIDs           []int64     `json:"page_ids"`
}

// Registrar 는 판매 조건 등록 규칙을 담고 있다.
type Registrar struct {
	Units *unit.Registry
}

// Register 는 한 건을 한 트랜잭션에서 등록한다.
func (r Registrar) Register(ctx context.Context, db *sqlx.DB, adminID int64, in NewOffer, now time.Time) (int64, error) {
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	id, err := r.RegisterTx(ctx, tx, adminID, in, now)
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// RegisterTx 는 호출자가 연 트랜잭션 안에서 등록한다(배치 가져오기용).
func (r Registrar) RegisterTx(ctx context.Context, tx *sqlx.Tx, adminID int64, in NewOffer, now time.Time) (int64, error) {
	if in.Price <= 0 || strings.TrimSpace(in.ProductName) == "" || strings.TrimSpace(in.VariantLabel) == "" || in.CategorySlug == "" {
		return 0, Invalid("상품군, 상품명, 규격, 가격은 필수입니다")
	}
	if in.Stock != nil && *in.Stock < 0 {
		return 0, Invalid("재고는 음수일 수 없습니다")
	}
	if u, err := url.Parse(in.URL); err != nil || u.Host == "" {
		return 0, Invalid("구매 URL 이 올바르지 않습니다")
	}

	var domain string
	if err := tx.GetContext(ctx, &domain, `SELECT domain FROM sellers WHERE id = $1 AND active`, in.SellerID); err != nil {
		return 0, Invalid("판매처를 찾을 수 없습니다")
	}
	if !HostAllowed(in.URL, domain) {
		return 0, Invalid("구매 링크는 판매처 도메인(%s)의 https 주소여야 합니다", domain)
	}
	lic, err := GetLicense(ctx, tx, in.SourceLicenseID)
	if err != nil {
		return 0, Invalid("%v", err)
	}
	if err := lic.CheckStore(); err != nil {
		return 0, Invalid("%v", err)
	}
	if in.ShippingPolicyID != nil {
		var owner int64
		if err := tx.GetContext(ctx, &owner, `SELECT seller_id FROM shipping_policies WHERE id = $1`, *in.ShippingPolicyID); err != nil {
			return 0, Invalid("배송 정책을 찾을 수 없습니다")
		}
		if owner != in.SellerID {
			return 0, Invalid("배송 정책이 이 판매처의 것이 아닙니다")
		}
	}

	// 상품군·상품·규격
	var cat struct {
		ID int64 `db:"id"`
	}
	if err := tx.GetContext(ctx, &cat, `SELECT id FROM categories WHERE slug = $1 AND active`, in.CategorySlug); err != nil {
		return 0, Invalid("상품군을 찾을 수 없습니다")
	}
	var prod int64
	err = tx.GetContext(ctx, &prod, `SELECT id FROM products WHERE category_id = $1 AND name = $2`, cat.ID, strings.TrimSpace(in.ProductName))
	if errors.Is(err, sql.ErrNoRows) {
		err = tx.GetContext(ctx, &prod, `INSERT INTO products (category_id, name) VALUES ($1,$2) RETURNING id`, cat.ID, strings.TrimSpace(in.ProductName))
	}
	if err != nil {
		return 0, err
	}
	var variant int64
	err = tx.GetContext(ctx, &variant, `SELECT id FROM variants WHERE product_id = $1 AND label = $2`, prod, strings.TrimSpace(in.VariantLabel))
	if errors.Is(err, sql.ErrNoRows) {
		defs, derr := catalog.CategoryAttrs(ctx, tx, cat.ID)
		if derr != nil {
			return 0, derr
		}
		vals, verr := catalog.ValidateSet(r.Units, defs, in.Attrs)
		if verr != nil {
			return 0, Invalid("%v", verr)
		}
		if err = tx.GetContext(ctx, &variant, `INSERT INTO variants (product_id, label) VALUES ($1,$2) RETURNING id`, prod, strings.TrimSpace(in.VariantLabel)); err == nil {
			err = catalog.SaveValues(ctx, tx, variant, vals)
		}
	}
	if err != nil {
		return 0, err
	}

	var id int64
	err = tx.GetContext(ctx, &id, `INSERT INTO offers (variant_id, seller_id, source_license_id, shipping_policy_id, external_listing_id, external_option_id, url, price, stock, verified_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING id`,
		variant, in.SellerID, in.SourceLicenseID, in.ShippingPolicyID, in.ExternalListingID, in.ExternalOptionID, in.URL, in.Price, in.Stock, now)
	if err != nil {
		var pe *pgconn.PgError
		if errors.As(err, &pe) && pe.Code == "23505" {
			return 0, fmt.Errorf("%w: 같은 판매처·게시물·규격의 판매 조건이 이미 있습니다", ErrConflict)
		}
		return 0, err
	}

	// 부가 비용. 필수 옵션비가 입력에 없으면 미확인으로 등록해 확인 전까지 비교에서 제외한다(무료로 처리하지 않는다).
	hasOption := false
	snap := map[string]*int64{}
	for _, c := range in.Costs {
		if c.Kind == "option" {
			hasOption = true
			c.Required = true
		}
		if err := UpsertCost(ctx, tx, id, c); err != nil {
			return 0, err
		}
		snap[c.Kind] = c.Amount
	}
	if !hasOption {
		if err := UpsertCost(ctx, tx, id, CostInput{Kind: "option", Required: true}); err != nil {
			return 0, err
		}
		snap["option"] = nil
	}
	if err := insertObservation(ctx, tx, id, now, snapshot{Price: in.Price, Stock: in.Stock, Status: "active", Costs: snap, VerifiedAt: now},
		sql.NullInt64{Int64: derefInt(in.ShippingPolicyID), Valid: in.ShippingPolicyID != nil}, adminID, "최초 등록"); err != nil {
		return 0, err
	}
	for _, pid := range in.PageIDs {
		var pcat int64
		if err := tx.GetContext(ctx, &pcat, `SELECT category_id FROM compare_pages WHERE id = $1`, pid); err != nil || pcat != cat.ID {
			return 0, Invalid("비교 페이지 %d 는 이 상품군의 질문이 아닙니다", pid)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO compare_page_variants (page_id, variant_id) VALUES ($1,$2) ON CONFLICT DO NOTHING`, pid, variant); err != nil {
			return 0, err
		}
	}
	if err := core.Audit(ctx, tx, adminID, "offer.create", "offer", id, nil, in); err != nil {
		return 0, err
	}
	if err := core.Enqueue(ctx, tx, "page.refresh", map[string]int64{"offer_id": id}, now); err != nil {
		return 0, err
	}
	return id, nil
}

func derefInt(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}
