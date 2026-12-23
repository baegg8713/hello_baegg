#!/usr/bin/env bash
# 운영 DB 백업 (pg_dump -Fc). cron 에서 사용 가능.
# 환경변수: BACKUP_DIR(기본 ./backups), BACKUP_KEEP_DAYS(기본 14). .env 가 있으면 읽는다.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
if [ -f .env ]; then set -a; . ./.env; set +a; fi
BACKUP_DIR="${BACKUP_DIR:-$ROOT/backups}"
KEEP="${BACKUP_KEEP_DAYS:-14}"
DC=(docker compose -f compose.prod.yml)

mkdir -p "$BACKUP_DIR"
chmod 700 "$BACKUP_DIR"
umask 077
out="$BACKUP_DIR/searchproxy_$(date +%Y%m%d_%H%M%S).dump"
tmp="$out.partial"
trap 'rm -f "$tmp"' EXIT

"${DC[@]}" exec -T db pg_dump -U app -d searchproxy -Fc > "$tmp"
[ -s "$tmp" ] || { echo "백업 파일이 비어 있음" >&2; exit 1; }
mv "$tmp" "$out"
trap - EXIT
echo "백업 완료: $out ($(du -h "$out" | cut -f1))"

# 보존기간 경과 파일 삭제
find "$BACKUP_DIR" -maxdepth 1 -name 'searchproxy_*.dump' -type f -mtime +"$KEEP" -print -delete
