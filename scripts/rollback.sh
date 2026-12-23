#!/usr/bin/env bash
# 직전 배포 이미지(searchproxy:previous)로 앱 롤백.
#
# 주의 (DB 마이그레이션): 마이그레이션은 forward-only 이다. 새 버전이 스키마를 바꿨고
# 이전 이미지와 호환되지 않으면 이 롤백만으로는 부족하다. 그 경우
#   scripts/restore-prod.sh <배포 전 백업.dump> --in-place
# 로 배포 전 백업(deploy.sh 가 자동 생성)을 복원할 것. (배포 이후 쌓인 데이터는 손실됨)
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
DC=(docker compose -f compose.prod.yml)

docker image inspect searchproxy:previous >/dev/null 2>&1 \
  || { echo "searchproxy:previous 이미지가 없습니다." >&2; exit 1; }
docker tag searchproxy:previous searchproxy:latest
export APP_IMAGE=searchproxy:latest
"${DC[@]}" up -d --no-build --force-recreate --wait app
echo "롤백 완료. 스키마 호환성 확인 필요 (docs/deployment.md 참고)."
