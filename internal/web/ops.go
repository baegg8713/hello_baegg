package web

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"time"

	"searchproxy/internal/core"
	"searchproxy/internal/offer"
	"searchproxy/internal/pages"
)

type alert struct {
	Level   string // warn | error
	Message string
}

// alerts 는 운영자 화면 상단에 보여 줄 경고를 계산한다.
func (s *Server) alerts(ctx context.Context) ([]alert, error) {
	now := s.now()
	var out []alert
	ps, err := pages.ListPages(ctx, s.DB, true)
	if err != nil {
		return nil, err
	}
	for _, p := range ps {
		in, err := pages.DefaultInput(p)
		if err != nil {
			continue
		}
		v, err := s.Engine.Evaluate(ctx, s.DB, p, in, now)
		if err != nil {
			continue
		}
		if v.Result.Eligible <= 1 {
			out = append(out, alert{"error", fmt.Sprintf("'%s' 의 유효 후보가 %d개입니다(1개 이하).", p.Question, v.Result.Eligible)})
		}
	}
	active, expired, err := offer.ExpiryStats(ctx, s.DB, now)
	if err != nil {
		return nil, err
	}
	if active > 0 {
		if rate := float64(expired) / float64(active); rate > s.Cfg.ExpiredAlertRate {
			out = append(out, alert{"warn", fmt.Sprintf("가격 확인 만료율이 %.0f%% 입니다(기준 %.0f%% 초과, 만료 %d / 판매 중 %d).", rate*100, s.Cfg.ExpiredAlertRate*100, expired, active)})
		}
	}
	var since sql.NullTime
	var hits int
	if err := s.DB.GetContext(ctx, &since, `SELECT min(created_at) FROM offers`); err != nil {
		return nil, err
	}
	if err := s.DB.GetContext(ctx, &hits, `SELECT count(*) FROM crawler_hits WHERE created_at > $1`, now.Add(-7*24*time.Hour)); err != nil {
		return nil, err
	}
	if since.Valid && now.Sub(since.Time) >= 7*24*time.Hour && hits == 0 {
		out = append(out, alert{"warn", "7일 연속 크롤러 방문이 0건입니다. robots.txt, CDN 설정, 검색 도구 제출을 확인하세요."})
	}
	var open int
	s.DB.GetContext(ctx, &open, `SELECT count(*) FROM price_reports WHERE status = 'open'`)
	if open > 0 {
		out = append(out, alert{"warn", fmt.Sprintf("처리하지 않은 가격 오류 신고가 %d건 있습니다.", open)})
	}
	return out, nil
}

type queueRow struct {
	offer.QueueRow
	Reason string
}

type reportRow struct {
	ID        int64     `db:"id"`
	OfferID   int64     `db:"offer_id"`
	Message   string    `db:"message"`
	CreatedAt time.Time `db:"created_at"`
	Product   string    `db:"product"`
	Seller    string    `db:"seller"`
}

type queueData struct {
	Rows    []queueRow
	Reports []reportRow
}

