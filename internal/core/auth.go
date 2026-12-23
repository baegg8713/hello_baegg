package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"
	"golang.org/x/crypto/bcrypt"
)

// SessionTTL 은 운영자 세션 유지 시간이다.
const SessionTTL = 8 * time.Hour

var (
	ErrBadCredentials = errors.New("아이디 또는 비밀번호가 올바르지 않습니다")
	ErrNoSession      = errors.New("로그인이 필요합니다")
	ErrReadOnly       = errors.New("쓰기 권한이 없습니다")
	ErrBadCSRF        = errors.New("요청을 확인할 수 없습니다")
)

// Admin 은 로그인한 운영자다.
type Admin struct {
	ID       int64  `db:"id"`
	Username string `db:"username"`
	CanWrite bool   `db:"can_write"`
	CSRF     string `db:"csrf_token"`
}

// CreateAdmin 은 운영자 계정을 만들거나 비밀번호를 갱신한다.
func CreateAdmin(ctx context.Context, db *sqlx.DB, username, password string, canWrite bool) error {
	if len(password) < 8 {
		return errors.New("비밀번호는 8자 이상이어야 합니다")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `INSERT INTO admins (username, password_hash, can_write) VALUES ($1,$2,$3)
		ON CONFLICT (username) DO UPDATE SET password_hash = EXCLUDED.password_hash, can_write = EXCLUDED.can_write`,
		username, string(hash), canWrite)
	return err
}

func hashToken(t string) []byte {
	h := sha256.Sum256([]byte(t))
	return h[:]
}

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// dummyHash 는 존재하지 않는 계정에서도 같은 비용으로 비교해 계정 존재 여부 노출을 줄인다.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("dummy-password"), bcrypt.DefaultCost)

// Login 은 비밀번호를 검증하고 세션 토큰을 발급한다.
func Login(ctx context.Context, db *sqlx.DB, username, password string, now time.Time) (string, error) {
	var a struct {
		ID   int64  `db:"id"`
		Hash string `db:"password_hash"`
	}
	err := db.GetContext(ctx, &a, `SELECT id, password_hash FROM admins WHERE username = $1`, username)
	if errors.Is(err, sql.ErrNoRows) {
		bcrypt.CompareHashAndPassword(dummyHash, []byte(password))
		return "", ErrBadCredentials
	}
	if err != nil {
		return "", err
	}
	if bcrypt.CompareHashAndPassword([]byte(a.Hash), []byte(password)) != nil {
		return "", ErrBadCredentials
	}
	token, err := randomToken()
	if err != nil {
		return "", err
	}
	csrf, err := randomToken()
	if err != nil {
		return "", err
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO admin_sessions (token_hash, admin_id, csrf_token, expires_at) VALUES ($1,$2,$3,$4)`,
		hashToken(token), a.ID, csrf, now.Add(SessionTTL)); err != nil {
		return "", err
	}
	return token, nil
}

// SessionAdmin 은 토큰에 해당하는 운영자를 반환한다. 만료된 세션은 삭제한다.
func SessionAdmin(ctx context.Context, db *sqlx.DB, token string, now time.Time) (Admin, error) {
	if token == "" {
		return Admin{}, ErrNoSession
	}
	var a Admin
	var exp time.Time
	row := db.QueryRowxContext(ctx, `SELECT a.id, a.username, a.can_write, s.csrf_token, s.expires_at
		FROM admin_sessions s JOIN admins a ON a.id = s.admin_id WHERE s.token_hash = $1`, hashToken(token))
	if err := row.Scan(&a.ID, &a.Username, &a.CanWrite, &a.CSRF, &exp); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Admin{}, ErrNoSession
		}
		return Admin{}, err
	}
	if !now.Before(exp) {
		db.ExecContext(ctx, `DELETE FROM admin_sessions WHERE token_hash = $1`, hashToken(token))
		return Admin{}, ErrNoSession
	}
	return a, nil
}

// Logout 은 세션을 삭제한다.
func Logout(ctx context.Context, db *sqlx.DB, token string) {
	db.ExecContext(ctx, `DELETE FROM admin_sessions WHERE token_hash = $1`, hashToken(token))
}

// CheckCSRF 는 세션의 토큰과 요청 토큰을 상수 시간으로 비교한다.
func (a Admin) CheckCSRF(got string) error {
	if a.CSRF == "" || subtle.ConstantTimeCompare([]byte(a.CSRF), []byte(got)) != 1 {
		return ErrBadCSRF
	}
	return nil
}

// weakSecrets 는 운영 환경에서 쓰면 안 되는 기본·약한 비밀번호 목록이다(개발 문서와 테스트에서 쓰는 값 포함).
var weakSecrets = []string{"app", "password", "changeme", "admin", "admin1234", "12345678", "123456789012", "correct-horse-battery",
	"viewer-password-1", "postgres", "secret", "dummy-password", "qwerty123456"}

// IsWeakSecret 은 비밀번호가 알려진 약한 값이거나 너무 짧은지 판단한다(대소문자 무시).
func IsWeakSecret(s string) bool {
	l := strings.ToLower(s)
	for _, w := range weakSecrets {
		if l == w {
			return true
		}
	}
	return len(s) < 8
}

// WeakAdmins 는 알려진 약한 비밀번호를 쓰는 운영자 계정 이름을 반환한다.
func WeakAdmins(ctx context.Context, db *sqlx.DB) ([]string, error) {
	var rows []struct {
		Username string `db:"username"`
		Hash     string `db:"password_hash"`
	}
	if err := db.SelectContext(ctx, &rows, `SELECT username, password_hash FROM admins`); err != nil {
		return nil, err
	}
	var weak []string
	for _, r := range rows {
		for _, w := range weakSecrets {
			if bcrypt.CompareHashAndPassword([]byte(r.Hash), []byte(w)) == nil {
				weak = append(weak, r.Username)
				break
			}
		}
	}
	return weak, nil
}
