// Package offer 는 판매 조건 저장소를 담당한다: 원천 권한, 배송 정책, 부가 비용, 판매 조건 등록·재확인,
// 그리고 비교 계산 입력(compare.Item)으로의 변환.
package offer

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"

	"searchproxy/internal/catalog"
	"searchproxy/internal/compare"
)

// Compat 는 호환 근거 요구 조건이다: 판매 조건의 규격이 relation 관계로 연결된 다른 규격 중
// 속성 attr 의 문자열 값이 value 인 것이 있어야 한다(예: 직렬 설치 가능한 건조기 모델).
type Compat struct {
	Relation string `json:"relation"`
	Attr     string `json:"attr"`
	Value    string `json:"value"`
}

// Selection 은 비교 후보를 고르는 조건이다.
type Selection struct {
	Explicit   bool  // true: compare_page_variants 에 연결된 규격, false: 상품군 전체
	PageID     int64 // Explicit 일 때
	CategoryID int64 // !Explicit 일 때
	Conditions []catalog.Compiled
	// MetricAttrs 의 정수 속성값을 곱해 구매 단위당 지표량을 만든다. 비어 있으면 0.
	MetricAttrs []string
	CostKinds   []string // 질문이 포함하기로 한 비용 종류(지역 검사 대상)
	Region      string
	Compat      *Compat
	OfferIDs    []int64 // 지정하면 그 판매 조건만
}

// Meta 는 화면과 구매 링크 처리에 필요한 판매 조건 정보다. 계산에는 쓰이지 않는다.
type Meta struct {
	OfferID      int64
	VariantID    int64
	SellerID     int64
	URL          string
	SellerDomain string
	Attribution  string
	Status       string
	LicenseID    int64
	Product      string
	Variant      string
	CategoryID   int64
}

// Entry 는 계산 입력과 부가 정보다.
type Entry struct {
	Item compare.Item
	Meta Meta
}

type loadRow struct {
	ID           int64          `db:"id"`
	VariantID    int64          `db:"variant_id"`
	SellerID     int64          `db:"seller_id"`
	SellerName   string         `db:"seller_name"`
	SellerDomain string         `db:"seller_domain"`
	SellerActive bool           `db:"seller_active"`
	Product      string         `db:"product"`
	Variant      string         `db:"variant"`
	CategoryID   int64          `db:"category_id"`
	URL          string         `db:"url"`
	Price        int64          `db:"price"`
	Stock        sql.NullInt64  `db:"stock"`
	Status       string         `db:"status"`
	VerifiedAt   time.Time      `db:"verified_at"`
	CategoryTTL  int            `db:"category_ttl"`
	LicenseID    int64          `db:"license_id"`
	LicenseTTL   int            `db:"license_ttl"`
	AllowStore   bool           `db:"allow_store"`
	AllowRepub   bool           `db:"allow_republish"`
	AllowRerank  bool           `db:"allow_rerank"`
	AllowAds     bool           `db:"allow_ads"`
	RevokedAt    sql.NullTime   `db:"revoked_at"`
	Attribution  string         `db:"attribution"`
	PolicyID     sql.NullInt64  `db:"sp_id"`
	PolicyKey    sql.NullString `db:"sp_key"`
	PolicyVer    sql.NullInt64  `db:"sp_version"`
	Bundled      sql.NullBool   `db:"sp_bundled"`
	PerOrder     sql.NullInt64  `db:"per_order"`
	PerBundle    sql.NullInt64  `db:"per_bundle"`
	PerBox       sql.NullInt64  `db:"per_box"`
	BundlesBox   sql.NullInt64  `db:"bundles_per_box"`
	PerWeight    sql.NullInt64  `db:"per_weight"`
	WeightStep   sql.NullInt64  `db:"weight_step_g"`
	FreeOver     sql.NullInt64  `db:"free_over"`
}

