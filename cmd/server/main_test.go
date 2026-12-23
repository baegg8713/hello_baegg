package main

import (
	"strings"
	"testing"
)

func TestCheckProduction(t *testing.T) {
	set := func(env map[string]string) {
		for _, k := range []string{"APP_ENV", "DATABASE_URL", "COOKIE_SECURE", "BASE_URL"} {
			t.Setenv(k, env[k])
		}
	}
	good := map[string]string{"APP_ENV": "production", "DATABASE_URL": "postgres://app:Zq9-long-enough-secret@db:5432/searchproxy?sslmode=disable", "COOKIE_SECURE": "1", "BASE_URL": "https://example.com"}
	set(good)
	if err := checkProduction(); err != nil {
		t.Fatalf("올바른 운영 설정이 거부됨: %v", err)
	}
	bad := map[string]map[string]string{
		"DB 주소 없음":     {"DATABASE_URL": ""},
		"개발용 기본 주소":    {"DATABASE_URL": "postgres://app:app@127.0.0.1:5432/searchproxy?sslmode=disable"},
		"약한 DB 비밀번호":   {"DATABASE_URL": "postgres://app:password@db:5432/x"},
		"비밀번호 없음":      {"DATABASE_URL": "postgres://app@db:5432/x"},
		"쿠키 Secure 없음": {"COOKIE_SECURE": ""},
		"http 주소":      {"BASE_URL": "http://example.com"},
		"주소 없음":        {"BASE_URL": ""},
	}
	for name, override := range bad {
		env := map[string]string{}
		for k, v := range good {
			env[k] = v
		}
		for k, v := range override {
			env[k] = v
		}
		set(env)
		err := checkProduction()
		if err == nil || !strings.Contains(err.Error(), "운영 환경 설정 오류") {
			t.Errorf("%s: 오류여야 함: %v", name, err)
		}
	}
	// 개발 환경에서는 검사하지 않는다.
	set(map[string]string{"APP_ENV": "development"})
	if err := checkProduction(); err != nil {
		t.Fatal(err)
	}
}

func TestSeedAndWeakAdminBlockedInProduction(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	t.Setenv("DATABASE_URL", "postgres://app:Zq9-long-enough-secret@127.0.0.1:1/x")
	t.Setenv("COOKIE_SECURE", "1")
	t.Setenv("BASE_URL", "https://example.com")
	if err := run(t.Context(), "seed"); err == nil || !strings.Contains(err.Error(), "가상 데이터를 입력할 수 없습니다") {
		t.Fatalf("운영 환경에서 seed 가 막혀야 함: %v", err)
	}
	t.Setenv("ADMIN_USER", "ops")
	for _, pw := range []string{"short", "correct-horse-battery", "changeme", "password"} {
		t.Setenv("ADMIN_PASSWORD", pw)
		if err := createAdminFromEnv(t.Context(), nil, true); err == nil {
			t.Errorf("운영 환경에서 약한 비밀번호 %q 가 허용됨", pw)
		}
	}
}