// adminQueue 는 재확인 대기열이다. 신고 건, 만료 건, 만료 임박 건 순서로 보여 준다.
func (s *Server) adminQueue(w http.ResponseWriter, r *http.Request) {
	now := s.now()
	var d queueData
	rows, err := offer.ReverifyQueue(r.Context(), s.DB, now, 2*time.Hour)
	if err == nil {
		err = s.DB.SelectContext(r.Context(), &d.Reports, `
SELECT r.id, r.offer_id, r.message, r.created_at, p.name AS product, s.name AS seller
FROM price_reports r JOIN offers o ON o.id = r.offer_id JOIN variants v ON v.id = o.variant_id
JOIN products p ON p.id = v.product_id JOIN sellers s ON s.id = o.seller_id
WHERE r.status = 'open' ORDER BY r.created_at`)
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	for _, x := range rows {
		qr := queueRow{QueueRow: x}
		switch x.Priority {
		case 1:
			qr.Reason = "신고"
		case 2:
			qr.Reason = "만료"
		case 3:
			qr.Reason = "만료 임박"
		}
		d.Rows = append(d.Rows, qr)
	}
	s.adminRender(w, r, http.StatusOK, "admin_queue.html", "재확인 대기열", d)
}

// adminResolveReport 는 신고를 처리 완료 또는 기각으로 닫고 소요 시간을 기록한다.
func (s *Server) adminResolveReport(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.errorPage(w, r, http.StatusNotFound, "신고가 없습니다")
		return
	}
	status := "resolved"
	if r.PostFormValue("action") == "dismiss" {
		status = "dismissed"
	}
	seconds, _ := strconv.Atoi(r.PostFormValue("seconds"))
	note := r.PostFormValue("resolution")
	if len([]rune(note)) > 500 {
		note = string([]rune(note)[:500])
	}
	now := s.now()
	admin := adminFrom(r)
	var offerID int64
	err = s.DB.GetContext(r.Context(), &offerID, `UPDATE price_reports SET status=$2, handled_at=$3, handled_by=$4, resolution=$5 WHERE id=$1 AND status='open' RETURNING offer_id`, id, status, now, admin.ID, note)
	msg := "신고를 처리했습니다"
	if err != nil {
		msg = "이미 처리했거나 없는 신고입니다"
	} else if seconds > 0 {
		s.DB.ExecContext(r.Context(), `INSERT INTO reverify_log (offer_id, admin_id, seconds, created_at) VALUES ($1,$2,$3,$4)`, offerID, admin.ID, seconds, now)
	}
	http.Redirect(w, r, "/admin/queue?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

// --- 주간 유입·유지 비용 보고서 ---------------------------------------------

type weekCat struct {
	Week, Category                      string
	Reverify, Seconds                   int
	VisitsSearch, VisitsAI, VisitsOther int
	Clicks, ClickSessions               int
	ClicksSearchAI                      int
	MaintenanceWon                      int64
}

type reportData struct {
	Rows    []weekCat
	Crawler map[string]map[string]int // 주 -> 봇 종류 -> 건수
	Weeks   int
}

func (s *Server) adminReport(w http.ResponseWriter, r *http.Request) {
	weeks, _ := strconv.Atoi(r.URL.Query().Get("weeks"))
	if weeks <= 0 || weeks > 26 {
		weeks = 4
	}
	d, err := s.buildReport(r.Context(), weeks)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.adminRender(w, r, http.StatusOK, "admin_report.html", "주간 보고서", d)
}

func (s *Server) buildReport(ctx context.Context, weeks int) (reportData, error) {
	since := s.now().AddDate(0, 0, -7*weeks)
	d := reportData{Weeks: weeks, Crawler: map[string]map[string]int{}}
	byKey := map[string]*weekCat{}
	get := func(wk time.Time, cat string) *weekCat {
		k := wk.In(KST).Format("2006-01-02") + "|" + cat
		if byKey[k] == nil {
			byKey[k] = &weekCat{Week: wk.In(KST).Format("2006-01-02"), Category: cat}
		}
		return byKey[k]
	}
	type rv struct {
		Wk   time.Time `db:"wk"`
		Cat  string    `db:"cat"`
		N    int       `db:"n"`
		Secs int       `db:"secs"`
	}
	var rvs []rv
	if err := s.DB.SelectContext(ctx, &rvs, `SELECT date_trunc('week', rl.created_at, 'Asia/Seoul') AS wk, c.slug AS cat, count(*) AS n, coalesce(sum(rl.seconds),0) AS secs
		FROM reverify_log rl JOIN offers o ON o.id = rl.offer_id JOIN variants v ON v.id = o.variant_id
		JOIN products p ON p.id = v.product_id JOIN categories c ON c.id = p.category_id
		WHERE rl.created_at >= $1 GROUP BY 1,2`, since); err != nil {
		return d, err
	}
	for _, x := range rvs {
		g := get(x.Wk, x.Cat)
		g.Reverify, g.Seconds = x.N, x.Secs
		g.MaintenanceWon = int64(x.Secs) * s.Cfg.HourlyCostWon / 3600
	}
	type vs struct {
		Wk  time.Time `db:"wk"`
		Cat string    `db:"cat"`
		Src string    `db:"source"`
		N   int       `db:"n"`
	}
	var vss []vs
	// 사람 방문(세션) 중 비교 페이지를 본 방문을 이번 방문의 유입 경로별로 센다.
	if err := s.DB.SelectContext(ctx, &vss, `SELECT date_trunc('week', pv.created_at, 'Asia/Seoul') AS wk, split_part(pv.page_path,'/',1) AS cat, ss.source, count(DISTINCT pv.session_id) AS n
		FROM page_views pv JOIN visit_sessions ss ON ss.id = pv.session_id
		WHERE pv.created_at >= $1 AND pv.page_kind = 'compare' AND ss.kind = 'human' GROUP BY 1,2,3`, since); err != nil {
		return d, err
	}
	for _, x := range vss {
		g := get(x.Wk, x.Cat)
		switch x.Src {
		case "search":
			g.VisitsSearch += x.N
		case "ai":
			g.VisitsAI += x.N
		default:
			g.VisitsOther += x.N
		}
	}
	type ck struct {
		Wk  time.Time `db:"wk"`
		Cat string    `db:"cat"`
		Src string    `db:"visit_source"`
		N   int       `db:"n"`
		V   int       `db:"v"`
	}
	var cks []ck
	if err := s.DB.SelectContext(ctx, &cks, `SELECT date_trunc('week', created_at, 'Asia/Seoul') AS wk, split_part(page_path,'/',1) AS cat, visit_source, count(*) AS n, count(DISTINCT session_id) AS v
		FROM outbound_clicks WHERE created_at >= $1 GROUP BY 1,2,3`, since); err != nil {
		return d, err
	}
	for _, x := range cks {
		g := get(x.Wk, x.Cat)
		g.Clicks += x.N
		g.ClickSessions += x.V
		if x.Src == "search" || x.Src == "ai" {
			g.ClicksSearchAI += x.V
		}
	}
	type ch struct {
		Wk   time.Time `db:"wk"`
		Kind string    `db:"bot_kind"`
		N    int       `db:"n"`
	}
	var chs []ch
	if err := s.DB.SelectContext(ctx, &chs, `SELECT date_trunc('week', created_at, 'Asia/Seoul') AS wk, bot_kind, count(*) AS n FROM crawler_hits WHERE created_at >= $1 GROUP BY 1,2`, since); err != nil {
		return d, err
	}
	for _, x := range chs {
		k := x.Wk.In(KST).Format("2006-01-02")
		if d.Crawler[k] == nil {
			d.Crawler[k] = map[string]int{}
		}
		d.Crawler[k][x.Kind] = x.N
	}
	for _, g := range byKey {
		d.Rows = append(d.Rows, *g)
	}
	sort.Slice(d.Rows, func(i, j int) bool {
		if d.Rows[i].Week != d.Rows[j].Week {
			return d.Rows[i].Week > d.Rows[j].Week
		}
		return d.Rows[i].Category < d.Rows[j].Category
	})
	return d, nil
}

var _ = core.ErrNotFound

func (s *Server) pagesSummary(r *http.Request, d *dashboardData) error {
	ps, err := pages.ListPages(r.Context(), s.DB, false)
	if err != nil {
		return err
	}
	for _, p := range ps {
		d.Pages = append(d.Pages, pagesRow{p.ID, p.Path, p.Question, p.Published, p.Version})
	}
	return nil
}

// publishedPages 는 공개 질문별 기본 조건의 유효 후보 수와 순위 수를 계산한다.
func (s *Server) publishedPages(r *http.Request) ([]pageCand, error) {
	ps, err := pages.ListPages(r.Context(), s.DB, true)
	if err != nil {
		return nil, err
	}
	var out []pageCand
	for _, p := range ps {
		in, err := pages.DefaultInput(p)
		if err != nil {
			continue
		}
		v, err := s.Engine.Evaluate(r.Context(), s.DB, p, in, s.now())
		if err != nil {
			continue
		}
		out = append(out, pageCand{Path: p.Path, Question: p.Question, Eligible: v.Result.Eligible, Ranked: len(v.Result.Ranked)})
	}
	return out, nil
}
