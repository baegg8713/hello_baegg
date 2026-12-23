package growth

import (
	"context"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"

	"searchproxy/internal/core"
)

// 제휴 상태. 승인 전(draft)과 중지(suspended) 제휴사의 링크는 쓰지 않는다.
const (
	PartnerDraft     = "draft"
	PartnerApproved  = "approved"
	PartnerSuspended = "suspended"
)

// Partner 는 제휴사다.
type Partner struct {
	ID           int64          `db:"id"`
	Code         string         `db:"code"`
	Name         string         `db:"name"`
	Status       string         `db:"status"`
	ApprovedAt   sql.NullTime   `db:"approved_at"`
	ClickParam   string         `db:"click_param"`
	AllowedHosts pq.StringArray `db:"allowed_hosts"`
	ImportFormat string         `db:"import_format"`
	Notes        string         `db:"notes"`
}

// PartnerInput 은 제휴사 등록·수정 입력이다.
type PartnerInput struct {
	Code         string   `json:"code"`
	Name         string   `json:"name"`
	ClickParam   string   `json:"click_param"`
	AllowedHosts []string `json:"allowed_hosts"`
	ImportFormat string   `json:"import_format"`
	Notes        string   `json:"notes"`
}

var (
	codeRe  = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)
	paramRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)
	hostRe  = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z]{2,}$`)
)

func (in *PartnerInput) validate() error {
	if !codeRe.MatchString(in.Code) {
		return core.Invalid("제휴사 코드는 영문 소문자로 시작하는 소문자·숫자·밑줄·하이픈이어야 합니다")
	}
	if strings.TrimSpace(in.Name) == "" {
		return core.Invalid("제휴사 이름이 필요합니다")
	}
	if in.ClickParam == "" {
		in.ClickParam = "subid"
	}
	if !paramRe.MatchString(in.ClickParam) {
		return core.Invalid("클릭 식별자 매개변수 이름이 올바르지 않습니다")
	}
	if in.ImportFormat == "" {
		in.ImportFormat = "generic"
	}
	if _, ok := importers[in.ImportFormat]; !ok {
		return core.Invalid("지원하지 않는 정산 파일 형식입니다: %q", in.ImportFormat)
	}
	hosts := make([]string, 0, len(in.AllowedHosts))
	for _, h := range in.AllowedHosts {
		h = strings.ToLower(strings.TrimSpace(h))
		if !hostRe.MatchString(h) {
			return core.Invalid("허용 도메인 형식이 올바르지 않습니다: %q", h)
		}
		hosts = append(hosts, h)
	}
	in.AllowedHosts = hosts
	return nil
}

const partnerCols = `id, code, name, status, approved_at, click_param, allowed_hosts, import_format, notes`

// ListPartners 는 제휴사 목록이다.
func ListPartners(ctx context.Context, q sqlx.QueryerContext) ([]Partner, error) {
	var ps []Partner
	err := sqlx.SelectContext(ctx, q, &ps, `SELECT `+partnerCols+` FROM affiliate_partners ORDER BY id`)
	return ps, err
}

// GetPartner 는 제휴사 하나를 읽는다.
func GetPartner(ctx context.Context, q sqlx.QueryerContext, id int64) (Partner, error) {
	var p Partner
	err := sqlx.GetContext(ctx, q, &p, `SELECT `+partnerCols+` FROM affiliate_partners WHERE id = $1`, id)
	if errors.Is(err, sql.ErrNoRows) {
		return p, core.ErrNotFound
	}
	return p, err
}

func nonNilStrings(v []string) any {
	if v == nil {
		v = []string{}
	}
	return pq.Array(v)
}

// SavePartner 는 제휴사를 등록(id 0)하거나 수정한다. 새 제휴사는 항상 draft(비활성)로 시작한다.
func SavePartner(ctx context.Context, db *sqlx.DB, adminID, id int64, in PartnerInput) (int64, error) {
	if err := in.validate(); err != nil {
		return 0, err
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if id == 0 {
		if err := tx.GetContext(ctx, &id, `INSERT INTO affiliate_partners (code, name, click_param, allowed_hosts, import_format, notes) VALUES ($1,$2,$3,$4,$5,$6) RETURNING id`,
			in.Code, strings.TrimSpace(in.Name), in.ClickParam, nonNilStrings(in.AllowedHosts), in.ImportFormat, in.Notes); err != nil {
			if isUnique(err) {
				return 0, core.Conflict("같은 코드의 제휴사가 이미 있습니다")
			}
			return 0, err
		}
		return id, finish(ctx, tx, adminID, "affiliate.partner.create", id, nil, in)
	}
	var before Partner
	if err := tx.GetContext(ctx, &before, `SELECT `+partnerCols+` FROM affiliate_partners WHERE id = $1 FOR UPDATE`, id); err != nil {
		return 0, core.ErrNotFound
	}
	if before.Code != in.Code {
		return 0, core.Invalid("제휴사 코드는 바꿀 수 없습니다")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE affiliate_partners SET name=$2, click_param=$3, allowed_hosts=$4, import_format=$5, notes=$6 WHERE id=$1`,
		id, strings.TrimSpace(in.Name), in.ClickParam, nonNilStrings(in.AllowedHosts), in.ImportFormat, in.Notes); err != nil {
		return 0, err
	}
	return id, finish(ctx, tx, adminID, "affiliate.partner.update", id, before, in)
}

