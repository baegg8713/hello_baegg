package growth

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/jmoiron/sqlx"
)

// DayCount 는 하루 단위 집계다(KST 기준 날짜).
type DayCount struct {
	Day string `db:"day"`
	N   int    `db:"n"`
}

// KeyCount 는 이름 하나의 집계다.
type KeyCount struct {
	Key string `db:"k"`
	N   int    `db:"n"`
}

// PageStat 는 질문별 조회·이동 집계다.
type PageStat struct {
	Path     string `db:"page_path"`
	Views    int    `db:"views"`
	Clicks   int    `db:"clicks"`
	Clickers int    `db:"clickers"`
}

// ProductStats 는 상품 운영 지표다.
type ProductStats struct {
	Products, ActiveProducts                 int
	Offers, ActiveOffers, SoldOut, Suspended int
	Expired, ExpiringSoon                    int
	MissingInfo, Reviewed                    int
	MissingRate                              float64
	Reports, OpenReports                     int
	AvgReportHours                           float64
	ReverifyByCategory                       []KeyCount // 초
}

// ServiceStats 는 서비스 운영 지표다.
type ServiceStats struct {
	SessionsPerDay                 []DayCount
	WeeklySessions                 []KeyCount
	BySource                       []KeyCount
	Pages                          []PageStat
	SessionsTotal                  int
	ClickerSessions                int
	ClickRate                      float64
	ClickRateBySource              []SourceRate
	CrawlerByBot                   []KeyCount
	Errors5xx, Errors4xx, Requests int64
	AvgResponseMS                  float64
	CacheHits, CacheMisses         int64
	CacheHitRate                   float64
	ByRoute                        []RouteStat
}

// SourceRate 는 유입 경로별 방문과 이동률이다.
type SourceRate struct {
	Source   string  `db:"source"`
	Sessions int     `db:"sessions"`
	Clickers int     `db:"clickers"`
	Rate     float64 `db:"-"`
}

// RouteStat 는 라우트별 요청 지표다.
type RouteStat struct {
	Route    string  `db:"route"`
	Requests int64   `db:"requests"`
	Errors   int64   `db:"errors"`
	AvgMS    float64 `db:"avg_ms"`
	MaxMS    int64   `db:"max_ms"`
}

// Dashboard 는 운영 대시보드 전체 데이터다.
type Dashboard struct {
	From, To time.Time
	Product  ProductStats
	Service  ServiceStats
	Revenue  RevenueSummary
}

var kstLoc = time.FixedZone("KST", 9*3600)

// BuildDashboard 는 [from, to) 기간의 운영 지표를 모은다.
func BuildDashboard(ctx context.Context, db *sqlx.DB, from, to, now time.Time, hourlyCostWon, serverWeeklyWon int64) (Dashboard, error) {
	d := Dashboard{From: from, To: to}
	var err error
	if d.Product, err = productStats(ctx, db, from, to, now); err != nil {
		return d, err
	}
	if d.Service, err = serviceStats(ctx, db, from, to); err != nil {
		return d, err
	}
	d.Revenue, err = Revenue(ctx, db, from, to, hourlyCostWon, serverWeeklyWon)
	return d, err
}

