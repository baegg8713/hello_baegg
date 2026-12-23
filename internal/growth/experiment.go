package growth

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"

	"searchproxy/internal/core"
)

// 실험 그룹. none: 광고 없음, banner: 순위표 아래 배너 1개.
const (
	GroupNone   = "none"
	GroupBanner = "banner"
)

// Experiment 는 광고 유무 실험이다.
type Experiment struct {
	ID          int64          `db:"id"`
	Name        string         `db:"name"`
	Status      string         `db:"status"`
	StartsAt    time.Time      `db:"starts_at"`
	EndsAt      sql.NullTime   `db:"ends_at"`
	CategoryIDs pq.Int64Array  `db:"category_ids"`
	PagePaths   pq.StringArray `db:"page_paths"`
	MinSample   int            `db:"min_sample"`
}

// ExperimentInput 은 실험 등록 입력이다.
type ExperimentInput struct {
	Name        string     `json:"name"`
	StartsAt    time.Time  `json:"starts_at"`
	EndsAt      *time.Time `json:"ends_at"`
	CategoryIDs []int64    `json:"category_ids"`
	PagePaths   []string   `json:"page_paths"`
	MinSample   int        `json:"min_sample"`
}

const expCols = `id, name, status, starts_at, ends_at, category_ids, page_paths, min_sample`

// ListExperiments 는 실험 목록이다.
func ListExperiments(ctx context.Context, q sqlx.QueryerContext) ([]Experiment, error) {
	var es []Experiment
	err := sqlx.SelectContext(ctx, q, &es, `SELECT `+expCols+` FROM experiments ORDER BY id DESC`)
	return es, err
}

// GetExperiment 는 실험 하나를 읽는다.
func GetExperiment(ctx context.Context, q sqlx.QueryerContext, id int64) (Experiment, error) {
	var e Experiment
	err := sqlx.GetContext(ctx, q, &e, `SELECT `+expCols+` FROM experiments WHERE id = $1`, id)
	if errors.Is(err, sql.ErrNoRows) {
		return e, core.ErrNotFound
	}
	return e, err
}

