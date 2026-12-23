package offer

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jmoiron/sqlx"

	"searchproxy/internal/core"
)

var (
	ErrLicenseNotFound = errors.New("데이터 원천을 찾을 수 없습니다")
	ErrStoreNotAllowed = errors.New("이 원천은 데이터 저장이 허용되지 않아 등록할 수 없습니다")
	ErrLicenseRevoked  = errors.New("이 원천은 사용 권한이 철회되어 등록할 수 없습니다")
	ErrInvalid         = core.ErrInvalid
	ErrConflict        = core.ErrConflict
	ErrNotFound        = core.ErrNotFound
)

// Invalid 는 ErrInvalid 를 감싼 검증 오류를 만든다(HTTP 400).
func Invalid(format string, a ...any) error { return core.Invalid(format, a...) }

// License 는 데이터 원천 사용 권한이다.
type License struct {
	ID             int64        `db:"id" json:"id"`
	Name           string       `db:"name" json:"name"`
	AllowStore     bool         `db:"allow_store" json:"allow_store"`
	AllowRepublish bool         `db:"allow_republish" json:"allow_republish"`
	AllowRerank    bool         `db:"allow_rerank" json:"allow_rerank"`
	AllowAds       bool         `db:"allow_ads" json:"allow_ads"`
	TTLSeconds     int          `db:"ttl_seconds" json:"ttl_seconds"`
	Attribution    string       `db:"attribution" json:"attribution"`
	Evidence       string       `db:"evidence" json:"evidence"`
	TermsURL       string       `db:"terms_url" json:"terms_url"`
	ConfirmedOn    sql.NullTime `db:"confirmed_on" json:"-"`
	RevokedAt      sql.NullTime `db:"revoked_at" json:"-"`
	UpdatedAt      time.Time    `db:"updated_at" json:"-"`
}

// CheckStore 는 이 원천의 데이터를 저장(등록)해도 되는지 검사한다.
func (l License) CheckStore() error {
	if l.RevokedAt.Valid {
		return ErrLicenseRevoked
	}
	if !l.AllowStore {
		return ErrStoreNotAllowed
	}
	return nil
}

// PublicUse 는 공개 화면에서 재게시·재정렬해도 되는지다.
func (l License) PublicUse() bool {
	return l.AllowStore && l.AllowRepublish && l.AllowRerank && !l.RevokedAt.Valid
}

const licenseCols = `id, name, allow_store, allow_republish, allow_rerank, allow_ads, ttl_seconds, attribution, evidence, terms_url, confirmed_on, revoked_at, updated_at`

// GetLicense 는 원천 하나를 읽는다.
func GetLicense(ctx context.Context, q sqlx.QueryerContext, id int64) (License, error) {
	var l License
	err := sqlx.GetContext(ctx, q, &l, `SELECT `+licenseCols+` FROM source_licenses WHERE id = $1`, id)
	if errors.Is(err, sql.ErrNoRows) {
		return l, ErrLicenseNotFound
	}
	return l, err
}

// ListLicenses 는 모든 원천을 반환한다.
func ListLicenses(ctx context.Context, q sqlx.QueryerContext) ([]License, error) {
	var out []License
	err := sqlx.SelectContext(ctx, q, &out, `SELECT `+licenseCols+` FROM source_licenses ORDER BY id`)
	return out, err
}

// LicenseInput 은 원천 등록·수정 입력이다.
type LicenseInput struct {
	Name           string     `json:"name"`
	AllowStore     bool       `json:"allow_store"`
	AllowRepublish bool       `json:"allow_republish"`
	AllowRerank    bool       `json:"allow_rerank"`
	AllowAds       bool       `json:"allow_ads"`
	TTLSeconds     int        `json:"ttl_seconds"`
	Attribution    string     `json:"attribution"`
	Evidence       string     `json:"evidence"`
	TermsURL       string     `json:"terms_url"`
	ConfirmedOn    *time.Time `json:"confirmed_on"`
}

// Validate 는 원천 입력을 검사한다. 어떤 사용이라도 허용하려면 근거와 확인일이 있어야 한다.
func (in LicenseInput) Validate() error {
	if strings.TrimSpace(in.Name) == "" || utf8.RuneCountInString(in.Name) > 100 {
		return Invalid("원천 이름이 필요합니다(100자 이하)")
	}
	if in.TTLSeconds < 60 || in.TTLSeconds > 30*24*3600 {
		return Invalid("유효 시간은 60초 이상 30일 이하여야 합니다")
	}
	if (in.AllowRepublish || in.AllowRerank || in.AllowAds) && !in.AllowStore {
		return Invalid("저장이 허용되지 않은 원천은 재게시·재정렬·광고를 허용할 수 없습니다")
	}
	if in.AllowStore && (strings.TrimSpace(in.Evidence) == "" || in.ConfirmedOn == nil) {
		return Invalid("사용을 허용하려면 근거 문서와 확인일이 필요합니다")
	}
	return nil
}