func productStats(ctx context.Context, db *sqlx.DB, from, to, now time.Time) (p ProductStats, err error) {
	if err = db.QueryRowxContext(ctx, `SELECT count(*), count(*) FILTER (WHERE active) FROM products`).Scan(&p.Products, &p.ActiveProducts); err != nil {
		return
	}
	const exp = `(o.verified_at + make_interval(secs => LEAST(c.ttl_seconds, l.ttl_seconds)))`
	if err = db.QueryRowxContext(ctx, `SELECT count(*), count(*) FILTER (WHERE o.status = 'active'), count(*) FILTER (WHERE o.status = 'sold_out'), count(*) FILTER (WHERE o.status = 'suspended'),
		count(*) FILTER (WHERE o.status = 'active' AND `+exp+` <= $1), count(*) FILTER (WHERE o.status = 'active' AND `+exp+` > $1 AND `+exp+` <= $1 + interval '2 hours')
		FROM offers o JOIN variants v ON v.id = o.variant_id JOIN products pr ON pr.id = v.product_id JOIN categories c ON c.id = pr.category_id JOIN source_licenses l ON l.id = o.source_license_id`, now).
		Scan(&p.Offers, &p.ActiveOffers, &p.SoldOut, &p.Suspended, &p.Expired, &p.ExpiringSoon); err != nil {
		return
	}
	// 필수 정보 누락률 = 필수 정보가 빠진 판매 조건 ÷ 검토 대상(판매 중지 제외) 판매 조건
	if err = db.QueryRowxContext(ctx, `SELECT count(*), count(*) FILTER (WHERE missing) FROM (
		SELECT o.id, (sp.id IS NULL OR sp.per_order IS NULL OR sp.per_bundle IS NULL OR sp.per_box IS NULL
			OR EXISTS (SELECT 1 FROM offer_costs c WHERE c.offer_id = o.id AND c.required AND c.amount IS NULL)
			OR NOT EXISTS (SELECT 1 FROM offer_costs c WHERE c.offer_id = o.id AND c.kind = 'option')) AS missing
		FROM offers o LEFT JOIN LATERAL (
			SELECT x.* FROM shipping_policies x WHERE x.seller_id = o.seller_id AND x.active AND x.valid_from <= $1 AND (x.valid_to IS NULL OR x.valid_to > $1)
			  AND x.policy_key = (SELECT y.policy_key FROM shipping_policies y WHERE y.id = o.shipping_policy_id) ORDER BY x.version DESC LIMIT 1) sp ON true
		WHERE o.status <> 'suspended') t`, now).Scan(&p.Reviewed, &p.MissingInfo); err != nil {
		return
	}
	if p.Reviewed > 0 {
		p.MissingRate = float64(p.MissingInfo) / float64(p.Reviewed)
	}
	if err = db.QueryRowxContext(ctx, `SELECT count(*), count(*) FILTER (WHERE status = 'open'),
		coalesce(avg(extract(epoch FROM handled_at - created_at)) FILTER (WHERE handled_at IS NOT NULL) / 3600, 0)
		FROM price_reports WHERE created_at >= $1 AND created_at < $2`, from, to).Scan(&p.Reports, &p.OpenReports, &p.AvgReportHours); err != nil {
		return
	}
	err = db.SelectContext(ctx, &p.ReverifyByCategory, `SELECT c.name AS k, coalesce(sum(rl.seconds),0)::int AS n FROM reverify_log rl JOIN offers o ON o.id = rl.offer_id
		JOIN variants v ON v.id = o.variant_id JOIN products pr ON pr.id = v.product_id JOIN categories c ON c.id = pr.category_id
		WHERE rl.created_at >= $1 AND rl.created_at < $2 GROUP BY 1 ORDER BY 1`, from, to)
	return
}

