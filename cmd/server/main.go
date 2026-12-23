// Command server 는 검색 프록시 사이트 서버다.
//
// 사용법: server [serve|migrate|seed|create-admin]
//
//	DATABASE_URL   PostgreSQL 접속 문자열 (기본: 개발용 docker-compose DB)
//	ADDR           수신 주소 (기본 :8080)
//	BASE_URL       공개 주소 (sitemap, canonical)
//	COOKIE_SECURE  1 이면 쿠키에 Secure 속성
//	AFFILIATE_ACTIVE 1 이면 제휴 안내 문구 사용(승인 후에만)
//	INDEXNOW_KEY   설정하면 결과 변경 시 IndexNow 알림 전송
//	ADMIN_USER, ADMIN_PASSWORD  create-admin 과 seed 에서 운영자 계정을 만든다
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/jmoiron/sqlx"

	"searchproxy/internal/core"
	"searchproxy/internal/pages"
	"searchproxy/internal/seed"
	"searchproxy/internal/web"
	"searchproxy/migrations"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, cmd); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, cmd string) error {
	db, err := core.Open(ctx, core.DSN())
	if err != nil {
		return fmt.Errorf("DB 연결: %w", err)
	}
	defer db.Close()
	if err := core.Migrate(ctx, db, migrations.FS); err != nil {
		return err
	}
	switch cmd {
	case "migrate":
		log.Println("마이그레이션 완료")
		return nil
	case "seed":
		if _, err := seed.Run(ctx, db, time.Now()); err != nil {
			return err
		}
		log.Println("가상 데이터 입력 완료")
		return createAdminFromEnv(ctx, db, false)
	case "create-admin":
		return createAdminFromEnv(ctx, db, true)
	case "snapshot":
		// 공개 질문의 기본 결과 해시를 출력한다. 백업 복구 뒤 같은 결과인지 비교하는 데 쓴다.
		return snapshot(ctx, db)
	case "serve":
	default:
		return fmt.Errorf("알 수 없는 명령: %s", cmd)
	}

	key := os.Getenv("INDEXNOW_KEY")
	base := env("BASE_URL", "")
	cfg := web.Config{
		BaseURL:         base,
		CookieSecure:    os.Getenv("COOKIE_SECURE") == "1",
		AffiliateActive: os.Getenv("AFFILIATE_ACTIVE") == "1",
		IndexNowKey:     key,
	}
	if v, err := strconv.ParseInt(env("HOURLY_COST_WON", "15000"), 10, 64); err == nil {
		cfg.HourlyCostWon = v
	}
	if key != "" && base != "" {
		cfg.IndexNowSend = indexNow(base, key)
	}
	srv, err := web.New(db, cfg)
	if err != nil {
		return err
	}

	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				// 가격 변경이 없어도 유효 시간이 지나면 결과가 바뀌므로 매번 재계산한다.
				if _, err := srv.RunJobs(ctx); err != nil {
					log.Printf("작업 실행: %v", err)
				}
				if err := srv.RefreshPages(ctx); err != nil {
					log.Printf("결과 갱신: %v", err)
				}
			}
		}
	}()

	hs := &http.Server{
		Addr:              env("ADDR", ":8080"),
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		hs.Shutdown(sctx)
	}()
	log.Printf("서버 시작 %s", hs.Addr)
	if err := hs.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func createAdminFromEnv(ctx context.Context, db *sqlx.DB, required bool) error {
	user, pass := os.Getenv("ADMIN_USER"), os.Getenv("ADMIN_PASSWORD")
	if user == "" || pass == "" {
		if required {
			return errors.New("ADMIN_USER 와 ADMIN_PASSWORD 환경 변수가 필요합니다")
		}
		return nil
	}
	if err := core.CreateAdmin(ctx, db, user, pass, true); err != nil {
		return err
	}
	log.Printf("운영자 계정 %q 를 저장했습니다", user)
	return nil
}

func indexNow(base, key string) func(context.Context, []string) error {
	u, _ := url.Parse(base)
	return func(ctx context.Context, urls []string) error {
		body, _ := json.Marshal(map[string]any{"host": u.Host, "key": key, "keyLocation": base + "/" + key + ".txt", "urlList": urls})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.indexnow.org/indexnow", bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 300 {
			return fmt.Errorf("IndexNow 응답 %d", resp.StatusCode)
		}
		return nil
	}
}

func snapshot(ctx context.Context, db *sqlx.DB) error {
	ps, err := pages.ListPages(ctx, db, true)
	if err != nil {
		return err
	}
	now := time.Now()
	if v := os.Getenv("SNAPSHOT_AT"); v != "" {
		if now, err = time.Parse(time.RFC3339, v); err != nil {
			return err
		}
	}
	for _, p := range ps {
		in, err := pages.DefaultInput(p)
		if err != nil {
			return err
		}
		v, err := pages.Evaluate(ctx, db, p, in, now)
		if err != nil {
			return err
		}
		fmt.Printf("%s %s ranked=%d excluded=%d\n", p.Path, v.Hash, len(v.Result.Ranked), len(v.Result.Excluded))
	}
	return nil
}