const loadSelect = `
SELECT o.id, o.variant_id, o.seller_id, s.name AS seller_name, s.domain AS seller_domain, s.active AS seller_active,
       p.name AS product, v.label AS variant, p.category_id, o.url, o.price, o.stock, o.status, o.verified_at,
       c.ttl_seconds AS category_ttl, l.id AS license_id, l.ttl_seconds AS license_ttl,
       l.allow_store, l.allow_republish, l.allow_rerank, l.allow_ads, l.revoked_at, l.attribution,
       sp.id AS sp_id, sp.policy_key AS sp_key, sp.version AS sp_version, sp.bundled AS sp_bundled,
       sp.per_order, sp.per_bundle, sp.per_box, sp.bundles_per_box, sp.per_weight, sp.weight_step_g, sp.free_over
FROM offers o
JOIN variants v ON v.id = o.variant_id
JOIN products p ON p.id = v.product_id
JOIN categories c ON c.id = p.category_id
JOIN sellers s ON s.id = o.seller_id
JOIN source_licenses l ON l.id = o.source_license_id
LEFT JOIN LATERAL (
    SELECT sp.* FROM shipping_policies sp
    WHERE sp.seller_id = o.seller_id AND sp.active AND sp.valid_from <= $1 AND (sp.valid_to IS NULL OR sp.valid_to > $1)
      AND sp.policy_key = (SELECT x.policy_key FROM shipping_policies x WHERE x.id = o.shipping_policy_id)
    ORDER BY sp.version DESC LIMIT 1
) sp ON true
WHERE v.active AND p.active AND c.active AND o.status <> 'suspended'`

// RegionMismatchReason 은 비용 종류가 선택한 지역에서 제공되지 않을 때의 사유다.
func RegionMismatchReason(kind string) string {
	l, ok := compare.CostLabel[kind]
	if !ok {
		l = kind
	}
	return l + " 제공 지역 불일치"
}