func serviceStats(ctx context.Context, db *sqlx.DB, from, to time.Time) (s ServiceStats, err error) {
	if err = db.SelectContext(ctx, &s.SessionsPerDay, `SELECT to_char(started_at AT TIME ZONE 'Asia/Seoul', 'YYYY-MM-DD') AS day, count(*)::int AS n FROM visit_sessions
		WHERE kind = 'human' AND started_at >= $1 AND started_at < $2 GROUP BY 1 ORDER BY 1`, from, to); err != nil {
		return
	}
	if err = db.SelectContext(ctx, &s.WeeklySessions, `SELECT to_char(date_trunc('week', started_at, 'Asia/Seoul'), 'YYYY-MM-DD') AS k, count(*)::int AS n FROM visit_sessions
		WHERE kind = 'human' AND started_at >= $1 AND started_at < $2 GROUP BY 1 ORDER BY 1`, from, to); err != nil {
		return
	}
	if err = db.SelectContext(ctx, &s.BySource, `SELECT source AS k, count(*)::int AS n FROM visit_sessions WHERE kind = 'human' AND started_at >= $1 AND started_at < $2 GROUP BY 1 ORDER BY 2 DESC, 1`, from, to); err != nil {
		return
	}
	for _, b := range s.BySource {
		s.SessionsTotal += b.N
	}
	if err = db.SelectContext(ctx, &s.Pages, `SELECT pv.page_path, count(*)::int AS views,
		(SELECT count(*) FROM outbound_clicks c WHERE c.page_path = pv.page_path AND c.created_at >= $1 AND c.created_at < $2)::int AS clicks,
		(SELECT count(DISTINCT c.session_id) FROM outbound_clicks c WHERE c.page_path = pv.page_path AND c.created_at >= $1 AND c.created_at < $2)::int AS clickers
		FROM page_views pv JOIN visit_sessions ss ON ss.id = pv.session_id WHERE pv.page_kind = 'compare' AND ss.kind = 'human' AND pv.created_at >= $1 AND pv.created_at < $2
		GROUP BY pv.page_path ORDER BY views DESC, pv.page_path`, from, to); err != nil {
		return
	}
	if err = db.GetContext(ctx, &s.ClickerSessions, `SELECT count(DISTINCT c.session_id) FROM outbound_clicks c JOIN visit_sessions ss ON ss.id = c.session_id
		WHERE ss.kind = 'human' AND ss.started_at >= $1 AND ss.started_at < $2`, from, to); err != nil {
		return
	}
	if s.SessionsTotal > 0 {
		s.ClickRate = float64(s.ClickerSessions) / float64(s.SessionsTotal)
	}
	if err = db.SelectContext(ctx, &s.ClickRateBySource, `SELECT ss.source, count(*)::int AS sessions,
		count(*) FILTER (WHERE EXISTS (SELECT 1 FROM outbound_clicks c WHERE c.session_id = ss.id))::int AS clickers
		FROM visit_sessions ss WHERE ss.kind = 'human' AND ss.started_at >= $1 AND ss.started_at < $2 GROUP BY 1 ORDER BY 1`, from, to); err != nil {
		return
	}
	for i := range s.ClickRateBySource {
		if s.ClickRateBySource[i].Sessions > 0 {
			s.ClickRateBySource[i].Rate = float64(s.ClickRateBySource[i].Clickers) / float64(s.ClickRateBySource[i].Sessions)
		}
	}
	if err = db.SelectContext(ctx, &s.CrawlerByBot, `SELECT bot_name AS k, count(*)::int AS n FROM crawler_hits WHERE created_at >= $1 AND created_at < $2 GROUP BY 1 ORDER BY 2 DESC, 1`, from, to); err != nil {
		return
	}
	if err = db.QueryRowxContext(ctx, `SELECT coalesce(sum(requests),0), coalesce(sum(requests) FILTER (WHERE status_class = 5),0), coalesce(sum(requests) FILTER (WHERE status_class = 4),0),
		coalesce(sum(total_ms)::float8 / NULLIF(sum(requests),0), 0) FROM request_stats WHERE hour >= $1 AND hour < $2`, from, to).Scan(&s.Requests, &s.Errors5xx, &s.Errors4xx, &s.AvgResponseMS); err != nil {
		return
	}
	if err = db.QueryRowxContext(ctx, `SELECT coalesce(sum(hits),0), coalesce(sum(misses),0) FROM cache_stats WHERE hour >= $1 AND hour < $2`, from, to).Scan(&s.CacheHits, &s.CacheMisses); err != nil {
		return
	}
	if t := s.CacheHits + s.CacheMisses; t > 0 {
		s.CacheHitRate = float64(s.CacheHits) / float64(t)
	}
	err = db.SelectContext(ctx, &s.ByRoute, `SELECT route, sum(requests)::bigint AS requests, coalesce(sum(requests) FILTER (WHERE status_class >= 4),0)::bigint AS errors,
		sum(total_ms)::float8 / NULLIF(sum(requests),0) AS avg_ms, max(max_ms)::bigint AS max_ms FROM request_stats WHERE hour >= $1 AND hour < $2 GROUP BY 1 ORDER BY 2 DESC, 1`, from, to)
	return
}

func pct(f float64) string { return strconv.FormatFloat(f*100, 'f', 1, 64) + "%" }

