package growth

import (
	"context"
	"database/sql"
	"sort"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"

	"searchproxy/internal/core"
)

// RevenueEntryInput 은 광고 수익 등 정산 밖의 수익 입력이다.
type RevenueEntryInput struct {
	PeriodStart     time.Time `json:"period_start"`
	PeriodEnd       time.Time `json:"period_end"`
	Source          string    `json:"source"` // ad | other
	CategoryID      *int64    `json:"category_id"`
	ExperimentGroup string    `json:"experiment_group"`
	Amount          int64     `json:"amount"`
	Status          string    `json:"status"` // estimated | confirmed | canceled
	Note            string    `json:"note"`
}

// AddRevenueEntry 는 수익 항목을 기록한다. 취소(canceled) 항목은 금액을 양수로 입력하고 합계에서 제외한다.
func AddRevenueEntry(ctx context.Context, db *sqlx.DB, adminID int64, in RevenueEntryInput) (int64, error) {
	if in.Source != "ad" && in.Source != "other" {
		return 0, core.Invalid("수익 종류는 ad 또는 other 입니다")
	}
	if in.Status == "" {
		in.Status = "confirmed"
	}
	if in.Status != "estimated" && in.Status != "confirmed" && in.Status != "canceled" {
		return 0, core.Invalid("상태 값이 올바르지 않습니다")
	}
	if in.PeriodEnd.Before(in.PeriodStart) {
		return 0, core.Invalid("종료일은 시작일 이후여야 합니다")
	}
	if in.Amount < 0 {
		return 0, core.Invalid("금액은 음수일 수 없습니다")
	}
	if in.ExperimentGroup != "" && in.ExperimentGroup != GroupNone && in.ExperimentGroup != GroupBanner {
		return 0, core.Invalid("실험 그룹이 올바르지 않습니다")
	}
	var grp any
	if in.ExperimentGroup != "" {
		grp = in.ExperimentGroup
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var id int64
	if err := tx.GetContext(ctx, &id, `INSERT INTO revenue_reports (period_start, period_end, source, category_id, experiment_group, amount, status, note, created_by) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id`,
		in.PeriodStart, in.PeriodEnd, in.Source, in.CategoryID, grp, in.Amount, in.Status, in.Note, nullID(adminID)); err != nil {
		return 0, core.Invalid("수익 항목을 저장할 수 없습니다(상품군을 확인하세요)")
	}
	if err := core.Audit(ctx, tx, adminID, "revenue.add", "revenue_report", id, nil, in); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// CategoryRevenue 는 상품군별 수익·방문·비용 집계다.
type CategoryRevenue struct {
	Slug, Name      string
	Sessions        int // 비교 페이지를 본 사람 방문(세션) 수
	AdWon           int64
	AffApprovedWon  int64
	AffPendingWon   int64
	AffCanceledWon  int64
	Orders          int // 승인 주문 수
	RevenueWon      int64
	RevenuePerVisit float64
	MaintenanceWon  int64 // 재확인 작업 시간 × 시간당 비용
	ProfitWon       int64 // 수익 − 유지 비용
}

// RevenueSummary 는 기간별 수익 요약이다.
type RevenueSummary struct {
	From, To          time.Time
	Categories        []CategoryRevenue
	Total             CategoryRevenue
	ServerWon         int64 // 기간 내 서버·데이터 고정비(주 단위 설정 × 주 수)
	NetProfitWon      int64
	UnclassifiedAdWon int64
}

// Revenue 는 [from, to) 기간의 수익을 상품군별로 집계한다.
// 제휴 수익은 승인 수수료만 수익으로 보고, 취소는 따로 표시하며, 대기 중인 수수료는 수익에 넣지 않는다.
func Revenue(ctx context.Context, db *sqlx.DB, from, to time.Time, hourlyCostWon, serverWeeklyWon int64) (RevenueSummary, error) {
	sum := RevenueSummary{From: from, To: to}
	cats := map[string]*CategoryRevenue{}
	get := func(slug, name string) *CategoryRevenue {
		if cats[slug] == nil {
			cats[slug] = &CategoryRevenue{Slug: slug, Name: name}
		}
		return cats[slug]
	}
	var cs []struct {
		Slug string `db:"slug"`
		Name string `db:"name"`
	}
	if err := db.SelectContext(ctx, &cs, `SELECT slug, name FROM categories ORDER BY id`); err != nil {
		return sum, err
	}
	for _, c := range cs {
		get(c.Slug, c.Name)
	}
	// 방문
	var vs []struct {
		Slug string `db:"slug"`
		N    int    `db:"n"`
	}
	if err := db.SelectContext(ctx, &vs, `SELECT split_part(pv.page_path,'/',1) AS slug, count(DISTINCT pv.session_id) AS n FROM page_views pv JOIN visit_sessions s ON s.id = pv.session_id
		WHERE pv.page_kind = 'compare' AND s.kind = 'human' AND pv.created_at >= $1 AND pv.created_at < $2 GROUP BY 1`, from, to); err != nil {
		return sum, err
	}
	for _, v := range vs {
		if c := cats[v.Slug]; c != nil {
			c.Sessions = v.N
		}
	}
	// 제휴
	var cv []struct {
		Slug   sql.NullString `db:"slug"`
		Status string         `db:"status"`
		Comm   int64          `db:"comm"`
		N      int            `db:"n"`
	}
	if err := db.SelectContext(ctx, &cv, `SELECT c.slug, v.status, coalesce(sum(v.commission),0) AS comm, count(*) AS n FROM affiliate_conversions v
		LEFT JOIN offers o ON o.id = v.offer_id LEFT JOIN variants va ON va.id = o.variant_id LEFT JOIN products p ON p.id = va.product_id LEFT JOIN categories c ON c.id = p.category_id
		WHERE v.ordered_at >= $1 AND v.ordered_at < $2 GROUP BY 1, 2`, from, to); err != nil {
		return sum, err
	}
	for _, x := range cv {
		c := get("(unclassified)", "분류 안 됨")
		if x.Slug.Valid {
			c = cats[x.Slug.String]
		}
		switch x.Status {
		case "approved":
			c.AffApprovedWon += x.Comm
			c.Orders += x.N
		case "pending":
			c.AffPendingWon += x.Comm
		case "canceled":
			c.AffCanceledWon += x.Comm
		}
	}
	// 광고·기타
	var ads []struct {
		Slug sql.NullString `db:"slug"`
		Amt  int64          `db:"amt"`
	}
	if err := db.SelectContext(ctx, &ads, `SELECT c.slug, coalesce(sum(r.amount),0) AS amt FROM revenue_reports r LEFT JOIN categories c ON c.id = r.category_id
		WHERE r.status = 'confirmed' AND r.period_end >= $1::date AND r.period_start < $2::date GROUP BY 1`, from, to); err != nil {
		return sum, err
	}
	for _, a := range ads {
		if a.Slug.Valid {
			cats[a.Slug.String].AdWon += a.Amt
		} else {
			sum.UnclassifiedAdWon += a.Amt
			get("(unclassified)", "분류 안 됨").AdWon += a.Amt
		}
	}
	// 유지 비용
	var ms []struct {
		Slug string `db:"slug"`
		Secs int64  `db:"secs"`
	}
	if err := db.SelectContext(ctx, &ms, `SELECT c.slug, coalesce(sum(rl.seconds),0) AS secs FROM reverify_log rl JOIN offers o ON o.id = rl.offer_id
		JOIN variants v ON v.id = o.variant_id JOIN products p ON p.id = v.product_id JOIN categories c ON c.id = p.category_id
		WHERE rl.created_at >= $1 AND rl.created_at < $2 GROUP BY 1`, from, to); err != nil {
		return sum, err
	}
	for _, m := range ms {
		cats[m.Slug].MaintenanceWon = m.Secs * hourlyCostWon / 3600
	}
	slugs := make([]string, 0, len(cats))
	for k := range cats {
		slugs = append(slugs, k)
	}
	sort.Strings(slugs)
	for _, k := range slugs {
		c := cats[k]
		c.RevenueWon = c.AdWon + c.AffApprovedWon
		if c.Sessions > 0 {
			c.RevenuePerVisit = float64(c.RevenueWon) / float64(c.Sessions)
		}
		c.ProfitWon = c.RevenueWon - c.MaintenanceWon
		sum.Categories = append(sum.Categories, *c)
		t := &sum.Total
		t.Sessions += c.Sessions
		t.AdWon += c.AdWon
		t.AffApprovedWon += c.AffApprovedWon
		t.AffPendingWon += c.AffPendingWon
		t.AffCanceledWon += c.AffCanceledWon
		t.Orders += c.Orders
		t.RevenueWon += c.RevenueWon
		t.MaintenanceWon += c.MaintenanceWon
	}
	if sum.Total.Sessions > 0 {
		sum.Total.RevenuePerVisit = float64(sum.Total.RevenueWon) / float64(sum.Total.Sessions)
	}
	sum.Total.Slug, sum.Total.Name = "total", "전체"
	weeks := to.Sub(from).Hours() / (24 * 7)
	sum.ServerWon = int64(float64(serverWeeklyWon) * weeks)
	sum.Total.ProfitWon = sum.Total.RevenueWon - sum.Total.MaintenanceWon
	sum.NetProfitWon = sum.Total.ProfitWon - sum.ServerWon
	_ = strings.TrimSpace
	return sum, nil
}
