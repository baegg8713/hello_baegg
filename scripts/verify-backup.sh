#!/usr/bin/env bash
# 백업 검증: 덤프를 스크래치 DB 에 복원한 뒤, 운영 DB 와 `server snapshot` 해시를 비교.
# 사용법: scripts/verify-backup.sh <dump>   (덤프는 최신 운영 상태와 가까워야 PASS)
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
if [ -f .env ]; then set -a; . ./.env; set +a; fi
DC=(docker compose -f compose.prod.yml)
DUMP="${1:?사용법: $0 <dump 파일>}"

"$ROOT/scripts/restore-prod.sh" "$DUMP"

# 비교 시점을 고정해 결정적 출력 확보
export SNAPSHOT_AT="${SNAPSHOT_AT:-2000-01-01T00:00:00Z}"
# 주의: POSTGRES_PASSWORD 는 URL 안전 문자(영숫자) 권장
scratch_url="postgres://app:${POSTGRES_PASSWORD}@db:5432/searchproxy_verify?sslmode=disable"

h_prod="$("${DC[@]}" run --rm -T -e SNAPSHOT_AT app snapshot | sha256sum | cut -d' ' -f1)"
h_scr="$("${DC[@]}" run --rm -T -e SNAPSHOT_AT -e DATABASE_URL="$scratch_url" app snapshot | sha256sum | cut -d' ' -f1)"
echo "prod   : $h_prod"
echo "scratch: $h_scr"
if [ "$h_prod" = "$h_scr" ]; then echo "PASS"; else echo "FAIL"; exit 1; fi
