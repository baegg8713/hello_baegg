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

	"searchproxy/internal/catalog"
	"searchproxy/internal/core"
)

// --- 판매처 ----------------------------------------------------------------

// Seller 는 판매처다. Domain 은 구매 링크 도메인 검증에 쓴다.
type Seller struct {
	ID     int64  `db:"id"`
	Name   string `db:"name"`
	Domain string `db:"domain"`
	Active bool   `db:"active"`
}

// SellerInput 은 판매처 등록·수정 입력이다.
type SellerInput struct {
	Name   string `json:"name"`
	Domain string `json:"domain"`
}

var domainRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,}$`)

func (in *SellerInput) validate() error {
	in.Domain = strings.ToLower(strings.TrimSpace(in.Domain))
	if strings.TrimSpace(in.Name) == "" || utf8.RuneCountInString(in.Name) > 60 {
		return Invalid("판매처 이름이 필요합니다(60자 이하)")
	}
	if !domainRe.MatchString(in.Domain) {
		return Invalid("도메인 형식이 올바르지 않습니다(예: shop.example.com)")
	}
	return nil
}

// ListSellers 는 판매처 목록이다.
func ListSellers(ctx context.Context, q sqlx.QueryerContext, includeInactive bool) ([]Seller, error) {
	var ss []Seller
	err := sqlx.SelectContext(ctx, q, &ss, `SELECT id, name, domain, active FROM sellers WHERE active OR $1 ORDER BY name, id`, includeInactive)
	return ss, err
}

// CreateSeller 는 판매처를 등록한다.
func CreateSeller(ctx context.Context, db *sqlx.DB, adminID int64, in SellerInput) (int64, error) {
	if err := in.validate(); err != nil {
		return 0, err
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var id int64
	if err := tx.GetContext(ctx, &id, `INSERT INTO sellers (name, domain) VALUES ($1,$2) RETURNING id`, strings.TrimSpace(in.Name), in.Domain); err != nil {
		var pe interface{ SQLState() string }
		if errors.As(err, &pe) && pe.SQLState() == "23505" {
			return 0, core.Conflict("같은 도메인의 판매처가 이미 있습니다")
		}
		return 0, err
	}
	if err := core.Audit(ctx, tx, adminID, "seller.create", "seller", id, nil, in); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// UpdateSeller 는 판매처를 수정한다. 도메인을 바꾸면 기존 구매 링크가 검증에 실패할 수 있어, 연결된 판매 조건이 있으면 막는다.
func UpdateSeller(ctx context.Context, db *sqlx.DB, adminID, id int64, in SellerInput, now time.Time) error {
	if err := in.validate(); err != nil {
		return err
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var before Seller
	if err := tx.GetContext(ctx, &before, `SELECT id, name, domain, active FROM sellers WHERE id = $1 FOR UPDATE`, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if before.Domain != in.Domain {
		var n int
		if err := tx.GetContext(ctx, &n, `SELECT count(*) FROM offers WHERE seller_id = $1`, id); err != nil {
			return err
		}
		if n > 0 {
			return Invalid("판매 조건이 %d개 연결되어 있어 도메인을 바꿀 수 없습니다", n)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sellers SET name = $2, domain = $3 WHERE id = $1`, id, strings.TrimSpace(in.Name), in.Domain); err != nil {
		return err
	}
	if err := core.Audit(ctx, tx, adminID, "seller.update", "seller", id, before, in); err != nil {
		return err
	}
	if err := core.Enqueue(ctx, tx, "page.refresh", map[string]int64{"seller_id": id}, now); err != nil {
		return err
	}
	return tx.Commit()
}

