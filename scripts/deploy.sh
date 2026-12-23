#!/usr/bin/env bash
# 운영 배포. 순서:
#   1) 사전 점검(.env, APP_ENV, 비밀번호 강도)
#   2) 현재 이미지를 :previous 로 태깅
#   3) db 기동 -> 배포 전 백업
#   4) 새 이미지 빌드 (:<sha|timestamp>, :latest)
#   5) 새 이미지로 migrate (트래픽은 아직 이전 앱이 처리 중)
#   6) 전체 up -d --wait (앱 교체, caddy)
#   7) 스모크 체크. 실패 시 롤백 안내
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
DC=(docker compose -f compose.prod.yml)

[ -f .env ] || { echo ".env 가 없습니다 (.env.example 참고)" >&2; exit 1; }
set -a; . ./.env; set +a
[ "${APP_ENV:-}" = "production" ] || { echo "APP_ENV=production 이어야 합니다." >&2; exit 1; }

pw="${POSTGRES_PASSWORD:-}"
case "$pw" in
  ""|changeme|app|password|CHANGE_ME*) echo "POSTGRES_PASSWORD 가 비었거나 약합니다." >&2; exit 1;;
esac
[ "${#pw}" -ge 16 ] || { echo "POSTGRES_PASSWORD 는 16자 이상이어야 합니다." >&2; exit 1; }

if [ -n "$(git rev-parse --short HEAD 2>/dev/null || true)" ]; then
  TAG="$(git rev-parse --short HEAD)"
else
  TAG="$(date +%Y%m%d%H%M%S)"
fi

rollback_hint() {
  echo "" >&2
  echo "배포 실패. 롤백: scripts/rollback.sh" >&2
  echo "스키마 비호환 시: scripts/restore-prod.sh <배포 전 백업.dump> --in-place" >&2
}
trap 'rc=$?; [ $rc -ne 0 ] && rollback_hint; exit $rc' EXIT

if docker image inspect searchproxy:latest >/dev/null 2>&1; then
  docker tag searchproxy:latest searchproxy:previous
fi

"${DC[@]}" up -d --wait db
"$ROOT/scripts/backup.sh"

docker build -t "searchproxy:$TAG" -t searchproxy:latest .
export APP_IMAGE="searchproxy:$TAG"

"${DC[@]}" run --rm -T app migrate
"${DC[@]}" up -d --no-build --wait

# 스모크 체크 (caddy 컨테이너에서 앱 헬스 + 외부 도메인 TLS)
"${DC[@]}" exec -T app /server healthcheck
"${DC[@]}" exec -T caddy wget -q -O /dev/null "http://app:8080/api/healthz"
echo "배포 완료: searchproxy:$TAG"
