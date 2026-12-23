package feed

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"

	"searchproxy/internal/catalog"
	"searchproxy/internal/catalog/unit"
	"searchproxy/internal/core"
	"searchproxy/internal/offer"
)

// 피드 항목 처리 결과.
const (
	StatusApplied     = "applied"
	StatusUnchanged   = "unchanged"
	StatusStale       = "stale"
	StatusInvalid     = "invalid"
	StatusNeedsReview = "needs_review"
	StatusRejected    = "rejected"
	StatusEnded       = "ended"
)

const (
	MaxItemsPerBatch = 20000
	// 한 번의 전체 목록으로 이 비율을 넘는 판매 조건이 사라지면 데이터 이상으로 보고 판매 종료 처리를 하지 않는다.
	maxEndedRatio = 0.5
	// 전체 목록에서 검증에 실패한 항목이 이 비율을 넘으면 불완전한 목록으로 본다.
	maxInvalidRatio = 0.2
)

// Item 은 외부 피드 항목의 표준 형식이다.
type Item struct {
	ListingID        string                      `json:"listing_id"`
	OptionID         string                      `json:"option_id"`
	Op               string                      `json:"op"` // upsert(기본) | delete
	ObservedAt       *time.Time                  `json:"observed_at"`
	Category         string                      `json:"category"`
	Brand            string                      `json:"brand"`
	ProductName      string                      `json:"product_name"`
	Model            string                      `json:"model"`
	GTIN             string                      `json:"gtin"`
	VariantLabel     string                      `json:"variant_label"`
	Attrs            map[string]catalog.RawValue `json:"attrs"`
	URL              string                      `json:"url"`
	Price            int64                       `json:"price"`
	Stock            *int64                      `json:"stock"`
	Costs            map[string]*int64           `json:"costs"` // 비용 종류 → 금액(null 은 미확인)
	ShippingPolicyID *int64                      `json:"shipping_policy_id"`
}

// Batch 는 한 번 수신한 피드다. full 은 전체 목록, delta 는 변경분이다.
type Batch struct {
	Kind          string `json:"kind"`
	Complete      bool   `json:"complete"`
	ExpectedCount *int   `json:"expected_count"`
	Key           string `json:"key"` // 비우면 내용 해시를 쓴다
	Items         []Item `json:"items"`
}

// Result 는 배치 처리 결과다.
type Result struct {
	BatchID   int64
	Status    string // applied | partial | failed
	Duplicate bool   // 이미 처리한 같은 배치라 아무것도 하지 않았다
	Applied   int
	Unchanged int
	Stale     int
	Invalid   int
	Review    int
	Rejected  int
	Ended     int
	Note      string
}

// Pipeline 은 피드 수집 파이프라인이다.
type Pipeline struct {
	DB    *sqlx.DB
	Reg   offer.Registrar
	Units *unit.Registry
}

// Source 는 피드 원천 설정이다.
type Source struct {
	ID               int64         `db:"id"`
	Name             string        `db:"name"`
	Kind             string        `db:"kind"`
	SellerID         int64         `db:"seller_id"`
	LicenseID        int64         `db:"license_id"`
	ShippingPolicyID sql.NullInt64 `db:"shipping_policy_id"`
	AutoCreate       bool          `db:"auto_create"`
	Active           bool          `db:"active"`
	Domain           string        `db:"domain"`
}

func (s Source) policy() *int64 {
	if s.ShippingPolicyID.Valid {
		v := s.ShippingPolicyID.Int64
		return &v
	}
	return nil
}

