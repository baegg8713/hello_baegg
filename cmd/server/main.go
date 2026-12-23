// Command server 는 검색 프록시 사이트 서버다.
//
// 사용법: server [serve|migrate|seed|create-admin|snapshot|healthcheck]
//
//	APP_ENV          development(기본) | production. production 에서는 seed 를 막고 약한 설정을 거부한다
//	DATABASE_URL     PostgreSQL 접속 문자열 (기본: 개발용 docker-compose DB, production 에서는 필수)
//	ADDR             수신 주소 (기본 :8080)
//	BASE_URL         공개 주소 (sitemap, canonical). production 에서는 https 여야 한다
//	COOKIE_SECURE    1 이면 쿠키에 Secure 속성 (production 에서는 필수)
//	AFFILIATE_ACTIVE 1 이면 제휴 안내 문구 사용(승인 후에만)
//	ADS_ACTIVE       1 이면 광고 실험 허용(광고 서비스 승인 후에만)
//	INDEXNOW_KEY     설정하면 결과 변경 시 IndexNow 알림 전송
//	RETENTION_DAYS   방문 기록 보관 일수(기본 180)
//	LOG_FORMAT       json | text (production 기본 json)
//	ADMIN_USER, ADMIN_PASSWORD  create-admin 과 seed 에서 운영자 계정을 만든다
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jmoiron/sqlx"

	"searchproxy/internal/catalog/unit"
	"searchproxy/internal/core"
	"searchproxy/internal/integration/indexnow"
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

func production() bool { return strings.EqualFold(os.Getenv("APP_ENV"), "production") }

func main() {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	if cmd == "healthcheck" {
		os.Exit(healthcheck())
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, cmd); err != nil {
		log.Fatal(err)
	}
}

// healthcheck 는 컨테이너 상태 확인용이다. 서버가 정상 응답하면 0 을 반환한다.
func healthcheck() int {
	addr := env("ADDR", ":8080")
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	c := http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://" + addr + "/api/healthz")
	if err != nil {
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}

// checkProduction 은 운영 환경에서 위험한 설정으로 시작하지 못하게 막는다.
func checkProduction() error {
	if !production() {
		return nil
	}
	var problems []string
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" || dsn == core.DefaultDSN {
		problems = append(problems, "DATABASE_URL 이 없거나 개발용 기본값입니다")
	} else if u, err := url.Parse(dsn); err == nil {
		if pw, _ := u.User.Password(); pw == "" || core.IsWeakSecret(pw) {
			problems = append(problems, "DATABASE_URL 의 비밀번호가 비어 있거나 약합니다")
		}
	}
	if os.Getenv("COOKIE_SECURE") != "1" {
		problems = append(problems, "COOKIE_SECURE=1 이 필요합니다")
	}
	if b := os.Getenv("BASE_URL"); !strings.HasPrefix(b, "https://") {
		problems = append(problems, "BASE_URL 은 https:// 로 시작해야 합니다")
	}
	if len(problems) > 0 {
		return fmt.Errorf("운영 환경 설정 오류: %s", strings.Join(problems, "; "))
	}
	return nil
}

func newLogger() *slog.Logger {
	format := env("LOG_FORMAT", map[bool]string{true: "json", false: "text"}[production()])
	if format == "json" {
		return slog.New(slog.NewJSONHandler(os.Stderr, nil))
	}
	return slog.New(slog.NewTextHandler(os.Stderr, nil))
}

func run(ctx context.Context, cmd string) error {
	if err := checkProduction(); err != nil {
		return err
	}
	if cmd == "seed" && production() {
		return errors.New("운영 환경(APP_ENV=production)에서는 가상 데이터를 입력할 수 없습니다")
	}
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

	if production() {
		if weak, err := core.WeakAdmins(ctx, db); err != nil {
			return err
		} else if len(weak) > 0 {
			return fmt.Errorf("운영 환경에서 기본·약한 비밀번호를 쓰는 운영자 계정이 있습니다: %s", strings.Join(weak, ", "))
		}
		var dev int
		if err := db.GetContext(ctx, &dev, `SELECT count(*) FROM sellers WHERE domain LIKE '%.example.test'`); err != nil {
			return err
		}
		if dev > 0 {
			return errors.New("운영 환경 DB 에 개발용 가상 데이터(example.test 판매처)가 있습니다")
		}
	}

	key := os.Getenv("INDEXNOW_KEY")
	base := env("BASE_URL", "")
	logger := newLogger()
	cfg := web.Config{
		BaseURL:         base,
		CookieSecure:    os.Getenv("COOKIE_SECURE") == "1",
		AffiliateActive: os.Getenv("AFFILIATE_ACTIVE") == "1",
		AdsActive:       os.Getenv("ADS_ACTIVE") == "1",
		IndexNowKey:     key,
		Logger:          logger,
	}
	if v, err := strconv.ParseInt(env("HOURLY_COST_WON", "15000"), 10, 64); err == nil {
		cfg.HourlyCostWon = v
	}
	if v, err := strconv.Atoi(env("RETENTION_DAYS", "180")); err == nil && v > 0 {
		cfg.Retention = time.Duration(v) * 24 * time.Hour
	}
	if key != "" && base != "" {
		cfg.IndexNowSend = indexnow.New(base, key, nil)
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
					logger.Error("작업 실행", "err", err.Error())
				}
				if err := srv.RefreshPages(ctx); err != nil {
					logger.Error("결과 갱신", "err", err.Error())
				}
				if err := srv.Maintain(ctx); err != nil {
					logger.Error("주기 작업", "err", err.Error())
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
	logger.Info("서버 시작", "addr", hs.Addr, "env", env("APP_ENV", "development"))
	if err := hs.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	logger.Info("서버 종료")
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
	if production() && (len(pass) < 12 || core.IsWeakSecret(pass)) {
		return errors.New("운영 환경의 운영자 비밀번호는 12자 이상이어야 하며 기본·약한 값은 쓸 수 없습니다")
	}
	if err := core.CreateAdmin(ctx, db, user, pass, true); err != nil {
		return err
	}
	log.Printf("운영자 계정 %q 를 저장했습니다", user)
	return nil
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
	e := pages.Engine{Units: unit.Default()}
	for _, p := range ps {
		in, err := pages.DefaultInput(p)
		if err != nil {
			return err
		}
		v, err := e.Evaluate(ctx, db, p, in, now)
		if err != nil {
			return err
		}
		fmt.Printf("%s %s ranked=%d excluded=%d\n", p.Path, v.Hash, len(v.Result.Ranked), len(v.Result.Excluded))
	}
	return nil
}
