package core

import (
	"context"
	"testing"
	"time"
)

func TestWeakAdminsAndSessionExpiry(t *testing.T) {
	db := NewTestDB(t)
	ctx := context.Background()
	if err := CreateAdmin(ctx, db, "weak", "changeme", true); err != nil {
		t.Fatal(err)
	}
	if err := CreateAdmin(ctx, db, "strong", "Zq9-long-enough-secret", true); err != nil {
		t.Fatal(err)
	}
	weak, err := WeakAdmins(ctx, db)
	if err != nil || len(weak) != 1 || weak[0] != "weak" {
		t.Fatalf("%v %v", weak, err)
	}
	if err := CreateAdmin(ctx, db, "x", "short", true); err == nil {
		t.Fatal("8자 미만 비밀번호는 거부")
	}
	if !IsWeakSecret("Password") && IsWeakSecret("Zq9-long-enough-secret") {
		t.Fatal("판별")
	}
	now := time.Now()
	tok, err := Login(ctx, db, "strong", "Zq9-long-enough-secret", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SessionAdmin(ctx, db, tok, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := SessionAdmin(ctx, db, tok, now.Add(SessionTTL+time.Second)); err == nil {
		t.Fatal("만료된 세션")
	}
	if _, err := SessionAdmin(ctx, db, tok, now); err == nil {
		t.Fatal("만료 확인 뒤 세션이 삭제되어야 함")
	}
	if _, err := Login(ctx, db, "strong", "wrong-password-x", now); err != ErrBadCredentials {
		t.Fatal(err)
	}
	if _, err := Login(ctx, db, "nobody", "Zq9-long-enough-secret", now); err != ErrBadCredentials {
		t.Fatal(err)
	}
}
