package core

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jmoiron/sqlx"

	"searchproxy/migrations"
)

// DefaultDSN 은 docker-compose 의 개발용 DB 접속 문자열이다.
const DefaultDSN = "postgres://app:app@127.0.0.1:5432/searchproxy?sslmode=disable"

// DSN 은 DATABASE_URL 환경 변수 또는 개발용 기본값을 반환한다.
func DSN() string {
	if v := os.Getenv("DATABASE_URL"); v != "" {
		return v
	}
	return DefaultDSN
}

// NewTestDB 는 테스트마다 임시 데이터베이스를 만들고 마이그레이션을 적용한다.
func NewTestDB(t *testing.T) *sqlx.DB {
	t.Helper()
	ctx := context.Background()
	admin, err := Open(ctx, DSN())
	if err != nil {
		// CI 에서는 DB 연결 실패가 조용히 건너뛰어지지 않도록 REQUIRE_DB=1 로 실패 처리한다.
		if os.Getenv("REQUIRE_DB") == "1" {
			t.Fatalf("REQUIRE_DB=1 이지만 DB 에 연결할 수 없습니다: %v", err)
		}
		t.Skipf("DB 에 연결할 수 없어 통합 테스트를 건너뜁니다: %v", err)
	}
	name := fmt.Sprintf("test_%d", time.Now().UnixNano())
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+name); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	var base string
	if err := admin.GetContext(ctx, &base, `SELECT current_database()`); err != nil {
		t.Fatal(err)
	}
	dsn := replaceDB(DSN(), name)
	db, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, db, migrations.FS); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Close()
		admin.ExecContext(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		admin.Close()
	})
	return db
}