// Load 는 선택 조건에 맞는 판매 조건을 읽어 계산 입력으로 바꾼다. 판매 중지(판매 종료) 상태는 품절과 달리 비교 대상에서 아예 뺀다.
// 비교 가능 여부 판단(품절·만료·미확인 비용 등)은 하지 않고 compare.Eligible 에 맡긴다.
func Load(ctx context.Context, q sqlx.QueryerContext, sel Selection, now time.Time) ([]Entry, error) {
	query := loadSelect
	args := []any{now}
	if len(sel.OfferIDs) > 0 {
		args = append(args, pq.Array(sel.OfferIDs))
		query += fmt.Sprintf(" AND o.id = ANY($%d)", len(args))
	}
	if sel.Explicit {
		args = append(args, sel.PageID)
		query += fmt.Sprintf(" AND v.id IN (SELECT variant_id FROM compare_page_variants WHERE page_id = $%d)", len(args))
	} else if sel.CategoryID != 0 {
		args = append(args, sel.CategoryID)
		query += fmt.Sprintf(" AND p.category_id = $%d", len(args))
	}
	clause, cargs := catalog.SQL("v", sel.Conditions, len(args)+1)
	query += clause
	args = append(args, cargs...)
	query += " ORDER BY o.id"

	var rows []loadRow
	if err := sqlx.SelectContext(ctx, q, &rows, query, args...); err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}

	offerIDs := make([]int64, len(rows))
	variantSet := map[int64]bool{}
	policySet := map[int64]bool{}
	for i, r := range rows {
		offerIDs[i] = r.ID
		variantSet[r.VariantID] = true
		if r.PolicyID.Valid {
			policySet[r.PolicyID.Int64] = true
		}
	}
	variantIDs := keys(variantSet)
	attrs, err := catalog.VariantValues(ctx, q, variantIDs)
	if err != nil {
		return nil, err
	}
	costs, err := loadCosts(ctx, q, offerIDs)
	if err != nil {
		return nil, err
	}
	rules, err := loadRegionRules(ctx, q, keys(policySet))
	if err != nil {
		return nil, err
	}
	compat := map[int64]bool{}
	if sel.Compat != nil {
		compat, err = loadCompat(ctx, q, variantIDs, *sel.Compat)
		if err != nil {
			return nil, err
		}
	}
	kinds := map[string]bool{}
	for _, k := range sel.CostKinds {
		kinds[k] = true
	}

	out := make([]Entry, 0, len(rows))
	for _, r := range rows {
		it := compare.Item{
			OfferID: r.ID, SellerID: r.SellerID, Seller: r.SellerName, Name: strings.TrimSpace(r.Product + " " + r.Variant),
			Price: r.Price, SoldOut: r.Status != "active", VerifiedAt: r.VerifiedAt,
			TTL: compare.EffectiveTTL(time.Duration(r.LicenseTTL)*time.Second, time.Duration(r.CategoryTTL)*time.Second),
			// 저장·재게시·재정렬 중 하나라도 허용되지 않거나 철회되면 공개 비교에 쓰지 않는다.
			Licensed:   r.AllowStore && r.AllowRepub && r.AllowRerank && !r.RevokedAt.Valid && r.SellerActive,
			AdsAllowed: r.AllowAds,
		}
		if r.Stock.Valid {
			v := r.Stock.Int64
			it.Stock = &v
		}
		va := attrs[r.VariantID]
		it.Metric = metricOf(va, sel.MetricAttrs)
		if w, ok := va["weight"]; ok && w.Int != nil {
			it.WeightG = *w.Int
		}

		// 배송 정책
		sh := compare.Shipping{}
		if r.PolicyID.Valid && r.PerOrder.Valid && r.PerBundle.Valid && r.PerBox.Valid {
			sh = compare.Shipping{
				Known: true, PolicyID: r.PolicyID.Int64, PolicyVersion: int(r.PolicyVer.Int64),
				PerOrder: r.PerOrder.Int64, PerUnit: r.PerBundle.Int64, PerBox: r.PerBox.Int64, BundlesPerBox: r.BundlesBox.Int64,
				PerWeight: r.PerWeight.Int64, WeightStepG: r.WeightStep.Int64, FreeOver: nullPtr(r.FreeOver),
			}
			if r.Bundled.Bool {
				it.GroupKey = r.PolicyKey.String
			}
			if ru := rules[r.PolicyID.Int64]; len(ru) > 0 {
				if m := applyRegion(&sh, ru, sel.Region); m != "" {
					it.Mismatch = m
				}
			}
		}
		it.Shipping = sh

		// 부가 비용(지역 선택 포함)
		byKind := costs[r.ID]
		for kind, rowsForKind := range byKind {
			c, found := pickCost(rowsForKind, sel.Region)
			if !found {
				if (kinds[kind] || anyRequired(rowsForKind)) && it.Mismatch == "" {
					it.Mismatch = RegionMismatchReason(kind)
				}
				continue
			}
			it.Costs = append(it.Costs, c)
		}
		if sel.Compat != nil && !compat[r.VariantID] && it.Mismatch == "" {
			it.Mismatch = "호환 근거 미확인"
		}
		out = append(out, Entry{Item: it, Meta: Meta{
			OfferID: r.ID, VariantID: r.VariantID, SellerID: r.SellerID, URL: r.URL, SellerDomain: r.SellerDomain,
			Attribution: r.Attribution, Status: r.Status, LicenseID: r.LicenseID, Product: r.Product, Variant: r.Variant, CategoryID: r.CategoryID,
		}})
	}
	return out, nil
}

// Items 는 Entry 목록에서 계산 입력만 뽑는다.
func Items(es []Entry) []compare.Item {
	out := make([]compare.Item, len(es))
	for i, e := range es {
		out[i] = e.Item
	}
	return out
}

func metricOf(va map[string]catalog.Value, codes []string) int64 {
	if len(codes) == 0 {
		return 0
	}
	m := int64(1)
	for _, c := range codes {
		v, ok := va[c]
		if !ok || v.Int == nil || *v.Int <= 0 {
			return 0
		}
		if *v.Int > 0 && m > (1<<62)/(*v.Int) {
			return 0
		}
		m *= *v.Int
	}
	return m
}