// CreateExperiment 는 초안 실험을 만든다.
func CreateExperiment(ctx context.Context, db *sqlx.DB, adminID int64, in ExperimentInput) (int64, error) {
	if strings.TrimSpace(in.Name) == "" {
		return 0, core.Invalid("실험 이름이 필요합니다")
	}
	if in.EndsAt != nil && !in.EndsAt.After(in.StartsAt) {
		return 0, core.Invalid("종료 시각은 시작 시각보다 늦어야 합니다")
	}
	if in.MinSample == 0 {
		in.MinSample = 100
	}
	if in.MinSample < 1 {
		return 0, core.Invalid("그룹별 최소 표본은 1 이상이어야 합니다")
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var id int64
	if err := tx.GetContext(ctx, &id, `INSERT INTO experiments (name, starts_at, ends_at, category_ids, page_paths, min_sample, created_by) VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id`,
		strings.TrimSpace(in.Name), in.StartsAt, in.EndsAt, pq.Array(nonNilInts(in.CategoryIDs)), nonNilStrings(in.PagePaths), in.MinSample, nullID(adminID)); err != nil {
		if isUnique(err) {
			return 0, core.Conflict("같은 이름의 실험이 이미 있습니다")
		}
		return 0, err
	}
	if err := core.Audit(ctx, tx, adminID, "experiment.create", "experiment", id, nil, in); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

func nonNilInts(v []int64) []int64 {
	if v == nil {
		return []int64{}
	}
	return v
}

func overlaps(a, b Experiment) bool {
	// 상품군과 질문 범위가 겹치는지(빈 목록은 전체)
	catOverlap := len(a.CategoryIDs) == 0 || len(b.CategoryIDs) == 0
	for _, x := range a.CategoryIDs {
		for _, y := range b.CategoryIDs {
			catOverlap = catOverlap || x == y
		}
	}
	pageOverlap := len(a.PagePaths) == 0 || len(b.PagePaths) == 0
	for _, x := range a.PagePaths {
		for _, y := range b.PagePaths {
			pageOverlap = pageOverlap || x == y
		}
	}
	return catOverlap && pageOverlap
}

// StartExperiment 는 실험을 시작한다. 같은 범위에서 동시에 두 실험을 돌리면 그룹이 섞이므로 겹치는 실행 중 실험이 있으면 막는다.
// adsActive 가 false(광고 서비스 승인 전)면 시작할 수 없다.
func StartExperiment(ctx context.Context, db *sqlx.DB, adminID, id int64, adsActive bool) error {
	if !adsActive {
		return core.Invalid("광고 서비스 승인 전에는 광고 실험을 시작할 수 없습니다(ADS_ACTIVE=1 필요)")
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	e, err := GetExperiment(ctx, tx, id)
	if err != nil {
		return err
	}
	if e.Status == "running" {
		return nil
	}
	var running []Experiment
	if err := tx.SelectContext(ctx, &running, `SELECT `+expCols+` FROM experiments WHERE status = 'running' AND id <> $1 FOR UPDATE`, id); err != nil {
		return err
	}
	for _, r := range running {
		if overlaps(e, r) {
			return core.Conflict("범위가 겹치는 실행 중 실험(%s)이 있습니다", r.Name)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE experiments SET status = 'running' WHERE id = $1`, id); err != nil {
		return err
	}
	if err := core.Audit(ctx, tx, adminID, "experiment.start", "experiment", id, map[string]string{"status": e.Status}, map[string]string{"status": "running"}); err != nil {
		return err
	}
	return tx.Commit()
}

// StopExperiment 는 실험을 중지한다(배정과 기록은 남는다).
func StopExperiment(ctx context.Context, db *sqlx.DB, adminID, id int64) error {
	res, err := db.ExecContext(ctx, `UPDATE experiments SET status = 'stopped' WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return core.ErrNotFound
	}
	return core.Audit(ctx, db, adminID, "experiment.stop", "experiment", id, nil, map[string]string{"status": "stopped"})
}

// ActiveFor 는 이 질문에 적용되는 실행 중 실험을 찾는다.
func ActiveFor(ctx context.Context, q sqlx.QueryerContext, categoryID int64, pagePath string, now time.Time) (*Experiment, error) {
	var e Experiment
	err := sqlx.GetContext(ctx, q, &e, `SELECT `+expCols+` FROM experiments
		WHERE status = 'running' AND starts_at <= $1 AND (ends_at IS NULL OR ends_at > $1)
		  AND (cardinality(category_ids) = 0 OR $2 = ANY(category_ids)) AND (cardinality(page_paths) = 0 OR $3 = ANY(page_paths))
		ORDER BY id LIMIT 1`, now, categoryID, pagePath)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

// hashGroup 은 방문자와 실험으로 정해지는 그룹이다(같은 입력이면 항상 같은 결과).
func hashGroup(expID int64, visitorID string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d:%s", expID, visitorID)))
	if sum[0]&1 == 0 {
		return GroupNone
	}
	return GroupBanner
}

// Assign 은 방문자의 그룹을 정하고 저장한다. 이미 배정되었으면 그 그룹을 그대로 돌려줘 실험 기간 동안 그룹이 바뀌지 않는다.
func Assign(ctx context.Context, db *sqlx.DB, expID int64, visitorID string, now time.Time) (string, error) {
	g := hashGroup(expID, visitorID)
	if _, err := db.ExecContext(ctx, `INSERT INTO experiment_assignments (experiment_id, visitor_id, group_name, assigned_at) VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING`, expID, visitorID, g, now); err != nil {
		return "", err
	}
	var stored string
	if err := db.GetContext(ctx, &stored, `SELECT group_name FROM experiment_assignments WHERE experiment_id = $1 AND visitor_id = $2`, expID, visitorID); err != nil {
		return "", err
	}
	return stored, nil
}

// AssignedGroup 은 이미 배정된 그룹을 읽는다(없으면 빈 문자열).
func AssignedGroup(ctx context.Context, q sqlx.QueryerContext, expID int64, visitorID string) string {
	var g string
	sqlx.GetContext(ctx, q, &g, `SELECT group_name FROM experiment_assignments WHERE experiment_id = $1 AND visitor_id = $2`, expID, visitorID)
	return g
}

// MarkExposure 는 실험 대상 페이지를 본 조회에 실험·그룹을 표시한다(그룹별 방문 수 집계용).
func (t *Tracker) MarkExposure(ctx context.Context, sessionID string, expID int64, group, path string) error {
	_, err := t.DB.ExecContext(ctx, `UPDATE page_views SET experiment_id = $2, experiment_group = $3
		WHERE id = (SELECT max(id) FROM page_views WHERE session_id = $1 AND path = $4)`, sessionID, expID, group, path)
	return err
}

// GroupStats 는 그룹별 집계다.
type GroupStats struct {
	Group             string
	Sessions          int
	Clickers          int // 판매처로 이동한 방문(세션) 수
	ClickRate         float64
	ApprovedOrders    int
	PendingOrders     int
	AffiliateWon      int64 // 승인 수수료 − (취소는 제외)
	AdWon             int64 // 확정 광고 수익
	RevenuePerSession float64
}

// ExperimentResult 는 실험 분석 결과다.
type ExperimentResult struct {
	Experiment         Experiment
	Groups             []GroupStats
	UnattributedOrders int   // 그룹을 알 수 없는 주문(클릭 식별자 없음)
	UnattributedAdWon  int64 // 그룹이 지정되지 않은 광고 수익
	Verdict            string
	Hold               bool
}

// AnalyzeExperiment 는 그룹별 방문·이동·주문·수익을 집계하고 판단을 내린다.
// 표본이 모자라거나, 정산이 끝나지 않았거나, 주문·수익을 그룹별로 구분할 수 없으면 판단을 보류한다.
func AnalyzeExperiment(ctx context.Context, db *sqlx.DB, id int64, now time.Time) (ExperimentResult, error) {
	var res ExperimentResult
	e, err := GetExperiment(ctx, db, id)
	if err != nil {
		return res, err
	}
	res.Experiment = e
	end := now
	if e.EndsAt.Valid && e.EndsAt.Time.Before(now) {
		end = e.EndsAt.Time
	}
	stats := map[string]*GroupStats{GroupNone: {Group: GroupNone}, GroupBanner: {Group: GroupBanner}}
	rows, err := db.QueryxContext(ctx, `SELECT pv.experiment_group, count(DISTINCT pv.session_id) FROM page_views pv JOIN visit_sessions s ON s.id = pv.session_id
		WHERE pv.experiment_id = $1 AND s.kind = 'human' AND pv.experiment_group IS NOT NULL GROUP BY 1`, id)
	if err != nil {
		return res, err
	}
	for rows.Next() {
		var g string
		var n int
		if err := rows.Scan(&g, &n); err != nil {
			rows.Close()
			return res, err
		}
		if st := stats[g]; st != nil {
			st.Sessions = n
		}
	}
	rows.Close()
	// 이동한 방문: 실험 그룹이 기록된 클릭의 세션 수
	rows, err = db.QueryxContext(ctx, `SELECT c.experiment_group, count(DISTINCT c.session_id) FROM outbound_clicks c
		WHERE c.experiment_group IS NOT NULL AND c.created_at >= $1 AND c.created_at <= $2 AND c.session_id IS NOT NULL
		  AND c.session_id IN (SELECT session_id FROM page_views WHERE experiment_id = $3) GROUP BY 1`, e.StartsAt, end, id)
	if err != nil {
		return res, err
	}
	for rows.Next() {
		var g string
		var n int
		if err := rows.Scan(&g, &n); err != nil {
			rows.Close()
			return res, err
		}
		if st := stats[g]; st != nil {
			st.Clickers = n
		}
	}
	rows.Close()
	// 주문: 클릭 식별자로 그룹에 연결한다. 연결할 수 없는 주문은 따로 센다.
	type conv struct {
		Group  sql.NullString `db:"g"`
		Status string         `db:"status"`
		N      int            `db:"n"`
		Comm   int64          `db:"comm"`
	}
	var convs []conv
	if err := db.SelectContext(ctx, &convs, `SELECT c.experiment_group AS g, v.status, count(*) AS n, coalesce(sum(v.commission),0) AS comm
		FROM affiliate_conversions v LEFT JOIN outbound_clicks c ON c.click_token = v.click_token
		LEFT JOIN offers o ON o.id = v.offer_id LEFT JOIN variants va ON va.id = o.variant_id LEFT JOIN products p ON p.id = va.product_id
		WHERE v.ordered_at >= $1 AND v.ordered_at <= $2 AND (cardinality($3::bigint[]) = 0 OR p.category_id IS NULL OR p.category_id = ANY($3::bigint[]))
		GROUP BY 1, 2`, e.StartsAt, end, pq.Array(nonNilInts(e.CategoryIDs))); err != nil {
		return res, err
	}
	pendingAny := false
	for _, c := range convs {
		if c.Status == "pending" {
			pendingAny = true
		}
		st := stats[c.Group.String]
		if !c.Group.Valid || st == nil {
			if c.Status != "canceled" {
				res.UnattributedOrders += c.N
			}
			continue
		}
		switch c.Status {
		case "approved":
			st.ApprovedOrders += c.N
			st.AffiliateWon += c.Comm
		case "pending":
			st.PendingOrders += c.N
		}
	}
	// 광고 수익: 그룹이 지정된 항목만 그룹에 더한다.
	type ad struct {
		Group sql.NullString `db:"experiment_group"`
		Amt   int64          `db:"amt"`
	}
	var ads []ad
	if err := db.SelectContext(ctx, &ads, `SELECT experiment_group, coalesce(sum(amount),0) AS amt FROM revenue_reports
		WHERE source = 'ad' AND status = 'confirmed' AND period_end >= $1::date AND period_start <= $2::date GROUP BY 1`, e.StartsAt, end); err != nil {
		return res, err
	}
	for _, a := range ads {
		if st := stats[a.Group.String]; a.Group.Valid && st != nil {
			st.AdWon += a.Amt
		} else if a.Amt != 0 {
			res.UnattributedAdWon += a.Amt
		}
	}
	for _, g := range []string{GroupNone, GroupBanner} {
		st := stats[g]
		if st.Sessions > 0 {
			st.ClickRate = float64(st.Clickers) / float64(st.Sessions)
			st.RevenuePerSession = float64(st.AffiliateWon+st.AdWon) / float64(st.Sessions)
		}
		res.Groups = append(res.Groups, *st)
	}
	a, b := res.Groups[0], res.Groups[1]
	switch {
	case a.Sessions < e.MinSample || b.Sessions < e.MinSample:
		res.Hold, res.Verdict = true, fmt.Sprintf("판단 보류: 표본 부족(그룹별 최소 %d 방문 필요, 현재 광고 없음 %d · 배너 %d)", e.MinSample, a.Sessions, b.Sessions)
	case res.UnattributedOrders > 0 || res.UnattributedAdWon != 0:
		res.Hold, res.Verdict = true, "판단 보류: 그룹별로 구분할 수 없는 주문 또는 광고 수익이 있습니다(클릭 식별자 없는 주문, 그룹이 지정되지 않은 광고 수익)"
	case pendingAny:
		res.Hold, res.Verdict = true, "판단 보류: 아직 승인·취소가 확정되지 않은 주문이 있습니다"
	case a.AffiliateWon+a.AdWon+b.AffiliateWon+b.AdWon == 0:
		res.Hold, res.Verdict = true, "판단 보류: 확정된 정산 수익이 없습니다"
	case a.RevenuePerSession == b.RevenuePerSession:
		res.Verdict = "차이 없음: 두 그룹의 방문당 수익이 같습니다"
	case b.RevenuePerSession > a.RevenuePerSession:
		res.Verdict = fmt.Sprintf("배너 그룹의 방문당 수익이 %.1f원 높습니다(수치 비교이며 통계 검정은 하지 않았습니다)", b.RevenuePerSession-a.RevenuePerSession)
	default:
		res.Verdict = fmt.Sprintf("광고 없음 그룹의 방문당 수익이 %.1f원 높습니다(수치 비교이며 통계 검정은 하지 않았습니다)", a.RevenuePerSession-b.RevenuePerSession)
	}
	return res, nil
}