// CSV 는 대시보드의 한 구간을 CSV 행으로 바꾼다. section: sessions | sources | pages | crawlers | routes | revenue | product.
func (d Dashboard) CSV(section string) ([][]string, error) {
	i := func(n int) string { return strconv.Itoa(n) }
	i64 := func(n int64) string { return strconv.FormatInt(n, 10) }
	var rows [][]string
	switch section {
	case "sessions":
		rows = append(rows, []string{"날짜(KST)", "방문(세션)"})
		for _, x := range d.Service.SessionsPerDay {
			rows = append(rows, []string{x.Day, i(x.N)})
		}
	case "sources":
		rows = append(rows, []string{"유입 경로", "방문(세션)", "판매처 이동 방문", "이동률"})
		rate := map[string]SourceRate{}
		for _, r := range d.Service.ClickRateBySource {
			rate[r.Source] = r
		}
		for _, x := range d.Service.BySource {
			r := rate[x.Key]
			rows = append(rows, []string{x.Key, i(x.N), i(r.Clickers), pct(r.Rate)})
		}
	case "pages":
		rows = append(rows, []string{"질문", "조회", "판매처 이동(클릭)", "이동한 방문(세션)"})
		for _, p := range d.Service.Pages {
			rows = append(rows, []string{p.Path, i(p.Views), i(p.Clicks), i(p.Clickers)})
		}
	case "crawlers":
		rows = append(rows, []string{"크롤러", "방문 횟수"})
		for _, c := range d.Service.CrawlerByBot {
			rows = append(rows, []string{c.Key, i(c.N)})
		}
	case "routes":
		rows = append(rows, []string{"라우트", "요청", "오류(4xx·5xx)", "평균 응답(ms)", "최대 응답(ms)"})
		for _, r := range d.Service.ByRoute {
			rows = append(rows, []string{r.Route, i64(r.Requests), i64(r.Errors), strconv.FormatFloat(r.AvgMS, 'f', 1, 64), i64(r.MaxMS)})
		}
	case "revenue":
		rows = append(rows, []string{"상품군", "방문(세션)", "광고 수익", "제휴 승인 수수료", "제휴 대기", "제휴 취소", "승인 주문", "수익 합계", "방문당 수익", "유지 비용", "예상 손익"})
		all := append(append([]CategoryRevenue{}, d.Revenue.Categories...), d.Revenue.Total)
		for _, c := range all {
			rows = append(rows, []string{c.Name, i(c.Sessions), i64(c.AdWon), i64(c.AffApprovedWon), i64(c.AffPendingWon), i64(c.AffCanceledWon), i(c.Orders),
				i64(c.RevenueWon), strconv.FormatFloat(c.RevenuePerVisit, 'f', 1, 64), i64(c.MaintenanceWon), i64(c.ProfitWon)})
		}
		rows = append(rows, []string{"서버·데이터 고정비", "", "", "", "", "", "", "", "", i64(d.Revenue.ServerWon), ""}, []string{"순손익", "", "", "", "", "", "", "", "", "", i64(d.Revenue.NetProfitWon)})
	case "product":
		p := d.Product
		rows = [][]string{{"지표", "값"},
			{"전체 상품", i(p.Products)}, {"활성 상품", i(p.ActiveProducts)}, {"판매 조건", i(p.Offers)}, {"판매 중", i(p.ActiveOffers)}, {"품절", i(p.SoldOut)}, {"판매 중지", i(p.Suspended)},
			{"만료된 판매 조건", i(p.Expired)}, {"만료 임박(2시간)", i(p.ExpiringSoon)}, {"필수 정보 누락 판매 조건", i(p.MissingInfo)}, {"검토 대상 판매 조건", i(p.Reviewed)}, {"필수 정보 누락률", pct(p.MissingRate)},
			{"가격 오류 신고(기간)", i(p.Reports)}, {"미처리 신고", i(p.OpenReports)}, {"평균 신고 처리 시간(시간)", fmt.Sprintf("%.2f", p.AvgReportHours)}}
		for _, r := range p.ReverifyByCategory {
			rows = append(rows, []string{"검수 시간(초) " + r.Key, i(r.N)})
		}
	default:
		return nil, fmt.Errorf("알 수 없는 구간: %s", section)
	}
	return rows, nil
}
