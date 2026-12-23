package growth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"
)

// SessionIdle 은 이 시간 동안 요청이 없으면 다음 요청을 새 방문(세션)으로 본다.
const SessionIdle = 30 * time.Minute

// 방문 종류. 일반 사용자 통계는 human 만 센다.
const (
	KindHuman = "human"
	KindAdmin = "admin"
	KindTest  = "test"
)

var idRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

func newID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// Tracker 는 방문자·세션·페이지 조회를 기록한다.
type Tracker struct {
	DB *sqlx.DB
}

// BeginInput 은 요청에서 뽑은 방문 식별 정보다. 쿠키 값은 검증 후 사용한다.
type BeginInput struct {
	VisitorID string // 쿠키 vid
	SessionID string // 쿠키 vs
	Referer   string
	SelfHost  string
	UTMSource string
	Kind      string // human | admin | test
	Path      string
	Now       time.Time
}

// Visit 은 요청이 속한 방문 정보다. 쿠키를 새로 내려야 하는지 알려 준다.
type Visit struct {
	VisitorID   string
	SessionID   string
	Kind        string
	Source      string // 이번 방문(세션)의 유입 경로
	FirstSource string // 방문자의 최초 유입 경로
	NewVisitor  bool
	NewSession  bool
}

// Begin 은 방문자와 세션을 찾거나 만든다(한 트랜잭션). 같은 세션 안에서는 유입 경로를 다시 분류하지 않는다.
func (t *Tracker) Begin(ctx context.Context, in BeginInput) (Visit, error) {
	if in.Kind == "" {
		in.Kind = KindHuman
	}
	source, refHost := ClassifySource(in.Referer, stripPort(in.SelfHost), in.UTMSource)
	tx, err := t.DB.BeginTxx(ctx, nil)
	if err != nil {
		return Visit{}, err
	}
	defer tx.Rollback()
	v := Visit{Kind: in.Kind}

	// 방문자
	vid := in.VisitorID
	if idRe.MatchString(vid) {
		var first string
		err := tx.GetContext(ctx, &first, `UPDATE visitors SET last_seen = $2 WHERE id = $1 RETURNING first_source`, vid, in.Now)
		switch {
		case err == nil:
			v.FirstSource = first
		case errors.Is(err, sql.ErrNoRows):
			vid = ""
		default:
			return Visit{}, err
		}
	} else {
		vid = ""
	}
	if vid == "" {
		vid = newID()
		v.NewVisitor = true
		v.FirstSource = source
		if _, err := tx.ExecContext(ctx, `INSERT INTO visitors (id, first_source, first_seen, last_seen) VALUES ($1,$2,$3,$3)`, vid, source, in.Now); err != nil {
			return Visit{}, err
		}
	}
	v.VisitorID = vid

	// 세션: 같은 방문자·같은 종류이고 30분 안에 활동이 있었으면 이어서 쓴다.
	if idRe.MatchString(in.SessionID) {
		var cur struct {
			Source string `db:"source"`
		}
		err := tx.GetContext(ctx, &cur, `UPDATE visit_sessions SET last_seen_at = $2 WHERE id = $1 AND visitor_id = $3 AND kind = $4 AND last_seen_at > $5 RETURNING source`,
			in.SessionID, in.Now, vid, in.Kind, in.Now.Add(-SessionIdle))
		if err == nil {
			v.SessionID, v.Source = in.SessionID, cur.Source
		} else if !errors.Is(err, sql.ErrNoRows) {
			return Visit{}, err
		}
	}
	if v.SessionID == "" {
		v.SessionID, v.Source, v.NewSession = newID(), source, true
		if in.Kind != KindHuman {
			v.Source = in.Kind // 운영자·테스트 방문은 유입 경로 통계에 섞이지 않는다
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO visit_sessions (id, visitor_id, kind, source, referrer_host, landing_path, started_at, last_seen_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$7)`,
			v.SessionID, vid, in.Kind, v.Source, refHost, trimPath(in.Path), in.Now); err != nil {
			return Visit{}, err
		}
	}
	return v, tx.Commit()
}

func stripPort(h string) string {
	if i := strings.LastIndex(h, ":"); i > 0 && !strings.Contains(h[i:], "]") {
		return h[:i]
	}
	return h
}

func trimPath(p string) string {
	if len(p) > 200 {
		return p[:200]
	}
	return p
}

// PageView 는 페이지 조회를 기록한다. pageKind: home | category | compare | about | api | other.
func (t *Tracker) PageView(ctx context.Context, v Visit, path, pageKind, pagePath string, now time.Time) error {
	tx, err := t.DB.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO page_views (session_id, path, page_kind, page_path, created_at) VALUES ($1,$2,$3,$4,$5)`,
		v.SessionID, trimPath(path), pageKind, pagePath, now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE visit_sessions SET page_views = page_views + 1 WHERE id = $1`, v.SessionID); err != nil {
		return err
	}
	return tx.Commit()
}

// ConditionChange 는 사용자가 기본값이 아닌 조건으로 비교한 사실을 기록한다.
func (t *Tracker) ConditionChange(ctx context.Context, v Visit, pagePath string, params map[string]string, now time.Time) error {
	b, err := json.Marshal(params)
	if err != nil {
		return err
	}
	_, err = t.DB.ExecContext(ctx, `INSERT INTO comparison_events (session_id, page_path, event, params, created_at) VALUES ($1,$2,'condition_change',$3,$4)`, v.SessionID, pagePath, b, now)
	return err
}

// Click 은 판매처 이동을 기록한다. 세션·이번 방문 유입 경로·최초 유입 경로·실험 그룹을 함께 남긴다.
func (t *Tracker) Click(ctx context.Context, v Visit, offerID int64, pagePath string, units int64, experimentGroup string, now time.Time) error {
	var grp any
	if experimentGroup != "" {
		grp = experimentGroup
	}
	_, err := t.DB.ExecContext(ctx, `INSERT INTO outbound_clicks (offer_id, page_path, visitor_id, session_id, first_source, visit_source, units, experiment_group, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`, offerID, pagePath, v.VisitorID, v.SessionID, v.FirstSource, v.Source, units, grp, now)
	return err
}
