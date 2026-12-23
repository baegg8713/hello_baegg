#!/usr/bin/env bash
# 개발 환경 실행 스크립트. 사용법: scripts/run.sh <명령>
#   up             DB(PostgreSQL 18) 기동
#   reset          DB 볼륨을 지우고 처음부터 다시 기동
#   migrate        마이그레이션 적용
#   seed           가상 데이터 입력 (ADMIN_USER/ADMIN_PASSWORD 가 있으면 운영자도 생성)
#   serve          서버 기동 (DB 기동, 마이그레이션 포함)
#   test           전체 테스트 (DB 기동 포함)
#   backup [파일]  DB 백업
#   restore 파일   백업을 searchproxy_restore DB 로 복구
#   restore-check  백업 → 복구 → 같은 결과인지 비교
set -euo pipefail
cd "$(dirname "$0")/.."

export DATABASE_URL="${DATABASE_URL:-postgres://app:app@127.0.0.1:5432/searchproxy?sslmode=disable}"
RESTORE_URL="${RESTORE_URL:-postgres://app:app@127.0.0.1:5432/searchproxy_restore?sslmode=disable}"

db_up() { docker compose up -d --wait db; }
dbexec() { docker compose exec -T db "$@"; }

case "${1:-}" in
  up) db_up ;;
  reset)
    docker compose down -v
    db_up
    go run ./cmd/server migrate
    ;;
  migrate) db_up; go run ./cmd/server migrate ;;
  seed) db_up; go run ./cmd/server seed ;;
  serve) db_up; exec go run ./cmd/server serve ;;
  test) db_up; go vet ./... && go test ./... "${@:2}" ;;
  backup)
    db_up
    out="${2:-backup-$(date +%Y%m%d-%H%M%S).dump}"
    dbexec pg_dump -U app -Fc searchproxy > "$out"
    echo "백업: $out"
    ;;
  restore)
    [ -f "${2:-}" ] || { echo "사용법: $0 restore <백업 파일>"; exit 1; }
    db_up
    dbexec psql -U app -d postgres -v ON_ERROR_STOP=1 -c "DROP DATABASE IF EXISTS searchproxy_restore WITH (FORCE)" -c "CREATE DATABASE searchproxy_restore"
    dbexec pg_restore -U app -d searchproxy_restore --no-owner < "$2"
    echo "복구 완료: searchproxy_restore"
    ;;
  restore-check)
    tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT
    export SNAPSHOT_AT="${SNAPSHOT_AT:-$(date -u +%Y-%m-%dT%H:%M:%SZ)}"
    "$0" backup "$tmp/db.dump" >/dev/null
    "$0" restore "$tmp/db.dump" >/dev/null
    go run ./cmd/server snapshot > "$tmp/original.txt"
    DATABASE_URL="$RESTORE_URL" go run ./cmd/server snapshot > "$tmp/restored.txt"
    if [ ! -s "$tmp/original.txt" ]; then echo "공개 질문이 없어 비교할 수 없습니다"; exit 1; fi
    diff "$tmp/original.txt" "$tmp/restored.txt" && echo "복구 후 결과 동일 ($(wc -l < "$tmp/original.txt") 개 질문)"
    ;;
  *) sed -n '2,12p' "$0"; exit 1 ;;
esac
