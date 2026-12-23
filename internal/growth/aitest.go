package growth

import (
	"context"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"

	"searchproxy/internal/core"
)

// AIQuestion 은 AI 노출 시험 질문이다. 사이트 이름을 뺀 질문을 쓴다.
type AIQuestion struct {
	ID         int64         `db:"id"`
	Question   string        `db:"question"`
	CategoryID sql.NullInt64 `db:"category_id"`
	Active     bool          `db:"active"`
}

// CreateAIQuestion 은 시험 질문을 등록한다.
func CreateAIQuestion(ctx context.Context, db *sqlx.DB, adminID int64, question string, categoryID *int64) (int64, error) {
	question = strings.TrimSpace(question)
	if question == "" || len([]rune(question)) > 300 {
		return 0, core.Invalid("시험 질문이 필요합니다(300자 이하)")
	}
	var id int64
	if err := db.GetContext(ctx, &id, `INSERT INTO ai_test_questions (question, category_id) VALUES ($1,$2) RETURNING id`, question, categoryID); err != nil {
		return 0, core.Invalid("시험 질문을 저장할 수 없습니다(상품군을 확인하세요)")
	}
	return id, core.Audit(ctx, db, adminID, "aitest.question.create", "ai_test_question", id, nil, map[string]any{"question": question})
}

// ListAIQuestions 는 시험 질문 목록이다.
func ListAIQuestions(ctx context.Context, q sqlx.QueryerContext) ([]AIQuestion, error) {
	var qs []AIQuestion
	err := sqlx.SelectContext(ctx, q, &qs, `SELECT id, question, category_id, active FROM ai_test_questions ORDER BY id`)
	return qs, err
}

// RunInput 은 시험 결과 한 건이다(AI 서비스 하나, 질문 하나, 하루 한 번).
type RunInput struct {
	QuestionID     int64     `json:"question_id"`
	Service        string    `json:"service"`
	RunDate        time.Time `json:"run_date"`
	RunNo          int       `json:"run_no"`
	SearchExecuted bool      `json:"search_executed"`
	Success        bool      `json:"success"`
	LinkIncluded   bool      `json:"link_included"`
	Note           string    `json:"note"`
	Citations      []string  `json:"citations"` // 인용 URL(답변 안의 순서대로)
}

// IsOurURL 은 URL 이 우리 사이트 주소인지 판단한다.
func IsOurURL(raw, baseURL string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	b, err2 := url.Parse(baseURL)
	if err != nil || err2 != nil || u.Hostname() == "" || b.Hostname() == "" {
		return false
	}
	h, bh := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www."), strings.TrimPrefix(strings.ToLower(b.Hostname()), "www.")
	return h == bh
}