func (in LicenseInput) confirmed() any {
	if in.ConfirmedOn == nil {
		return nil
	}
	return *in.ConfirmedOn
}

// CreateLicense 는 원천을 등록하고 이력을 남긴다.
func CreateLicense(ctx context.Context, db *sqlx.DB, adminID int64, in LicenseInput, now time.Time) (int64, error) {
	if err := in.Validate(); err != nil {
		return 0, err
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var id int64
	if err := tx.GetContext(ctx, &id, `INSERT INTO source_licenses (name, allow_store, allow_republish, allow_rerank, allow_ads, ttl_seconds, attribution, evidence, terms_url, confirmed_on, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) RETURNING id`,
		strings.TrimSpace(in.Name), in.AllowStore, in.AllowRepublish, in.AllowRerank, in.AllowAds, in.TTLSeconds, in.Attribution, in.Evidence, in.TermsURL, in.confirmed(), now); err != nil {
		return 0, err
	}
	if err := core.Audit(ctx, tx, adminID, "license.create", "license", id, nil, in); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// UpdateLicense 는 원천의 사용 범위를 바꾼다. 변경 전후 값을 기록하고, 공개 결과를 다시 계산하도록 작업을 남긴다.
func UpdateLicense(ctx context.Context, db *sqlx.DB, adminID, id int64, in LicenseInput, now time.Time) error {
	if err := in.Validate(); err != nil {
		return err
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var before License
	if err := tx.GetContext(ctx, &before, `SELECT `+licenseCols+` FROM source_licenses WHERE id = $1 FOR UPDATE`, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrLicenseNotFound
		}
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE source_licenses SET name=$2, allow_store=$3, allow_republish=$4, allow_rerank=$5, allow_ads=$6, ttl_seconds=$7,
		attribution=$8, evidence=$9, terms_url=$10, confirmed_on=$11, updated_at=$12 WHERE id=$1`,
		id, strings.TrimSpace(in.Name), in.AllowStore, in.AllowRepublish, in.AllowRerank, in.AllowAds, in.TTLSeconds, in.Attribution, in.Evidence, in.TermsURL, in.confirmed(), now); err != nil {
		return err
	}
	if err := core.Audit(ctx, tx, adminID, "license.update", "license", id, before, in); err != nil {
		return err
	}
	if err := core.Enqueue(ctx, tx, "page.refresh", map[string]int64{"license_id": id}, now); err != nil {
		return err
	}
	return tx.Commit()
}

// RevokeLicense 는 원천 권한을 철회한다. 이 원천의 데이터는 즉시 공개·구매 링크에서 빠진다.
func RevokeLicense(ctx context.Context, db *sqlx.DB, adminID, id int64, reason string, now time.Time) error {
	if strings.TrimSpace(reason) == "" {
		return Invalid("철회 사유가 필요합니다")
	}
	return setRevoked(ctx, db, adminID, id, &now, reason, now)
}

// RestoreLicense 는 철회를 되돌린다.
func RestoreLicense(ctx context.Context, db *sqlx.DB, adminID, id int64, reason string, now time.Time) error {
	if strings.TrimSpace(reason) == "" {
		return Invalid("복구 사유가 필요합니다")
	}
	return setRevoked(ctx, db, adminID, id, nil, reason, now)
}

func setRevoked(ctx context.Context, db *sqlx.DB, adminID, id int64, at *time.Time, reason string, now time.Time) error {
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var before sql.NullTime
	if err := tx.GetContext(ctx, &before, `SELECT revoked_at FROM source_licenses WHERE id = $1 FOR UPDATE`, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrLicenseNotFound
		}
		return err
	}
	var v any
	if at != nil {
		v = *at
	}
	if _, err := tx.ExecContext(ctx, `UPDATE source_licenses SET revoked_at = $2, updated_at = $3 WHERE id = $1`, id, v, now); err != nil {
		return err
	}
	action := "license.restore"
	if at != nil {
		action = "license.revoke"
	}
	if err := core.Audit(ctx, tx, adminID, action, "license", id,
		map[string]any{"revoked": before.Valid}, map[string]any{"revoked": at != nil, "reason": reason}); err != nil {
		return err
	}
	if err := core.Enqueue(ctx, tx, "page.refresh", map[string]int64{"license_id": id}, now); err != nil {
		return err
	}
	return tx.Commit()
}