func finish(ctx context.Context, tx *sqlx.Tx, adminID int64, action string, id int64, before, after any) error {
	if err := core.Audit(ctx, tx, adminID, action, "affiliate_partner", id, before, after); err != nil {
		return err
	}
	return tx.Commit()
}

func isUnique(err error) bool {
	var pe interface{ SQLState() string }
	return errors.As(err, &pe) && pe.SQLState() == "23505"
}

// SetPartnerStatus 는 제휴사 상태를 바꾼다(draft → approved → suspended). 승인해도 서버 설정 AFFILIATE_ACTIVE 가 꺼져 있으면 링크는 쓰이지 않는다.
func SetPartnerStatus(ctx context.Context, db *sqlx.DB, adminID, id int64, status string, now time.Time) error {
	switch status {
	case PartnerDraft, PartnerApproved, PartnerSuspended:
	default:
		return core.Invalid("상태 값이 올바르지 않습니다")
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var cur string
	if err := tx.GetContext(ctx, &cur, `SELECT status FROM affiliate_partners WHERE id = $1 FOR UPDATE`, id); err != nil {
		return core.ErrNotFound
	}
	var approved any
	if status == PartnerApproved {
		approved = now
	}
	if _, err := tx.ExecContext(ctx, `UPDATE affiliate_partners SET status = $2, approved_at = COALESCE($3, approved_at) WHERE id = $1`, id, status, approved); err != nil {
		return err
	}
	return finish(ctx, tx, adminID, "affiliate.partner.status", id, map[string]string{"status": cur}, map[string]string{"status": status})
}

// --- 링크 ------------------------------------------------------------------

// Link 는 판매 조건에 연결된 제휴 구매 주소다.
type Link struct {
	ID        int64        `db:"id"`
	PartnerID int64        `db:"partner_id"`
	OfferID   int64        `db:"offer_id"`
	URL       string       `db:"url"`
	ValidFrom time.Time    `db:"valid_from"`
	ValidTo   sql.NullTime `db:"valid_to"`
	Active    bool         `db:"active"`
}

// LinkInput 은 제휴 링크 등록 입력이다.
type LinkInput struct {
	PartnerID int64      `json:"partner_id"`
	OfferID   int64      `json:"offer_id"`
	URL       string     `json:"url"`
	ValidFrom *time.Time `json:"valid_from"`
	ValidTo   *time.Time `json:"valid_to"`
}

// hostAllowed 는 제휴 링크 도메인이 제휴사의 허용 도메인(또는 하위 도메인)인지 확인한다.
func hostAllowed(rawURL string, hosts []string) bool {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" {
		return false
	}
	h := strings.ToLower(u.Hostname())
	for _, a := range hosts {
		if h == a || strings.HasSuffix(h, "."+a) {
			return true
		}
	}
	return false
}

