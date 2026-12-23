# 운영 런북

## 환경 변수와 비밀 관리
- `.env.example` 참고. 실제 `.env` 는 `chmod 600`, git 커밋 금지(.gitignore 처리됨).
- 비밀(POSTGRES_PASSWORD, ADMIN_PASSWORD, INDEXNOW_KEY)은 채팅/이슈/로그에 붙이지 않습니다. 유출 시 즉시 교체:
  DB 비밀번호 변경은 `ALTER USER app PASSWORD '...'` 후 `.env` 의 두 곳(POSTGRES_PASSWORD, DATABASE_URL) 수정 및 app 재생성.
- `ADMIN_PASSWORD` 는 `create-admin` 실행 시에만 사용하고 `.env` 에서 제거합니다.

## 운영 안전 규칙
- `APP_ENV=production` 에서는 기본/약한 자격증명이면 서버가 시작을 거부합니다.
- production 에서 `seed` 는 비활성화됩니다.
- `deploy.sh` 는 POSTGRES_PASSWORD 가 비었거나 `changeme`/`app`/`password`/16자 미만이면 중단합니다.
- DB 는 호스트 포트에 노출되지 않으며, 앱은 caddy 를 통해서만 접근됩니다.
- 복원은 기본적으로 스크래치 DB(`searchproxy_verify`)로만 수행. 운영 덮어쓰기는 `--in-place` + `yes` 확인 필요.

## 로그
- `LOG_FORMAT=json` 권장. `docker compose -f compose.prod.yml logs -f app caddy`
- 기대 사항: 비밀번호, 토큰, 쿠키, 세션 ID, `Authorization` 헤더, PII 가 포함될 수 있는 전체 쿼리스트링은 로그에 남기지 않음(마스킹 또는 경로만 기록).
  주기적으로 `docker compose logs | grep -iE 'password|token|cookie|authorization'` 로 점검하세요.
- Caddy 접근 로그는 stdout JSON. Caddy 로그의 URI 에는 쿼리스트링이 포함될 수 있으므로, 민감 파라미터가 있다면 Caddyfile 에서 `log_append`/필터로 제거하세요.
- Docker 로그 로테이션: `/etc/docker/daemon.json` 에 `{"log-driver":"json-file","log-opts":{"max-size":"10m","max-file":"5"}}` 설정 권장.

## 백업 (cron 예시)
```cron
# 매일 03:15 백업. BACKUP_DIR/BACKUP_KEEP_DAYS 는 .env 에서 읽음
15 3 * * * cd /opt/searchproxy && scripts/backup.sh >> /var/log/searchproxy-backup.log 2>&1
```
- 덤프는 `pg_dump -Fc`, 파일명 `searchproxy_YYYYmmdd_HHMMSS.dump`, 권한 600.
- 같은 서버 디스크에만 두면 장애 시 함께 사라집니다. 오프사이트 복사는 별도로 구성하세요(미구성 상태).

## 복원 훈련 (정기 수행 권장)
```bash
scripts/verify-backup.sh backups/<최신>.dump
```
스크래치 DB 에 복원 후 `server snapshot` 해시(고정 `SNAPSHOT_AT`)를 운영 DB 와 비교하여 PASS/FAIL 출력. 덤프 이후 데이터가 변경되었다면 FAIL 이 날 수 있으니 직전 백업으로 확인하세요.

실제 복원:
```bash
scripts/restore-prod.sh backups/<파일>.dump            # 스크래치로만
scripts/restore-prod.sh backups/<파일>.dump --in-place # 운영 덮어쓰기 (yes 확인)
```

## 롤백
`docs/deployment.md` 의 롤백 절차 참고 (`scripts/rollback.sh`; 마이그레이션 forward-only 주의).

## 점검 명령
```bash
docker compose -f compose.prod.yml ps
docker compose -f compose.prod.yml logs --tail=100 app
docker compose -f compose.prod.yml exec app /server healthcheck
```

## 하지 않은 것
실제 서버 프로비저닝, 유료 서비스 가입, 모니터링/알림, 오프사이트 백업은 구성되어 있지 않습니다.