func keys(m map[int64]bool) []int64 {
	out := make([]int64, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func nullPtr(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	v := n.Int64
	return &v
}

type regionRule struct {
	Region      string
	Deliverable bool
	Surcharge   sql.NullInt64
}

func loadRegionRules(ctx context.Context, q sqlx.QueryerContext, policyIDs []int64) (map[int64][]regionRule, error) {
	out := map[int64][]regionRule{}
	if len(policyIDs) == 0 {
		return out, nil
	}
	rows, err := q.QueryxContext(ctx, `SELECT policy_id, region, deliverable, surcharge FROM shipping_region_rules WHERE policy_id = ANY($1)`, pq.Array(policyIDs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var r regionRule
		if err := rows.Scan(&id, &r.Region, &r.Deliverable, &r.Surcharge); err != nil {
			return nil, err
		}
		out[id] = append(out[id], r)
	}
	return out, rows.Err()
}

// applyRegion 은 지역 규칙을 적용해 추가 배송비를 채우거나 제외 사유를 돌려준다.
// 지역을 지정하지 않으면 '*' 규칙만 본다. 해당 규칙이 없으면 추가 배송비 0 으로 계산한다.
func applyRegion(sh *compare.Shipping, rules []regionRule, region string) string {
	var hit *regionRule
	for i := range rules {
		if region != "" && rules[i].Region == region {
			hit = &rules[i]
			break
		}
	}
	if hit == nil {
		for i := range rules {
			if rules[i].Region == "*" {
				hit = &rules[i]
			}
		}
	}
	if hit == nil {
		return ""
	}
	if !hit.Deliverable {
		return compare.ReasonNoShipping
	}
	if !hit.Surcharge.Valid {
		return compare.ReasonUnknownRegion
	}
	sh.Surcharge = hit.Surcharge.Int64
	return ""
}

type costRow struct {
	Kind      string        `db:"kind"`
	Basis     string        `db:"basis"`
	Amount    sql.NullInt64 `db:"amount"`
	Required  bool          `db:"required"`
	Region    string        `db:"region"`
	WaiveOver sql.NullInt64 `db:"waive_over"`
	OfferID   int64         `db:"offer_id"`
}

func loadCosts(ctx context.Context, q sqlx.QueryerContext, offerIDs []int64) (map[int64]map[string][]costRow, error) {
	var rows []costRow
	if err := sqlx.SelectContext(ctx, q, &rows, `SELECT offer_id, kind, basis, amount, required, region, waive_over FROM offer_costs WHERE offer_id = ANY($1) ORDER BY id`, pq.Array(offerIDs)); err != nil {
		return nil, err
	}
	out := map[int64]map[string][]costRow{}
	for _, r := range rows {
		if out[r.OfferID] == nil {
			out[r.OfferID] = map[string][]costRow{}
		}
		out[r.OfferID][r.Kind] = append(out[r.OfferID][r.Kind], r)
	}
	return out, nil
}

func anyRequired(rows []costRow) bool {
	for _, r := range rows {
		if r.Required {
			return true
		}
	}
	return false
}

// pickCost 는 선택한 지역의 비용을 고른다(지역 일치 > '*'). 지역을 지정하지 않으면 '*' 만 본다.
func pickCost(rows []costRow, region string) (compare.Cost, bool) {
	var hit *costRow
	for i := range rows {
		if region != "" && rows[i].Region == region {
			hit = &rows[i]
			break
		}
	}
	if hit == nil {
		for i := range rows {
			if rows[i].Region == "*" {
				hit = &rows[i]
			}
		}
	}
	if hit == nil {
		return compare.Cost{}, false
	}
	return compare.Cost{Kind: hit.Kind, Basis: hit.Basis, Amount: nullPtr(hit.Amount), Required: hit.Required, WaiveOver: nullPtr(hit.WaiveOver)}, true
}

func loadCompat(ctx context.Context, q sqlx.QueryerContext, variantIDs []int64, c Compat) (map[int64]bool, error) {
	var ids []int64
	err := sqlx.SelectContext(ctx, q, &ids, `SELECT DISTINCT vc.variant_id FROM variant_compat vc
		JOIN variant_attributes va ON va.variant_id = vc.other_variant_id
		JOIN attribute_definitions ad ON ad.id = va.attribute_id
		WHERE vc.relation = $1 AND ad.code = $2 AND va.str_value = $3 AND vc.variant_id = ANY($4)`, c.Relation, c.Attr, c.Value, pq.Array(variantIDs))
	if err != nil {
		return nil, err
	}
	m := map[int64]bool{}
	for _, id := range ids {
		m[id] = true
	}
	return m, nil
}
