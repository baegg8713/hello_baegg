// Package offer 는 판매 조건 저장소와 비교 후보 변환을 담당한다.
package offer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/jmoiron/sqlx"

	"searchproxy/internal/compare"
)

// Row 는 비교 후보를 만들기 위해 조인한 판매 조건 행이다.
type Row struct {
	ID               int64         `db:"id"`
	VariantID        int64         `db:"variant_id"`
	SellerID         int64         `db:"seller_id"`
	SellerName       string        `db:"seller_name"`
	SellerDomain     string        `db:"seller_domain"`
	ProductName      string        `db:"product_name"`
	VariantLabel     string        `db:"variant_label"`
	BundleML         sql.NullInt64 `db:"bundle_ml"`
	URL              string        `db:"url"`
	Price            int64         `db:"price"`
	Stock            sql.NullInt64 `db:"stock"`
	Status           string        `db:"status"`
	OptionFee        sql.NullInt64 `db:"option_fee"`
	OptionPerBundle  bool          `db:"option_per_bundle"`
	InstallFee       sql.NullInt64 `db:"install_fee"`
	RemovalFee       sql.NullInt64 `db:"removal_fee"`
	VerifiedAt       time.Time     `db:"verified_at"`
	CategoryTTL      int           `db:"category_ttl"`
	LicenseTTL       int           `db:"license_ttl"`
	AllowStore       bool          `db:"allow_store"`
	AllowRepublish   bool          `db:"allow_republish"`
	AllowRerank      bool          `db:"allow_rerank"`
	AllowAds         bool          `db:"allow_ads"`
	LicenseRevokedAt sql.NullTime  `db:"revoked_at"`
	Attribution      string        `db:"attribution"`
	SellerActive     bool          `db:"seller_active"`
	PerOrder         sql.NullInt64 `db:"per_order"`
	PerBundle        sql.NullInt64 `db:"per_bundle"`
	PerBox           sql.NullInt64 `db:"per_box"`
	BundlesPerBox    sql.NullInt64 `db:"bundles_per_box"`
	FreeOver         sql.NullInt64 `db:"free_over"`
	HasShipping      bool          `db:"has_shipping"`
}

const selectRows = `
SELECT o.id, o.variant_id, o.seller_id, s.name AS seller_name, s.domain AS seller_domain,
       p.name AS product_name, v.label AS variant_label, v.bundle_ml, o.url, o.price, o.stock, o.status,
       o.option_fee, o.option_per_bundle, o.install_fee, o.removal_fee, o.verified_at,
       c.ttl_seconds AS category_ttl, l.ttl_seconds AS license_ttl,
       l.allow_store, l.allow_republish, l.allow_rerank, l.allow_ads, l.revoked_at, l.attribution,
       s.active AS seller_active,
       sp.per_order, sp.per_bundle, sp.per_box, sp.bundles_per_box, sp.free_over,
       (sp.id IS NOT NULL) AS has_shipping
FROM offers o
JOIN variants v ON v.id = o.variant_id
JOIN products p ON p.id = v.product_id
JOIN categories c ON c.id = p.category_id
JOIN sellers s ON s.id = o.seller_id
JOIN source_licenses l ON l.id = o.source_license_id
LEFT JOIN shipping_policies sp ON sp.id = o.shipping_policy_id
`

// RowsForPage 는 페이지에 연결된 규격의 판매 조건을 반환한다(판매 중지 포함, 검사는 호출자가 한다).
func RowsForPage(ctx context.Context, q sqlx.QueryerContext, pageID int64) ([]Row, error) {
	var rows []Row
	err := sqlx.SelectContext(ctx, q, &rows, selectRows+`
WHERE o.variant_id IN (SELECT variant_id FROM compare_page_variants WHERE page_id = $1)
ORDER BY o.id`, pageID)
	return rows, err
}

// RowByID 는 판매 조건 하나를 반환한다.
func RowByID(ctx context.Context, q sqlx.QueryerContext, id int64) (Row, error) {
	var r Row
	err := sqlx.GetContext(ctx, q, &r, selectRows+` WHERE o.id = $1`, id)
	return r, err
}

// Candidate 는 DB 행을 계산 입력으로 바꾼다. 비공개 처리해야 할 행은 Licensed=false 로 표시한다.
func (r Row) Candidate() compare.Candidate {
	c := compare.Candidate{
		OfferID: r.ID, SellerID: r.SellerID, Seller: r.SellerName, Name: r.ProductName + " " + r.VariantLabel,
		Appliance: !r.BundleML.Valid, BundleML: r.BundleML.Int64, Price: r.Price,
		SoldOut:   r.Status != "active",
		OptionFee: nullPtr(r.OptionFee), OptionPerBundle: r.OptionPerBundle,
		Install: nullPtr(r.InstallFee), Removal: nullPtr(r.RemovalFee),
		VerifiedAt: r.VerifiedAt,
		TTL:        compare.EffectiveTTL(time.Duration(r.LicenseTTL)*time.Second, time.Duration(r.CategoryTTL)*time.Second),
		// 저장·재게시·재정렬 중 하나라도 허용되지 않거나 철회되면 공개 비교에 쓰지 않는다.
		Licensed:   r.AllowStore && r.AllowRepublish && r.AllowRerank && !r.LicenseRevokedAt.Valid && r.SellerActive,
		AdsAllowed: r.AllowAds,
	}
	if r.Stock.Valid {
		v := r.Stock.Int64
		c.Stock = &v
	}
	if r.HasShipping && r.PerOrder.Valid && r.PerBundle.Valid && r.PerBox.Valid {
		c.Shipping = compare.Shipping{
			Known: true, PerOrder: r.PerOrder.Int64, PerBundle: r.PerBundle.Int64,
			PerBox: r.PerBox.Int64, BundlesPerBox: r.BundlesPerBox.Int64, FreeOver: nullPtr(r.FreeOver),
		}
	}
	return c
}

