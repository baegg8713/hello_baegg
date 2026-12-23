# 배포 런북

> 이 문서는 절차 안내입니다. 실제 서버 프로비저닝, 유료 서비스 가입, 도메인 구매는 **수행되지 않았습니다.**

## 구성
- `compose.prod.yml`: db(postgres:18, 호스트 포트 미노출), app(읽기전용 FS, cap_drop ALL), caddy(80/443, 자동 HTTPS)
- 앱은 caddy 를 통해서만 접근 가능(`expose` 만 사용).
- 개발용 `docker-compose.yml` 은 운영에 사용하지 않습니다.

## 최초 배포
1. 서버에 Docker / Docker Compose v2 설치, 방화벽에서 80/443(및 SSH)만 허용.
2. 도메인 A/AAAA 레코드를 서버 IP 로 설정 (TLS 발급 전제).
3. 저장소 clone 후 환경 파일 작성:
   ```bash
   cp .env.example .env && chmod 600 .env
   openssl rand -base64 24 | tr -d '=+/'   # POSTGRES_PASSWORD 및 DATABASE_URL 에 동일하게 반영
   ```
   `SITE_DOMAIN`, `ACME_EMAIL`, `BASE_URL`, `APP_ENV=production`, `COOKIE_SECURE=1` 설정.
4. `scripts/deploy.sh` 실행.
5. 관리자 계정 생성(1회):
   ```bash
   ADMIN_USER=admin ADMIN_PASSWORD='<강한 비밀번호>' \
     docker compose -f compose.prod.yml run --rm -e ADMIN_USER -e ADMIN_PASSWORD app create-admin
   ```
   이후 셸 히스토리/`.env` 에 비밀번호가 남지 않게 정리.
6. `https://<도메인>/api/healthz` 확인. (`seed` 는 production 에서 비활성)

## deploy.sh 순서
점검(.env, APP_ENV, 비밀번호 강도) -> `searchproxy:previous` 태깅 -> db 기동 -> **배포 전 백업** -> 이미지 빌드(`:<git sha>`, `:latest`) -> **새 이미지로 migrate (기존 앱이 계속 트래픽 처리)** -> `up -d --wait` 로 앱 교체 -> 스모크 체크.
주의: migrate 가 먼저 실행되므로 마이그레이션은 이전 앱 버전과도 호환되는(추가형) 변경이어야 무중단에 가깝습니다. 앱 교체 시 수 초의 재시작은 있을 수 있습니다.

## TLS
Caddy 가 Let's Encrypt 인증서를 자동 발급/갱신합니다. 인증서는 `caddy_data` 볼륨에 저장되므로 볼륨을 삭제하지 마세요(발급 한도 소진 위험). 80/443 이 외부에서 열려 있어야 합니다.

## 업그레이드
`git pull && scripts/deploy.sh`. PostgreSQL 메이저 업그레이드는 별도 절차(덤프 -> 새 볼륨 복원)가 필요하며 deploy.sh 범위 밖입니다.

## 롤백
1. `scripts/rollback.sh` — `searchproxy:previous` 를 `latest` 로 되돌리고 app 재생성.
2. 마이그레이션은 forward-only 입니다. 스키마가 이전 이미지와 호환되지 않으면:
   `scripts/restore-prod.sh backups/<배포 전 백업>.dump --in-place` (확인에 `yes` 입력). 배포 이후의 데이터는 손실됩니다.
3. 특정 버전으로 고정: `APP_IMAGE=searchproxy:<sha> docker compose -f compose.prod.yml up -d --no-build app`

## 수행하지 않은 것
- 실제 서버/클라우드 프로비저닝, 도메인/DNS, 유료 서비스(모니터링, 외부 백업 스토리지 등) 가입
- 이 문서의 스크립트/compose 의 실제 운영 환경 실행 (작성 시점에 실행하지 않음)
- 오프사이트 백업(별도 구성 필요)