// CreateLink 는 제휴 링크를 등록한다. 주소는 제휴사가 허용한 도메인의 https 여야 한다.
func CreateLink(ctx context.Context, db *sqlx.DB, adminID int64, in LinkInput, now time.Time) (int64, error) {
	p, err := GetPartner(ctx, db, in.PartnerID)
	if err != nil {
		return 0, core.Invalid("제휴사를 찾을 수 없습니다")
	}
	if !hostAllowed(in.URL, p.AllowedHosts) {
		return 0, core.Invalid("제휴 링크는 제휴사가 허용한 도메인(%s)의 https 주소여야 합니다", strings.Join(p.AllowedHosts, ", "))
	}
	from := now
	if in.ValidFrom != nil {
		from = *in.ValidFrom
	}
	if in.ValidTo != nil && !in.ValidTo.After(from) {
		return 0, core.Invalid("유효 종료 시각은 시작 시각보다 늦어야 합니다")
	}
	var n int
	if err := db.GetContext(ctx, &n, `SELECT count(*) FROM offers WHERE id = $1`, in.OfferID); err != nil || n == 0 {
		return 0, core.Invalid("판매 조건을 찾을 수 없습니다")
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var id int64
	if err := tx.GetContext(ctx, &id, `INSERT INTO affiliate_links (partner_id, offer_id, url, valid_from, valid_to) VALUES ($1,$2,$3,$4,$5) RETURNING id`,
		in.PartnerID, in.OfferID, in.URL, from, in.ValidTo); err != nil {
		return 0, err
	}
	if err := core.Audit(ctx, tx, adminID, "affiliate.link.create", "affiliate_link", id, nil, in); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// SetLinkActive 는 링크를 켜거나 끈다(삭제하지 않는다).
func SetLinkActive(ctx context.Context, db *sqlx.DB, adminID, id int64, active bool) error {
	res, err := db.ExecContext(ctx, `UPDATE affiliate_links SET active = $2 WHERE id = $1`, id, active)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return core.ErrNotFound
	}
	return core.Audit(ctx, db, adminID, "affiliate.link.set_active", "affiliate_link", id, nil, map[string]bool{"active": active})
}

// ListLinks 는 제휴 링크 목록이다.
func ListLinks(ctx context.Context, q sqlx.QueryerContext, offerID int64) ([]Link, error) {
	var ls []Link
	err := sqlx.SelectContext(ctx, q, &ls, `SELECT id, partner_id, offer_id, url, valid_from, valid_to, active FROM affiliate_links WHERE ($1 = 0 OR offer_id = $1) ORDER BY id DESC LIMIT 500`, offerID)
	return ls, err
}

// Resolved 는 /go 가 사용할 제휴 이동 정보다.
type Resolved struct {
	Link    Link
	Partner Partner
}

// ResolveLink 는 판매 조건의 유효한 제휴 링크를 찾는다. 제휴사가 승인(approved)이고 링크가 활성이며 유효 기간 안이고
// 주소 도메인이 허용 목록에 있을 때만 반환한다. 없으면 nil 이며 호출자는 일반 판매처 주소로 이동한다.
func ResolveLink(ctx context.Context, q sqlx.QueryerContext, offerID int64, now time.Time) (*Resolved, error) {
	var l Link
	err := sqlx.GetContext(ctx, q, &l, `SELECT l.id, l.partner_id, l.offer_id, l.url, l.valid_from, l.valid_to, l.active FROM affiliate_links l
		JOIN affiliate_partners p ON p.id = l.partner_id
		WHERE l.offer_id = $1 AND l.active AND p.status = 'approved' AND l.valid_from <= $2 AND (l.valid_to IS NULL OR l.valid_to > $2)
		ORDER BY l.id DESC LIMIT 1`, offerID, now)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p, err := GetPartner(ctx, q, l.PartnerID)
	if err != nil {
		return nil, err
	}
	if !hostAllowed(l.URL, p.AllowedHosts) {
		return nil, nil
	}
	return &Resolved{Link: l, Partner: p}, nil
}

// WithClickID 는 제휴 주소에 클릭 식별자를 붙인다. 기존 같은 이름의 매개변수는 덮어쓴다.
func WithClickID(rawURL, param, token string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set(param, token)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// NewClickToken 은 클릭 식별자를 만든다.
func NewClickToken() string { return newID() }

// ClickWithAffiliate 는 제휴 이동 클릭을 기록한다(토큰과 링크 연결).
func (t *Tracker) ClickWithAffiliate(ctx context.Context, v Visit, offerID int64, pagePath string, units int64, group, token string, linkID int64, now time.Time) error {
	var grp, tok, lid any
	if group != "" {
		grp = group
	}
	if token != "" {
		tok = token
	}
	if linkID != 0 {
		lid = linkID
	}
	_, err := t.DB.ExecContext(ctx, `INSERT INTO outbound_clicks (offer_id, page_path, visitor_id, session_id, first_source, visit_source, units, experiment_group, click_token, affiliate_link_id, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`, offerID, pagePath, v.VisitorID, v.SessionID, v.FirstSource, v.Source, units, grp, tok, lid, now)
	return err
}

// --- 정산 가져오기 -----------------------------------------------------------

// ConversionRow 는 정산 파일의 주문 한 줄을 표준 형식으로 바꾼 것이다.
type ConversionRow struct {
	OrderID    string
	OrderedAt  time.Time
	Amount     int64
	Commission int64
	Status     string // pending | approved | canceled
	ClickToken string
	OfferID    int64
}

// Importer 는 제휴사별 정산 파일을 표준 형식으로 읽는다. 제휴사마다 형식이 달라 독립된 구현으로 등록한다.
type Importer interface {
	Parse(r io.Reader) (rows []ConversionRow, rejects []string, err error)
}

var importers = map[string]Importer{"generic": genericCSV{}}

// RegisterImporter 는 정산 파일 형식을 등록한다.
func RegisterImporter(name string, im Importer) { importers[name] = im }

// ImporterNames 는 등록된 형식 이름이다.
func ImporterNames() []string {
	var out []string
	for k := range importers {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

type genericCSV struct{}

func normalizeStatus(s string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "pending", "대기", "waiting":
		return "pending", true
	case "approved", "confirmed", "승인", "확정":
		return "approved", true
	case "canceled", "cancelled", "rejected", "취소", "반려":
		return "canceled", true
	}
	return "", false
}

func parseTime(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, time.FixedZone("KST", 9*3600)); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("날짜 형식이 올바르지 않습니다: %q", s)
}

// Parse 는 헤더가 있는 CSV 를 읽는다. 열: order_id, ordered_at, amount, commission, status, click_id(선택), offer_id(선택).
func (genericCSV) Parse(r io.Reader) ([]ConversionRow, []string, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	cr.TrimLeadingSpace = true
	head, err := cr.Read()
	if err != nil {
		return nil, nil, core.Invalid("정산 파일의 헤더를 읽을 수 없습니다")
	}
	col := map[string]int{}
	for i, h := range head {
		col[strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\ufeff")))] = i
	}
	for _, need := range []string{"order_id", "ordered_at", "amount", "commission", "status"} {
		if _, ok := col[need]; !ok {
			return nil, nil, core.Invalid("정산 파일에 %q 열이 없습니다", need)
		}
	}
	get := func(rec []string, name string) string {
		if i, ok := col[name]; ok && i < len(rec) {
			return strings.TrimSpace(rec[i])
		}
		return ""
	}
	var rows []ConversionRow
	var rejects []string
	line := 1
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		line++
		if err != nil {
			rejects = append(rejects, fmt.Sprintf("%d행: %v", line, err))
			continue
		}
		if len(rec) == 1 && strings.TrimSpace(rec[0]) == "" {
			continue
		}
		row, e := parseRow(get, rec)
		if e != nil {
			rejects = append(rejects, fmt.Sprintf("%d행: %v", line, e))
			continue
		}
		rows = append(rows, row)
	}
	return rows, rejects, nil
}

func parseRow(get func([]string, string) string, rec []string) (ConversionRow, error) {
	var row ConversionRow
	row.OrderID = get(rec, "order_id")
	if row.OrderID == "" || len(row.OrderID) > 100 {
		return row, errors.New("order_id 가 비어 있거나 너무 깁니다")
	}
	var err error
	if row.OrderedAt, err = parseTime(get(rec, "ordered_at")); err != nil {
		return row, err
	}
	if row.Amount, err = strconv.ParseInt(strings.ReplaceAll(get(rec, "amount"), ",", ""), 10, 64); err != nil || row.Amount < 0 {
		return row, errors.New("amount 가 올바르지 않습니다")
	}
	if row.Commission, err = strconv.ParseInt(strings.ReplaceAll(get(rec, "commission"), ",", ""), 10, 64); err != nil || row.Commission < 0 {
		return row, errors.New("commission 이 올바르지 않습니다")
	}
	var ok bool
	if row.Status, ok = normalizeStatus(get(rec, "status")); !ok {
		return row, fmt.Errorf("status %q 를 해석할 수 없습니다", get(rec, "status"))
	}
	row.ClickToken = get(rec, "click_id")
	if v := get(rec, "offer_id"); v != "" {
		if row.OfferID, err = strconv.ParseInt(v, 10, 64); err != nil || row.OfferID < 0 {
			return row, errors.New("offer_id 가 올바르지 않습니다")
		}
	}
	return row, nil
}

// ImportResult 는 가져오기 결과다.
type ImportResult struct {
	BatchID   int64
	Total     int
	Inserted  int
	Updated   int
	Unchanged int // 이미 같은 내용으로 정산된 주문(중복 정산 방지)
	Rejected  int
	Rejects   []string
}

// ImportConversions 는 정산 파일을 읽어 주문을 반영한다. 같은 (제휴사, 주문 번호)는 한 번만 저장하며,
// 다시 가져오면 내용이 같으면 변경 없음, 상태나 금액이 다르면 갱신한다(취소 반영). 한 번의 가져오기는 한 트랜잭션이다.
func ImportConversions(ctx context.Context, db *sqlx.DB, adminID, partnerID int64, filename string, r io.Reader, now time.Time) (ImportResult, error) {
	var res ImportResult
	p, err := GetPartner(ctx, db, partnerID)
	if err != nil {
		return res, err
	}
	im, ok := importers[p.ImportFormat]
	if !ok {
		return res, core.Invalid("지원하지 않는 정산 파일 형식입니다")
	}
	rows, rejects, err := im.Parse(r)
	if err != nil {
		return res, err
	}
	res.Rejects, res.Rejected, res.Total = rejects, len(rejects), len(rows)+len(rejects)
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return res, err
	}
	defer tx.Rollback()
	if err := tx.GetContext(ctx, &res.BatchID, `INSERT INTO affiliate_import_batches (partner_id, filename, total_rows, inserted, updated, unchanged, rejected, created_by) VALUES ($1,$2,0,0,0,0,0,$3) RETURNING id`,
		partnerID, filename, nullID(adminID)); err != nil {
		return res, err
	}
	for _, row := range rows {
		// 클릭 식별자가 우리 클릭과 일치하면 그 판매 조건을 우선한다.
		var token, offer any
		if row.ClickToken != "" {
			var clickOffer sql.NullInt64
			err := tx.GetContext(ctx, &clickOffer, `SELECT offer_id FROM outbound_clicks WHERE click_token = $1`, row.ClickToken)
			if err == nil {
				token = row.ClickToken
				if clickOffer.Valid {
					offer = clickOffer.Int64
				}
			} else if !errors.Is(err, sql.ErrNoRows) {
				return res, err
			}
		}
		if offer == nil && row.OfferID != 0 {
			var n int
			if err := tx.GetContext(ctx, &n, `SELECT count(*) FROM offers WHERE id = $1`, row.OfferID); err != nil {
				return res, err
			}
			if n > 0 {
				offer = row.OfferID
			}
		}
		var existing struct {
			ID         int64          `db:"id"`
			Amount     int64          `db:"order_amount"`
			Commission int64          `db:"commission"`
			Status     string         `db:"status"`
			Token      sql.NullString `db:"click_token"`
		}
		err := tx.GetContext(ctx, &existing, `SELECT id, order_amount, commission, status, click_token FROM affiliate_conversions WHERE partner_id = $1 AND external_order_id = $2 FOR UPDATE`, partnerID, row.OrderID)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if _, err := tx.ExecContext(ctx, `INSERT INTO affiliate_conversions (partner_id, external_order_id, click_token, offer_id, order_amount, commission, status, ordered_at, batch_id, created_at, updated_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$10)`, partnerID, row.OrderID, token, offer, row.Amount, row.Commission, row.Status, row.OrderedAt, res.BatchID, now); err != nil {
				return res, err
			}
			res.Inserted++
		case err != nil:
			return res, err
		case existing.Amount == row.Amount && existing.Commission == row.Commission && existing.Status == row.Status:
			res.Unchanged++
		default:
			if _, err := tx.ExecContext(ctx, `UPDATE affiliate_conversions SET order_amount=$2, commission=$3, status=$4, batch_id=$5, updated_at=$6 WHERE id=$1`,
				existing.ID, row.Amount, row.Commission, row.Status, res.BatchID, now); err != nil {
				return res, err
			}
			res.Updated++
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE affiliate_import_batches SET total_rows=$2, inserted=$3, updated=$4, unchanged=$5, rejected=$6 WHERE id=$1`,
		res.BatchID, res.Total, res.Inserted, res.Updated, res.Unchanged, res.Rejected); err != nil {
		return res, err
	}
	if err := core.Audit(ctx, tx, adminID, "affiliate.import", "affiliate_partner", partnerID, nil, res); err != nil {
		return res, err
	}
	return res, tx.Commit()
}

func nullID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}