func nullPtr(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	v := n.Int64
	return &v
}

// Redirectable 는 /go/ 이동이 가능한 상태인지 현재 시각 기준으로 다시 판단한다.
func (r Row) Redirectable(now time.Time) bool {
	c := r.Candidate()
	if !c.Licensed || c.SoldOut || (c.Stock != nil && *c.Stock <= 0) {
		return false
	}
	return now.Before(c.ExpiresAt())
}

// --- 운영자 변경 -------------------------------------------------------

// ErrNotFound 는 대상이 없을 때 반환한다.
var ErrNotFound = errors.New("not found")

// Opt 는 NULL 을 허용하는 값의 수정 요청이다. Set 이 false 면 변경하지 않고,
// Set 이 true 이고 Val 이 nil 이면 NULL(미확인, 재고는 제한 없음)로 바꾼다.
type Opt struct {
	Set bool
	Val *int64
}

// Change 는 판매 조건 수정 요청이다. nil·미설정 필드는 변경하지 않는다.
type Change struct {
	Price      *int64
	Stock      Opt
	Status     *string
	OptionFee  Opt
	InstallFee Opt
	RemovalFee Opt
	Note       string
}

type snapshot struct {
	Price      int64     `json:"price"`
	Stock      *int64    `json:"stock"`
	Status     string    `json:"status"`
	OptionFee  *int64    `json:"option_fee"`
	InstallFee *int64    `json:"install_fee"`
	RemovalFee *int64    `json:"removal_fee"`
	VerifiedAt time.Time `json:"verified_at"`
}

// Verify 는 판매 조건을 수정하고 재확인 시각을 갱신한다.
// 판매 조건, 확인 이력, 감사 로그, 후속 작업(결과 재계산)을 한 트랜잭션에서 저장한다.
func Verify(ctx context.Context, db *sqlx.DB, adminID, offerID int64, ch Change, now time.Time) error {
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var cur struct {
		Price      int64         `db:"price"`
		Stock      sql.NullInt64 `db:"stock"`
		Status     string        `db:"status"`
		OptionFee  sql.NullInt64 `db:"option_fee"`
		InstallFee sql.NullInt64 `db:"install_fee"`
		RemovalFee sql.NullInt64 `db:"removal_fee"`
		VerifiedAt time.Time     `db:"verified_at"`
		ShippingID sql.NullInt64 `db:"shipping_policy_id"`
	}
	if err := tx.GetContext(ctx, &cur, `SELECT price, stock, status, option_fee, install_fee, removal_fee, verified_at, shipping_policy_id FROM offers WHERE id = $1 FOR UPDATE`, offerID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	before := snapshot{cur.Price, nullPtr(cur.Stock), cur.Status, nullPtr(cur.OptionFee), nullPtr(cur.InstallFee), nullPtr(cur.RemovalFee), cur.VerifiedAt}
	after := before
	if ch.Price != nil {
		after.Price = *ch.Price
	}
	if ch.Stock.Set {
		after.Stock = ch.Stock.Val
	}
	if ch.Status != nil {
		after.Status = *ch.Status
	}
	if ch.OptionFee.Set {
		after.OptionFee = ch.OptionFee.Val
	}
	if ch.InstallFee.Set {
		after.InstallFee = ch.InstallFee.Val
	}
	if ch.RemovalFee.Set {
		after.RemovalFee = ch.RemovalFee.Val
	}
	after.VerifiedAt = now

	if _, err := tx.ExecContext(ctx, `UPDATE offers SET price=$2, stock=$3, status=$4, option_fee=$5, install_fee=$6, removal_fee=$7, verified_at=$8, updated_at=$8 WHERE id=$1`,
		offerID, after.Price, after.Stock, after.Status, after.OptionFee, after.InstallFee, after.RemovalFee, now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO offer_observations (offer_id, observed_at, price, stock, status, shipping_policy_id, option_fee, install_fee, removal_fee, admin_id, note)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
		offerID, now, after.Price, after.Stock, after.Status, cur.ShippingID, after.OptionFee, after.InstallFee, after.RemovalFee, adminID, ch.Note); err != nil {
		return err
	}
	bj, _ := json.Marshal(before)
	aj, _ := json.Marshal(after)
	if _, err := tx.ExecContext(ctx, `INSERT INTO audit_logs (admin_id, action, entity, entity_id, before, after) VALUES ($1,'offer.verify','offer',$2,$3,$4)`, adminID, offerID, bj, aj); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO jobs (kind, payload) VALUES ('page.refresh', jsonb_build_object('offer_id', $1::bigint))`, offerID); err != nil {
		return err
	}
	return tx.Commit()
}