// RecordRun 은 시험 결과를 저장한다. 인용 URL 에 우리 사이트가 있으면 link_included 를 참으로 맞춘다(입력이 틀려도 인용이 우선).
// 같은 (질문, 서비스, 날짜, 회차)는 한 번만 저장한다.
func RecordRun(ctx context.Context, db *sqlx.DB, adminID int64, in RunInput, baseURL string) (int64, error) {
	svc := strings.TrimSpace(in.Service)
	if svc == "" || len(svc) > 40 {
		return 0, core.Invalid("AI 서비스 이름이 필요합니다")
	}
	if in.RunNo == 0 {
		in.RunNo = 1
	}
	if in.RunNo < 1 {
		return 0, core.Invalid("회차가 올바르지 않습니다")
	}
	if !in.Success && (in.LinkIncluded || len(in.Citations) > 0) {
		return 0, core.Invalid("응답에 실패한 시험에는 링크 포함이나 인용을 기록할 수 없습니다")
	}
	if !in.SearchExecuted && len(in.Citations) > 0 {
		return 0, core.Invalid("검색을 실행하지 않은 응답에는 인용 URL 을 기록할 수 없습니다")
	}
	ours := 0
	for _, c := range in.Citations {
		if IsOurURL(c, baseURL) {
			ours++
		}
	}
	if ours > 0 {
		in.LinkIncluded = true
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var id int64
	err = tx.GetContext(ctx, &id, `INSERT INTO ai_test_runs (question_id, service, run_date, run_no, search_executed, success, link_included, note, created_by) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id`,
		in.QuestionID, svc, in.RunDate, in.RunNo, in.SearchExecuted, in.Success, in.LinkIncluded, in.Note, nullID(adminID))
	if err != nil {
		if isUnique(err) {
			return 0, core.Conflict("같은 질문·서비스·날짜·회차의 시험 결과가 이미 있습니다")
		}
		return 0, core.Invalid("시험 결과를 저장할 수 없습니다(질문 ID 를 확인하세요)")
	}
	for i, c := range in.Citations {
		if _, err := tx.ExecContext(ctx, `INSERT INTO ai_test_citations (run_id, url, position, is_ours) VALUES ($1,$2,$3,$4)`, id, strings.TrimSpace(c), i+1, IsOurURL(c, baseURL)); err != nil {
			return 0, err
		}
	}
	if err := core.Audit(ctx, tx, adminID, "aitest.run", "ai_test_run", id, nil, in); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// ImportRunsCSV 는 시험 결과 CSV 를 가져온다. 열: question_id, service, run_date, run_no(선택), search_executed, success, link_included, citations(| 로 구분), note.
func ImportRunsCSV(ctx context.Context, db *sqlx.DB, adminID int64, r io.Reader, baseURL string) (inserted int, rejects []string, err error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	head, err := cr.Read()
	if err != nil {
		return 0, nil, core.Invalid("CSV 헤더를 읽을 수 없습니다")
	}
	col := map[string]int{}
	for i, h := range head {
		col[strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\ufeff")))] = i
	}
	for _, need := range []string{"question_id", "service", "run_date", "search_executed", "success", "link_included"} {
		if _, ok := col[need]; !ok {
			return 0, nil, core.Invalid("CSV 에 %q 열이 없습니다", need)
		}
	}
	get := func(rec []string, n string) string {
		if i, ok := col[n]; ok && i < len(rec) {
			return strings.TrimSpace(rec[i])
		}
		return ""
	}
	b := func(s string) (bool, bool) {
		switch strings.ToLower(s) {
		case "1", "true", "y", "yes", "o", "예":
			return true, true
		case "0", "false", "n", "no", "x", "아니오", "":
			return false, true
		}
		return false, false
	}
	line := 1
	for {
		rec, e := cr.Read()
		if errors.Is(e, io.EOF) {
			break
		}
		line++
		if e != nil {
			rejects = append(rejects, fmt.Sprintf("%d행: %v", line, e))
			continue
		}
		var in RunInput
		qid, e1 := strconv.ParseInt(get(rec, "question_id"), 10, 64)
		d, e2 := time.Parse("2006-01-02", get(rec, "run_date"))
		se, ok1 := b(get(rec, "search_executed"))
		su, ok2 := b(get(rec, "success"))
		li, ok3 := b(get(rec, "link_included"))
		if e1 != nil || e2 != nil || !ok1 || !ok2 || !ok3 {
			rejects = append(rejects, fmt.Sprintf("%d행: 값을 해석할 수 없습니다", line))
			continue
		}
		in = RunInput{QuestionID: qid, Service: get(rec, "service"), RunDate: d, SearchExecuted: se, Success: su, LinkIncluded: li, Note: get(rec, "note")}
		if n := get(rec, "run_no"); n != "" {
			in.RunNo, _ = strconv.Atoi(n)
		}
		for _, c := range strings.Split(get(rec, "citations"), "|") {
			if c = strings.TrimSpace(c); c != "" {
				in.Citations = append(in.Citations, c)
			}
		}
		if _, e := RecordRun(ctx, db, adminID, in, baseURL); e != nil {
			rejects = append(rejects, fmt.Sprintf("%d행: %v", line, e))
			continue
		}
		inserted++
	}
	return inserted, rejects, nil
}

// AIStat 은 한 묶음(서비스·질문·상품군)의 시험 집계다. 유효 응답은 success 인 응답이다.
type AIStat struct {
	Key          string
	Runs         int // 전체 시험 수
	Valid        int // 유효 응답 수(실패한 시험 제외)
	LinkIncluded int
	LinkRate     float64
	SearchRuns   int
}

// AIMetrics 는 AI 노출 시험과 실제 유입·수익 지표다. 크롤러 방문과 답변 안 링크 인용은 서로 다른 지표다.
type AIMetrics struct {
	ByService  []AIStat
	ByQuestion []AIStat
	ByCategory []AIStat
	Overall    AIStat
	// 크롤러 방문(답변에 인용된 것이 아니라 AI 봇이 가져간 횟수)
	AICrawlerHits  int
	AICrawlerByBot map[string]int
	// 실제 AI 유입(사람)
	AISessions       int
	AIClickers       int
	AIClickRate      float64
	AIApprovedOrders int
	AIApprovedWon    int64
}

var aiBotNames = []string{"OAI-SearchBot", "ChatGPT-User", "GPTBot", "PerplexityBot", "Perplexity-User", "Claude-SearchBot", "Claude-User", "ClaudeBot"}

// ComputeAIMetrics 는 [from, to) 기간의 AI 지표를 집계한다.
func ComputeAIMetrics(ctx context.Context, db *sqlx.DB, from, to time.Time) (AIMetrics, error) {
	var m AIMetrics
	m.AICrawlerByBot = map[string]int{}
	type row struct {
		Key   string `db:"k"`
		Runs  int    `db:"runs"`
		Valid int    `db:"valid"`
		Link  int    `db:"link"`
		Srch  int    `db:"srch"`
	}
	load := func(keyExpr, join string) ([]AIStat, error) {
		var rs []row
		if err := db.SelectContext(ctx, &rs, `SELECT `+keyExpr+` AS k, count(*) AS runs, count(*) FILTER (WHERE r.success) AS valid,
			count(*) FILTER (WHERE r.success AND r.link_included) AS link, count(*) FILTER (WHERE r.search_executed) AS srch
			FROM ai_test_runs r JOIN ai_test_questions q ON q.id = r.question_id `+join+` WHERE r.run_date >= $1::date AND r.run_date < $2::date GROUP BY 1 ORDER BY 1`, from, to); err != nil {
			return nil, err
		}
		var out []AIStat
		for _, x := range rs {
			st := AIStat{Key: x.Key, Runs: x.Runs, Valid: x.Valid, LinkIncluded: x.Link, SearchRuns: x.Srch}
			if x.Valid > 0 {
				st.LinkRate = float64(x.Link) / float64(x.Valid)
			}
			out = append(out, st)
		}
		return out, nil
	}
	var err error
	if m.ByService, err = load(`r.service`, ``); err != nil {
		return m, err
	}
	if m.ByQuestion, err = load(`q.id::text || ' ' || q.question`, ``); err != nil {
		return m, err
	}
	if m.ByCategory, err = load(`coalesce(c.name, '(전체)')`, `LEFT JOIN categories c ON c.id = q.category_id`); err != nil {
		return m, err
	}
	for _, s := range m.ByService {
		m.Overall.Runs += s.Runs
		m.Overall.Valid += s.Valid
		m.Overall.LinkIncluded += s.LinkIncluded
		m.Overall.SearchRuns += s.SearchRuns
	}
	m.Overall.Key = "전체"
	if m.Overall.Valid > 0 {
		m.Overall.LinkRate = float64(m.Overall.LinkIncluded) / float64(m.Overall.Valid)
	}
	// AI 크롤러 방문
	var hits []struct {
		Name string `db:"bot_name"`
		N    int    `db:"n"`
	}
	if err := db.SelectContext(ctx, &hits, `SELECT bot_name, count(*) AS n FROM crawler_hits WHERE created_at >= $1 AND created_at < $2 GROUP BY 1`, from, to); err != nil {
		return m, err
	}
	for _, h := range hits {
		for _, a := range aiBotNames {
			if strings.EqualFold(h.Name, a) {
				m.AICrawlerHits += h.N
				m.AICrawlerByBot[h.Name] = h.N
			}
		}
	}
	// 실제 AI 유입(사람 방문)과 이동·주문
	if err := db.GetContext(ctx, &m.AISessions, `SELECT count(*) FROM visit_sessions WHERE kind = 'human' AND source = 'ai' AND started_at >= $1 AND started_at < $2`, from, to); err != nil {
		return m, err
	}
	if err := db.GetContext(ctx, &m.AIClickers, `SELECT count(DISTINCT c.session_id) FROM outbound_clicks c JOIN visit_sessions s ON s.id = c.session_id
		WHERE s.kind = 'human' AND s.source = 'ai' AND s.started_at >= $1 AND s.started_at < $2`, from, to); err != nil {
		return m, err
	}
	if m.AISessions > 0 {
		m.AIClickRate = float64(m.AIClickers) / float64(m.AISessions)
	}
	if err := db.QueryRowxContext(ctx, `SELECT count(*), coalesce(sum(v.commission),0) FROM affiliate_conversions v JOIN outbound_clicks c ON c.click_token = v.click_token
		JOIN visit_sessions s ON s.id = c.session_id WHERE v.status = 'approved' AND s.source = 'ai' AND s.kind = 'human' AND v.ordered_at >= $1 AND v.ordered_at < $2`, from, to).Scan(&m.AIApprovedOrders, &m.AIApprovedWon); err != nil {
		return m, err
	}
	sort.Slice(m.ByService, func(i, j int) bool { return m.ByService[i].Key < m.ByService[j].Key })
	return m, nil
}
