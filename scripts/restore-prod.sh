#!/usr/bin/env bash
# 사용법:
#   scripts/restore-prod.sh <dump>               # 스크래치 DB(searchproxy_verify)로만 복원 (기본, 안전)
#   scripts/restore-prod.sh <dump> --in-place    # 운영 DB 덮어쓰기 (확인 'yes' 필요)
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
DC=(docker compose -f compose.prod.yml)
DUMP="${1:-}"; MODE="${2:-}"
[ -n "$DUMP" ] && [ -f "$DUMP" ] || { echo "사용법: $0 <dump 파일> [--in-place]" >&2; exit 2; }
case "$MODE" in ""|--in-place) ;; *) echo "알 수 없는 옵션: $MODE" >&2; exit 2;; esac

psql_db() { "${DC[@]}" exec -T db psql -U app -d postgres -v ON_ERROR_STOP=1 "$@"; }

restore_into() { # $1=대상 DB
  "${DC[@]}" exec -T db pg_restore -U app -d "$1" --no-owner --exit-on-error < "$DUMP"
}

# 항상 먼저 스크래치 DB 로 복원
psql_db -c "DROP DATABASE IF EXISTS searchproxy_verify;" -c "CREATE DATABASE searchproxy_verify;"
restore_into searchproxy_verify
echo "스크래치 DB searchproxy_verify 복원 완료."

if [ "$MODE" != "--in-place" ]; then
  echo "운영 DB 는 변경하지 않았습니다. (검증: scripts/verify-backup.sh)"
  exit 0
fi

echo "경고: 운영 DB 'searchproxy' 를 $DUMP 로 덮어씁니다. 현재 데이터는 사라집니다."
[ -t 0 ] || { echo "대화형 터미널이 필요합니다." >&2; exit 1; }
read -r -p "계속하려면 'yes' 입력: " ans
[ "$ans" = "yes" ] || { echo "취소됨"; exit 1; }

echo "앱 중지..."
"${DC[@]}" stop app
psql_db -c "DROP DATABASE searchproxy WITH (FORCE);" -c "CREATE DATABASE searchproxy;"
restore_into searchproxy
"${DC[@]}" start app
echo "운영 DB 복원 완료."