// SetSellerActive 는 판매처를 비활성화하거나 다시 켠다. 비활성 판매처의 판매 조건은 공개 비교와 구매 링크에서 빠진다.
func SetSellerActive(ctx context.Context, db *sqlx.DB, adminID, id int64, active bool, now time.Time) error {
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var cur bool
	if err := tx.GetContext(ctx, &cur, `SELECT active FROM sellers WHERE id = $1 FOR UPDATE`, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sellers SET active = $2 WHERE id = $1`, id, active); err != nil {
		return err
	}
	if err := core.Audit(ctx, tx, adminID, "seller.set_active", "seller", id, map[string]bool{"active": cur}, map[string]bool{"active": active}); err != nil {
		return err
	}
	if err := core.Enqueue(ctx, tx, "page.refresh", map[string]int64{"seller_id": id}, now); err != nil {
		return err
	}
	return tx.Commit()
}

// --- 판매 조건 검색 -----------------------------------------------------------

// ListRow 는 판매 조건 목록 한 줄이다.
type ListRow struct {
	ID          int64     `db:"id"`
	Product     string    `db:"product"`
	Variant     string    `db:"variant"`
	Category    string    `db:"category"`
	Seller      string    `db:"seller"`
	Price       int64     `db:"price"`
	Status      string    `db:"status"`
	VerifiedAt  time.Time `db:"verified_at"`
	ExpiresAt   time.Time `db:"expires_at"`
	OpenReports int       `db:"open_reports"`
	LicenseID   int64     `db:"license_id"`
}

// Filter 는 판매 조건 검색 조건이다. 빈 값은 조건 없음이다.
type Filter struct {
	Q          string
	CategoryID int64
	SellerID   int64
	LicenseID  int64
	Status     string
	Expired    *bool // true: 만료됨, false: 유효
	Now        time.Time
	Page       core.PageReq
}

// SearchOffers 는 판매 조건을 검색한다(상품명·규격·판매처명, 상품군, 판매처, 원천, 상태, 만료 여부).
func SearchOffers(ctx context.Context, q sqlx.QueryerContext, f Filter) (core.Paged[ListRow], error) {
	f.Page = f.Page.Normalize()
	exp := any(nil)
	if f.Expired != nil {
		exp = *f.Expired
	}
	const expr = `(o.verified_at + make_interval(secs => LEAST(c.ttl_seconds, l.ttl_seconds)))`
	where := ` WHERE ($1 = '' OR p.name ILIKE '%' || $1 || '%' OR v.label ILIKE '%' || $1 || '%' OR s.name ILIKE '%' || $1 || '%')
		AND ($2 = 0 OR p.category_id = $2) AND ($3 = 0 OR o.seller_id = $3) AND ($4 = 0 OR o.source_license_id = $4)
		AND ($5 = '' OR o.status = $5) AND ($6::boolean IS NULL OR ($6::boolean = (` + expr + ` <= $7::timestamptz)))`
	args := []any{catalog.EscapeLike(f.Q), f.CategoryID, f.SellerID, f.LicenseID, f.Status, exp, f.Now}
	from := ` FROM offers o JOIN variants v ON v.id = o.variant_id JOIN products p ON p.id = v.product_id JOIN categories c ON c.id = p.category_id
		JOIN sellers s ON s.id = o.seller_id JOIN source_licenses l ON l.id = o.source_license_id`
	out := core.Paged[ListRow]{Page: f.Page.Page, PerPage: f.Page.PerPage}
	if err := sqlx.GetContext(ctx, q, &out.Total, `SELECT count(*)`+from+where, args...); err != nil {
		return out, err
	}
	err := sqlx.SelectContext(ctx, q, &out.Items, `SELECT o.id, p.name AS product, v.label AS variant, c.name AS category, s.name AS seller, o.price, o.status, o.verified_at,
		`+expr+` AS expires_at, (SELECT count(*) FROM price_reports r WHERE r.offer_id = o.id AND r.status = 'open') AS open_reports, o.source_license_id AS license_id`+
		from+where+` ORDER BY o.id DESC LIMIT $8 OFFSET $9`, append(args, f.Page.Limit(), f.Page.Offset())...)
	return out, err
}

// Observation 은 가격 확인 이력 한 건이다.
type Observation struct {
	ObservedAt time.Time      `db:"observed_at"`
	Price      int64          `db:"price"`
	Stock      sql.NullInt64  `db:"stock"`
	Status     string         `db:"status"`
	PolicyID   sql.NullInt64  `db:"shipping_policy_id"`
	PolicyVer  sql.NullInt64  `db:"policy_version"`
	Costs      []byte         `db:"costs"`
	Admin      sql.NullString `db:"admin_name"`
	Note       string         `db:"note"`
}

// Observations 는 판매 조건의 가격 확인 이력을 최신순으로 반환한다. 확인 당시의 배송 정책 버전도 함께 보여 준다.
func Observations(ctx context.Context, q sqlx.QueryerContext, offerID int64, page core.PageReq) (core.Paged[Observation], error) {
	page = page.Normalize()
	out := core.Paged[Observation]{Page: page.Page, PerPage: page.PerPage}
	if err := sqlx.GetContext(ctx, q, &out.Total, `SELECT count(*) FROM offer_observations WHERE offer_id = $1`, offerID); err != nil {
		return out, err
	}
	err := sqlx.SelectContext(ctx, q, &out.Items, `SELECT ob.observed_at, ob.price, ob.stock, ob.status, ob.shipping_policy_id, sp.version AS policy_version, ob.costs, a.username AS admin_name, ob.note
		FROM offer_observations ob LEFT JOIN shipping_policies sp ON sp.id = ob.shipping_policy_id LEFT JOIN admins a ON a.id = ob.admin_id
		WHERE ob.offer_id = $1 ORDER BY ob.observed_at DESC, ob.id DESC LIMIT $2 OFFSET $3`, offerID, page.Limit(), page.Offset())
	return out, err
}

// GetListRow 는 판매 조건 하나를 목록 형식으로 읽는다. 없으면 ErrNotFound.
func GetListRow(ctx context.Context, q sqlx.QueryerContext, id int64, now time.Time) (ListRow, error) {
	var r ListRow
	err := sqlx.GetContext(ctx, q, &r, `SELECT o.id, p.name AS product, v.label AS variant, c.name AS category, s.name AS seller, o.price, o.status, o.verified_at,
		(o.verified_at + make_interval(secs => LEAST(c.ttl_seconds, l.ttl_seconds))) AS expires_at,
		(SELECT count(*) FROM price_reports r WHERE r.offer_id = o.id AND r.status = 'open') AS open_reports, o.source_license_id AS license_id
		FROM offers o JOIN variants v ON v.id = o.variant_id JOIN products p ON p.id = v.product_id JOIN categories c ON c.id = p.category_id
		JOIN sellers s ON s.id = o.seller_id JOIN source_licenses l ON l.id = o.source_license_id WHERE o.id = $1`, id)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	_ = now
	return r, err
}

// QueueRow 는 재확인 대기열의 한 줄이다. Priority: 1 신고, 2 만료, 3 만료 임박.
type QueueRow struct {
	ListRow
	Priority int `db:"prio"`
}

// ReverifyQueue 는 재확인이 필요한 판매 조건을 신고 → 만료 → 만료 임박 순으로 반환한다.
func ReverifyQueue(ctx context.Context, q sqlx.QueryerContext, now time.Time, soon time.Duration) ([]QueueRow, error) {
	const expr = `(o.verified_at + make_interval(secs => LEAST(c.ttl_seconds, l.ttl_seconds)))`
	var rows []QueueRow
	err := sqlx.SelectContext(ctx, q, &rows, `SELECT * FROM (
		SELECT o.id, p.name AS product, v.label AS variant, c.name AS category, s.name AS seller, o.price, o.status, o.verified_at, `+expr+` AS expires_at,
		       (SELECT count(*) FROM price_reports r WHERE r.offer_id = o.id AND r.status = 'open') AS open_reports, o.source_license_id AS license_id,
		       CASE WHEN (SELECT count(*) FROM price_reports r WHERE r.offer_id = o.id AND r.status = 'open') > 0 THEN 1
		            WHEN `+expr+` <= $1 THEN 2 WHEN `+expr+` <= $1 + $2 * interval '1 second' THEN 3 ELSE 0 END AS prio
		FROM offers o JOIN variants v ON v.id = o.variant_id JOIN products p ON p.id = v.product_id JOIN categories c ON c.id = p.category_id
		JOIN sellers s ON s.id = o.seller_id JOIN source_licenses l ON l.id = o.source_license_id WHERE o.status <> 'suspended') x
		WHERE prio > 0 ORDER BY prio, expires_at, id`, now, int64(soon.Seconds()))
	return rows, err
}

// ExpiryStats 는 판매 중인 판매 조건 수와 그중 확인 유효 시간이 지난 수다.
func ExpiryStats(ctx context.Context, q sqlx.QueryerContext, now time.Time) (active, expired int, err error) {
	err = q.QueryRowxContext(ctx, `SELECT count(*), count(*) FILTER (WHERE o.verified_at + make_interval(secs => LEAST(c.ttl_seconds, l.ttl_seconds)) <= $1)
		FROM offers o JOIN variants v ON v.id = o.variant_id JOIN products p ON p.id = v.product_id
		JOIN categories c ON c.id = p.category_id JOIN source_licenses l ON l.id = o.source_license_id WHERE o.status = 'active'`, now).Scan(&active, &expired)
	return
}

// State 는 판매 조건의 현재 값이다(피드 동기화의 변경 비교용).
type State struct {
	ID         int64
	VariantID  int64
	SellerID   int64
	URL        string
	Price      int64
	Stock      *int64
	Status     string
	PolicyID   *int64
	VerifiedAt time.Time
	Costs      map[string]*int64 // 지역 '*' 비용
}

// GetState 는 판매 조건의 현재 값을 읽는다.
func GetState(ctx context.Context, q sqlx.QueryerContext, id int64) (State, error) {
	var r struct {
		ID         int64         `db:"id"`
		VariantID  int64         `db:"variant_id"`
		SellerID   int64         `db:"seller_id"`
		URL        string        `db:"url"`
		Price      int64         `db:"price"`
		Stock      sql.NullInt64 `db:"stock"`
		Status     string        `db:"status"`
		PolicyID   sql.NullInt64 `db:"shipping_policy_id"`
		VerifiedAt time.Time     `db:"verified_at"`
	}
	if err := sqlx.GetContext(ctx, q, &r, `SELECT id, variant_id, seller_id, url, price, stock, status, shipping_policy_id, verified_at FROM offers WHERE id = $1`, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return State{}, ErrNotFound
		}
		return State{}, err
	}
	st := State{ID: r.ID, VariantID: r.VariantID, SellerID: r.SellerID, URL: r.URL, Price: r.Price, Stock: nullPtr(r.Stock), Status: r.Status, PolicyID: nullPtr(r.PolicyID), VerifiedAt: r.VerifiedAt, Costs: map[string]*int64{}}
	var cs []struct {
		Kind   string        `db:"kind"`
		Amount sql.NullInt64 `db:"amount"`
	}
	if err := sqlx.SelectContext(ctx, q, &cs, `SELECT kind, amount FROM offer_costs WHERE offer_id = $1 AND region = '*'`, id); err != nil {
		return st, err
	}
	for _, c := range cs {
		st.Costs[c.Kind] = nullPtr(c.Amount)
	}
	return st, nil
}

// UpdateLinks 는 구매 URL 과 배송 정책을 바꾼다(변경 이력 포함). 판매 가격·재고·상태는 Verify 로 바꾼다.
func UpdateLinks(ctx context.Context, db *sqlx.DB, adminID, id int64, url *string, policyID *int64, now time.Time) error {
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var cur struct {
		URL      string        `db:"url"`
		SellerID int64         `db:"seller_id"`
		PolicyID sql.NullInt64 `db:"shipping_policy_id"`
		Domain   string        `db:"domain"`
	}
	if err := tx.GetContext(ctx, &cur, `SELECT o.url, o.seller_id, o.shipping_policy_id, s.domain FROM offers o JOIN sellers s ON s.id = o.seller_id WHERE o.id = $1 FOR UPDATE OF o`, id); err != nil {
		return ErrNotFound
	}
	newURL, newPolicy := cur.URL, nullPtr(cur.PolicyID)
	if url != nil {
		if !HostAllowed(*url, cur.Domain) {
			return Invalid("구매 링크는 판매처 도메인(%s)의 https 주소여야 합니다", cur.Domain)
		}
		newURL = *url
	}
	if policyID != nil {
		newPolicy = policyID
	}
	if _, err := tx.ExecContext(ctx, `UPDATE offers SET url = $2, shipping_policy_id = $3, updated_at = $4 WHERE id = $1`, id, newURL, newPolicy, now); err != nil {
		return Invalid("배송 정책을 바꿀 수 없습니다(이 판매처의 정책이어야 합니다)")
	}
	if err := core.Audit(ctx, tx, adminID, "offer.update_links", "offer", id,
		map[string]any{"url": cur.URL, "shipping_policy_id": nullPtr(cur.PolicyID)}, map[string]any{"url": newURL, "shipping_policy_id": newPolicy}); err != nil {
		return err
	}
	if err := core.Enqueue(ctx, tx, "page.refresh", map[string]int64{"offer_id": id}, now); err != nil {
		return err
	}
	return tx.Commit()
}