func batchKey(b Batch) string {
	if b.Key != "" {
		return b.Key
	}
	raw, _ := json.Marshal(b)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func loadSource(ctx context.Context, q sqlx.QueryerContext, id int64) (Source, error) {
	var s Source
	err := sqlx.GetContext(ctx, q, &s, `SELECT f.id, f.name, f.kind, f.seller_id, f.license_id, f.shipping_policy_id, f.auto_create, f.active, sl.domain
		FROM feed_sources f JOIN sellers sl ON sl.id = f.seller_id WHERE f.id = $1`, id)
	if errors.Is(err, sql.ErrNoRows) {
		return s, core.ErrNotFound
	}
	return s, err
}

// Process 는 배치를 파이프라인에 태운다. 같은 배치를 다시 받으면(이미 처리했으면) 아무것도 하지 않는다.
// 일부 항목이 실패해도 나머지는 반영하며, 한 항목의 반영은 판매 조건 단위로 원자적이다.
func (p Pipeline) Process(ctx context.Context, adminID, sourceID int64, b Batch, now time.Time) (Result, error) {
	var res Result
	if b.Kind != "full" && b.Kind != "delta" {
		return res, core.Invalid("배치 종류는 full(전체 목록) 또는 delta(변경분)여야 합니다")
	}
	if len(b.Items) == 0 && b.Kind == "delta" {
		return res, core.Invalid("변경분 배치에 항목이 없습니다")
	}
	if len(b.Items) > MaxItemsPerBatch {
		return res, core.Invalid("한 배치는 %d 항목까지 처리합니다", MaxItemsPerBatch)
	}
	// 같은 원천의 배치는 한 번에 하나만 처리한다.
	lock, err := p.DB.BeginTxx(ctx, nil)
	if err != nil {
		return res, err
	}
	defer lock.Rollback()
	var locked int64
	if err := lock.GetContext(ctx, &locked, `SELECT id FROM feed_sources WHERE id = $1 FOR NO KEY UPDATE`, sourceID); err != nil {
		return res, core.ErrNotFound
	}
	src, err := loadSource(ctx, lock, sourceID)
	if err != nil {
		return res, err
	}
	if !src.Active {
		return res, core.Invalid("비활성 원천입니다")
	}

	key := batchKey(b)
	var prev struct {
		ID     int64  `db:"id"`
		Status string `db:"status"`
	}
	err = lock.GetContext(ctx, &prev, `SELECT id, status FROM feed_batches WHERE source_id = $1 AND idempotency_key = $2`, sourceID, key)
	switch {
	case err == nil && (prev.Status == "applied" || prev.Status == "partial"):
		res.BatchID, res.Status, res.Duplicate = prev.ID, prev.Status, true
		res.Note = "이미 처리한 배치입니다(내용 변경 없음)"
		return res, nil
	case err == nil: // 실패했던 배치는 다시 처리한다
		if _, err := p.DB.ExecContext(ctx, `DELETE FROM feed_batches WHERE id = $1`, prev.ID); err != nil {
			return res, err
		}
	case !errors.Is(err, sql.ErrNoRows):
		return res, err
	}
	if err := p.DB.GetContext(ctx, &res.BatchID, `INSERT INTO feed_batches (source_id, kind, complete, expected_count, idempotency_key, received_at) VALUES ($1,$2,$3,$4,$5,$6) RETURNING id`,
		sourceID, b.Kind, b.Complete, b.ExpectedCount, key, now); err != nil {
		return res, err
	}
	fail := func(msg string) (Result, error) {
		res.Status, res.Note = "failed", msg
		p.finish(ctx, res, msg, now)
		return res, nil
	}

	// 원천 권한 확인: 저장이 금지되었거나 철회된 원천의 데이터는 반영하지 않는다.
	lic, err := offer.GetLicense(ctx, p.DB, src.LicenseID)
	if err != nil {
		return fail("데이터 원천을 찾을 수 없습니다")
	}
	if err := lic.CheckStore(); err != nil {
		return fail(err.Error())
	}

	cat := &catCache{p: p, ctx: ctx, defs: map[string][]catalog.CategoryAttr{}}
	seen := map[string]bool{}
	total := len(b.Items)
	for i, it := range b.Items {
		k := it.ListingID + "\x00" + it.OptionID
		var itemID int64
		raw, _ := json.Marshal(it)
		op := it.Op
		if op == "" {
			op = "upsert"
		}
		if err := p.DB.GetContext(ctx, &itemID, `INSERT INTO feed_items (batch_id, listing_id, option_id, op, raw) VALUES ($1,$2,$3,$4,$5) RETURNING id`,
			res.BatchID, it.ListingID, it.OptionID, safeOp(op), raw); err != nil {
			return fail(fmt.Sprintf("항목 저장 실패: %v", err))
		}
		st, msg, offerID, variantID, score, reason, cands := StatusInvalid, "", int64(0), int64(0), 0, "", []Cand(nil)
		switch {
		case strings.TrimSpace(it.ListingID) == "":
			msg = "listing_id 가 필요합니다"
		case op != "upsert" && op != "delete":
			msg = "op 는 upsert 또는 delete 여야 합니다"
		case seen[k]:
			msg = "같은 배치에 같은 게시물·옵션이 중복되었습니다"
		default:
			seen[k] = true
			st, msg, offerID, variantID, score, reason, cands = p.item(ctx, adminID, src, b, it, op, res.BatchID, cat, now)
		}
		cj, _ := json.Marshal(cands)
		if cands == nil {
			cj = []byte("[]")
		}
		if _, err := p.DB.ExecContext(ctx, `UPDATE feed_items SET status=$2, error=$3, offer_id=$4, variant_id=$5, match_score=$6, match_reason=$7, candidates=$8 WHERE id=$1`,
			itemID, st, msg, nullIf(offerID), nullIf(variantID), score, reason, cj); err != nil {
			return fail(fmt.Sprintf("항목 결과 저장 실패: %v", err))
		}
		switch st {
		case StatusApplied:
			res.Applied++
		case StatusUnchanged:
			res.Unchanged++
		case StatusStale:
			res.Stale++
		case StatusInvalid:
			res.Invalid++
		case StatusNeedsReview:
			res.Review++
		case StatusRejected:
			res.Rejected++
		case StatusEnded:
			res.Ended++
		}
		_ = i
	}

	// 전체 목록 처리: 이번 배치에 없는 판매 조건을 판매 종료로 처리한다. 불완전하거나 이상한 목록은 처리하지 않는다.
	note := ""
	skipped := false // 불완전하거나 이상한 목록이라 판매 종료 처리를 건너뛰었는가
	if b.Kind == "full" {
		switch {
		case !b.Complete:
			note, skipped = "전체 목록이 끝까지 수신되었다고 표시되지 않아 판매 종료 처리를 하지 않았습니다", true
		case b.ExpectedCount != nil && *b.ExpectedCount != total:
			note, skipped = fmt.Sprintf("예상 항목 수(%d)와 수신 항목 수(%d)가 달라 판매 종료 처리를 하지 않았습니다", *b.ExpectedCount, total), true
		case total == 0:
			note, skipped = "빈 목록은 판매 종료로 처리하지 않습니다", true
		case float64(res.Invalid) > maxInvalidRatio*float64(total):
			note, skipped = "검증에 실패한 항목이 많아 불완전한 목록으로 보고 판매 종료 처리를 하지 않았습니다", true
		default:
			n, msg, anomaly, err := p.endMissing(ctx, adminID, src, res.BatchID, now)
			if err != nil {
				return fail(fmt.Sprintf("판매 종료 처리 실패: %v", err))
			}
			res.Ended += n
			note, skipped = msg, anomaly
		}
	}
	res.Note = note
	res.Status = "applied"
	if res.Invalid > 0 || res.Review > 0 || res.Rejected > 0 || skipped {
		res.Status = "partial"
	}
	p.finish(ctx, res, note, now)
	if err := core.Audit(ctx, p.DB, adminID, "feed.batch", "feed_batch", res.BatchID, nil, res); err != nil {
		return res, err
	}
	return res, lock.Commit()
}

func safeOp(op string) string {
	if op == "delete" {
		return "delete"
	}
	return "upsert"
}

func nullIf(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

func (p Pipeline) finish(ctx context.Context, res Result, errMsg string, now time.Time) {
	stats, _ := json.Marshal(res)
	p.DB.ExecContext(ctx, `UPDATE feed_batches SET status=$2, error=$3, stats=$4, finished_at=$5 WHERE id=$1`, res.BatchID, res.Status, errMsg, stats, now)
}

// catCache 는 상품군별 속성 정의를 한 번만 읽는다.
type catCache struct {
	p    Pipeline
	ctx  context.Context
	defs map[string][]catalog.CategoryAttr
	cats map[string]catalog.Category
}

func (c *catCache) get(slug string) (catalog.Category, []catalog.CategoryAttr, error) {
	cat, err := catalog.CategoryBySlug(c.ctx, c.p.DB, slug)
	if err != nil || !cat.Active {
		return cat, nil, core.Invalid("상품군을 찾을 수 없습니다: %q", slug)
	}
	if d, ok := c.defs[slug]; ok {
		return cat, d, nil
	}
	d, err := catalog.CategoryAttrs(c.ctx, c.p.DB, cat.ID)
	if err != nil {
		return cat, nil, err
	}
	c.defs[slug] = d
	return cat, d, nil
}

// canonAttrs 는 항목의 속성을 표준 문자열 맵으로 만든다(매칭 비교용). 정의되지 않은 속성은 오류다.
func canonAttrs(units *unit.Registry, defs []catalog.CategoryAttr, in map[string]catalog.RawValue) (map[string]string, error) {
	byCode := map[string]catalog.CategoryAttr{}
	for _, d := range defs {
		byCode[d.Code] = d
	}
	out := map[string]string{}
	for code, raw := range in {
		d, ok := byCode[code]
		if !ok {
			return nil, core.Invalid("이 상품군에 없는 속성입니다: %s", code)
		}
		v, err := d.AttrDef.Parse(units, raw)
		if err != nil {
			return nil, core.Invalid("%v", err)
		}
		out[code] = canonValue(v)
	}
	return out, nil
}

func canonValue(v catalog.Value) string {
	switch {
	case v.Int != nil:
		return fmt.Sprintf("%d", *v.Int)
	case v.Str != nil:
		return *v.Str
	case v.Bool != nil:
		return fmt.Sprintf("%t", *v.Bool)
	case v.Date != nil:
		return v.Date.Format("2006-01-02")
	}
	return ""
}

// loadCandidates 는 상품군의 기존 규격을 매칭 후보로 읽는다.
func (p Pipeline) loadCandidates(ctx context.Context, categoryID int64) ([]Product, error) {
	var rows []struct {
		ID      int64  `db:"id"`
		Product string `db:"product"`
		Label   string `db:"label"`
		Brand   string `db:"brand"`
	}
	if err := p.DB.SelectContext(ctx, &rows, `SELECT v.id, pr.name AS product, v.label, pr.brand FROM variants v JOIN products pr ON pr.id = v.product_id
		WHERE pr.category_id = $1 AND v.active AND pr.active ORDER BY v.id`, categoryID); err != nil {
		return nil, err
	}
	ids := make([]int64, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	vals, err := catalog.VariantValues(ctx, p.DB, ids)
	if err != nil {
		return nil, err
	}
	out := make([]Product, 0, len(rows))
	for _, r := range rows {
		pr := Product{VariantID: r.ID, Product: r.Product, Label: r.Label, Brand: r.Brand, Attrs: map[string]string{}}
		for code, v := range vals[r.ID] {
			switch code {
			case "model_code":
				pr.Model = canonValue(v)
			case "gtin":
				pr.GTIN = canonValue(v)
			case "brand":
				if pr.Brand == "" {
					pr.Brand = canonValue(v)
				}
			default:
				pr.Attrs[code] = canonValue(v)
			}
		}
		out = append(out, pr)
	}
	return out, nil
}

// item 은 항목 하나를 처리한다. 반환: 상태, 메시지, 판매 조건 ID, 규격 ID, 매칭 점수, 매칭 이유, 후보.
func (p Pipeline) item(ctx context.Context, adminID int64, src Source, b Batch, it Item, op string, batchID int64, cat *catCache, now time.Time) (st, msg string, offerID, variantID int64, score int, reason string, cands []Cand) {
	invalid := func(err error) (string, string, int64, int64, int, string, []Cand) {
		return StatusInvalid, strings.TrimPrefix(err.Error(), "입력이 올바르지 않습니다: "), 0, 0, 0, "", nil
	}
	var rej int
	if err := p.DB.GetContext(ctx, &rej, `SELECT count(*) FROM feed_rejections WHERE source_id=$1 AND listing_id=$2 AND option_id=$3`, src.ID, it.ListingID, it.OptionID); err == nil && rej > 0 && op == "upsert" {
		return StatusRejected, "운영자가 거부한 항목입니다", 0, 0, 0, "", nil
	}
	var linked int64
	err := p.DB.GetContext(ctx, &linked, `SELECT offer_id FROM offer_feed_links WHERE source_id=$1 AND listing_id=$2 AND option_id=$3`, src.ID, it.ListingID, it.OptionID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return invalid(err)
	}
	hasLink := err == nil
	observed := now
	if it.ObservedAt != nil {
		observed = *it.ObservedAt
	}

	if op == "delete" {
		if !hasLink {
			return StatusUnchanged, "연결된 판매 조건이 없어 무시했습니다", 0, 0, 0, "", nil
		}
		if err := p.endOffer(ctx, adminID, linked, "피드에서 판매 종료(delete)", now); err != nil {
			return invalid(err)
		}
		return StatusEnded, "", linked, 0, 0, "", nil
	}
	// 공통 검증
	if it.Price <= 0 {
		return invalid(core.Invalid("price 는 1원 이상이어야 합니다"))
	}
	if it.Stock != nil && *it.Stock < 0 {
		return invalid(core.Invalid("stock 은 음수일 수 없습니다"))
	}
	if !offer.HostAllowed(it.URL, src.Domain) {
		return invalid(core.Invalid("url 은 판매처 도메인(%s)의 https 주소여야 합니다", src.Domain))
	}
	for k, v := range it.Costs {
		if v != nil && *v < 0 {
			return invalid(core.Invalid("비용 %s 은 음수일 수 없습니다", k))
		}
	}
	policy := it.ShippingPolicyID
	if policy == nil {
		policy = src.policy()
	}

	if hasLink {
		st, msg, err := p.updateExisting(ctx, adminID, src, linked, it, policy, observed, batchID, now)
		if err != nil {
			return invalid(err)
		}
		return st, msg, linked, 0, 0, "", nil
	}

	// 새 판매 조건: 상품·규격 매칭
	category, defs, err := cat.get(it.Category)
	if err != nil {
		return invalid(err)
	}
	attrs, err := canonAttrs(p.Units, defs, it.Attrs)
	if err != nil {
		return invalid(err)
	}
	cs, err := p.loadCandidates(ctx, category.ID)
	if err != nil {
		return invalid(err)
	}
	m := MatchItem(Query{Brand: it.Brand, Model: it.Model, GTIN: it.GTIN, Name: it.ProductName, Label: it.VariantLabel, Attrs: attrs}, cs)
	switch {
	case m.Decision == DecisionAuto:
		var pv struct {
			Product string `db:"product"`
			Label   string `db:"label"`
		}
		if err := p.DB.GetContext(ctx, &pv, `SELECT pr.name AS product, v.label FROM variants v JOIN products pr ON pr.id = v.product_id WHERE v.id = $1`, m.VariantID); err != nil {
			return invalid(err)
		}
		id, err := p.register(ctx, adminID, src, it, category.Slug, pv.Product, pv.Label, nil, policy, batchID, now)
		if err != nil {
			return invalid(err)
		}
		return StatusApplied, "", id, m.VariantID, m.Score, m.Reason, m.Candidates
	case m.Decision == DecisionNew && src.AutoCreate:
		name := strings.TrimSpace(it.ProductName)
		label := strings.TrimSpace(it.VariantLabel)
		if name == "" || label == "" {
			return invalid(core.Invalid("자동 등록에는 product_name 과 variant_label 이 필요합니다"))
		}
		id, err := p.register(ctx, adminID, src, it, category.Slug, name, label, p.attrsWithIdentity(defs, it), policy, batchID, now)
		if err != nil {
			return invalid(err)
		}
		return StatusApplied, "", id, 0, 0, "자동 등록(일치하는 상품 없음)", nil
	default:
		return StatusNeedsReview, "", 0, 0, m.Score, m.Reason, m.Candidates
	}
}

// attrsWithIdentity 는 항목의 속성에 제조사·모델명·GTIN 을 (상품군에 연결된 속성만) 더한다.
func (p Pipeline) attrsWithIdentity(defs []catalog.CategoryAttr, it Item) map[string]catalog.RawValue {
	out := map[string]catalog.RawValue{}
	for k, v := range it.Attrs {
		out[k] = v
	}
	linked := map[string]bool{}
	for _, d := range defs {
		linked[d.Code] = true
	}
	for code, val := range map[string]string{"brand": it.Brand, "model_code": it.Model, "gtin": it.GTIN} {
		if val != "" && linked[code] {
			if _, ok := out[code]; !ok {
				out[code] = catalog.RawValue{Value: val}
			}
		}
	}
	return out
}

// register 는 판매 조건을 등록하고 피드 연결을 만든다.
func (p Pipeline) register(ctx context.Context, adminID int64, src Source, it Item, category, product, label string, attrs map[string]catalog.RawValue, policy *int64, batchID int64, now time.Time) (int64, error) {
	var costs []offer.CostInput
	for kind, amt := range it.Costs {
		costs = append(costs, offer.CostInput{Kind: kind, Amount: amt, Required: kind == "option"})
	}
	tx, err := p.DB.BeginTxx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	id, err := p.Reg.RegisterTx(ctx, tx, adminID, offer.NewOffer{
		CategorySlug: category, ProductName: product, VariantLabel: label, Attrs: attrs,
		SellerID: src.SellerID, SourceLicenseID: src.LicenseID, ShippingPolicyID: policy,
		ExternalListingID: it.ListingID, ExternalOptionID: it.OptionID, URL: it.URL, Price: it.Price, Stock: it.Stock, Costs: costs,
	}, now)
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO offer_feed_links (offer_id, source_id, listing_id, option_id, last_seen_batch_id, last_seen_at) VALUES ($1,$2,$3,$4,$5,$6)`,
		id, src.ID, it.ListingID, it.OptionID, batchID, now); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

func sameInt(a, b *int64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// updateExisting 은 연결된 판매 조건을 피드 값에 맞춘다(재판매·가격·재고·비용·링크 변경 포함).
func (p Pipeline) updateExisting(ctx context.Context, adminID int64, src Source, offerID int64, it Item, policy *int64, observed time.Time, batchID int64, now time.Time) (string, string, error) {
	st, err := offer.GetState(ctx, p.DB, offerID)
	if err != nil {
		return "", "", err
	}
	touch := func() error {
		_, err := p.DB.ExecContext(ctx, `UPDATE offer_feed_links SET last_seen_batch_id=$2, last_seen_at=$3 WHERE offer_id=$1`, offerID, batchID, now)
		return err
	}
	var endedByFeed bool
	if err := p.DB.GetContext(ctx, &endedByFeed, `SELECT ended_by_feed FROM offer_feed_links WHERE offer_id=$1`, offerID); err != nil {
		return "", "", err
	}
	// 더 오래된 관측은 이미 반영한 값을 덮지 않는다(순서가 뒤바뀐 변경분).
	if observed.Before(st.VerifiedAt) {
		return StatusStale, "이미 더 최근에 확인한 값이 있어 무시했습니다", touch()
	}
	// 운영자가 직접 중지한 판매 조건은 피드가 되살리지 않는다.
	if st.Status == "suspended" && !endedByFeed {
		return StatusUnchanged, "운영자가 중지한 판매 조건이라 변경하지 않았습니다", touch()
	}
	var ch offer.Change
	changed := false
	if it.Price != st.Price {
		ch.Price = &it.Price
		changed = true
	}
	if !sameInt(it.Stock, st.Stock) {
		ch.Stock = offer.Opt{Set: true, Val: it.Stock}
		changed = true
	}
	wantStatus := "active"
	if it.Stock != nil && *it.Stock == 0 {
		wantStatus = "sold_out"
	}
	if st.Status != wantStatus {
		ch.Status = &wantStatus
		changed = true
	}
	for kind, amt := range it.Costs {
		if cur, ok := st.Costs[kind]; !ok || !sameInt(cur, amt) {
			if ch.Costs == nil {
				ch.Costs = map[string]offer.Opt{}
			}
			ch.Costs[kind] = offer.Opt{Set: true, Val: amt}
			changed = true
		}
	}
	reconfirm := observed.Sub(st.VerifiedAt) >= time.Minute
	if changed || reconfirm {
		ch.Note = fmt.Sprintf("피드 %s 배치 %d", src.Name, batchID)
		if err := offer.Verify(ctx, p.DB, adminID, offerID, ch, observed); err != nil {
			return "", "", err
		}
	}
	var newURL *string
	if it.URL != st.URL {
		newURL = &it.URL
	}
	var newPolicy *int64
	if policy != nil && !sameInt(policy, st.PolicyID) {
		newPolicy = policy
	}
	if newURL != nil || newPolicy != nil {
		if err := offer.UpdateLinks(ctx, p.DB, adminID, offerID, newURL, newPolicy, now); err != nil {
			return "", "", err
		}
		changed = true
	}
	if _, err := p.DB.ExecContext(ctx, `UPDATE offer_feed_links SET last_seen_batch_id=$2, last_seen_at=$3, ended_by_feed=false WHERE offer_id=$1`, offerID, batchID, now); err != nil {
		return "", "", err
	}
	if changed {
		return StatusApplied, "", nil
	}
	return StatusUnchanged, "", nil
}

// endOffer 는 피드의 판매 종료를 반영한다: 기록은 남기고 판매 중지 상태로 바꾼다(삭제하지 않는다).
func (p Pipeline) endOffer(ctx context.Context, adminID, offerID int64, note string, now time.Time) error {
	st, err := offer.GetState(ctx, p.DB, offerID)
	if err != nil {
		return err
	}
	if st.Status != "suspended" {
		susp := "suspended"
		if err := offer.Verify(ctx, p.DB, adminID, offerID, offer.Change{Status: &susp, Note: note}, now); err != nil {
			return err
		}
	}
	_, err = p.DB.ExecContext(ctx, `UPDATE offer_feed_links SET ended_by_feed = true WHERE offer_id = $1`, offerID)
	return err
}

// endMissing 은 전체 목록에 없는 판매 조건을 판매 종료 처리한다. 한 번에 너무 많이 사라지면 처리하지 않는다.
func (p Pipeline) endMissing(ctx context.Context, adminID int64, src Source, batchID int64, now time.Time) (ended int, msg string, anomaly bool, err error) {
	var missing []int64
	if err := p.DB.SelectContext(ctx, &missing, `SELECT l.offer_id FROM offer_feed_links l JOIN offers o ON o.id = l.offer_id
		WHERE l.source_id = $1 AND l.last_seen_batch_id IS DISTINCT FROM $2 AND NOT l.ended_by_feed AND o.status <> 'suspended'`, src.ID, batchID); err != nil {
		return 0, "", false, err
	}
	var linked int
	if err := p.DB.GetContext(ctx, &linked, `SELECT count(*) FROM offer_feed_links l JOIN offers o ON o.id = l.offer_id WHERE l.source_id = $1 AND o.status <> 'suspended'`, src.ID); err != nil {
		return 0, "", false, err
	}
	if len(missing) == 0 {
		return 0, "", false, nil
	}
	if linked > 0 && float64(len(missing)) > maxEndedRatio*float64(linked) {
		return 0, fmt.Sprintf("연결된 판매 조건 %d개 중 %d개가 한 번에 사라져 데이터 이상으로 보고 판매 종료 처리를 하지 않았습니다(운영자 확인 필요)", linked, len(missing)), true, nil
	}
	n := 0
	for _, id := range missing {
		if err := p.endOffer(ctx, adminID, id, "피드 전체 목록에서 제외", now); err != nil {
			return n, "", false, err
		}
		n++
	}
	return n, fmt.Sprintf("전체 목록에서 사라진 판매 조건 %d개를 판매 중지 처리했습니다", n), false, nil
}
