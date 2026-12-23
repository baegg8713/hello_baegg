# 검색 프록시 사이트 (개발 결과)

배송비·필수 비용을 포함한 **결제 총액**으로 판매처를 비교하는 사이트. 기획서(`기획.md` v0.5)의 M0 + M1(작업 01~15)을 구현했다. 결제는 판매처에서 진행한다.

## 구현 범위

| 작업 | 상태 | 위치 |
|---|---|---|
| 01 Go·chi·sqlx·PostgreSQL 18·Compose·run 스크립트 | 완료 | `docker-compose.yml`, `scripts/run.sh`, `cmd/server` |
| 02 DB 스키마·가상 데이터 | 완료 | `migrations/0001_init.sql`, `internal/seed` |
| 03 계산 함수와 표 기반 테스트 | 완료 | `internal/compare` |
| 04 원천 권한·재고·유효 시간·필수 비용 검사 | 완료 | `compare.Eligible`, `internal/offer` |
| 05 운영자 인증·상품 등록·재확인·판매 중지 | 완료 | `internal/core`, `internal/web/admin.go` |
| 06 비교 페이지(JS 없이 동작) | 완료 | `internal/web/public.go`, `templates/compare.html` |
| 07 판매처 이동·유입 측정 | 완료 | `GET /go/{id}`, `internal/web/bots.go` |
| 08 질문 설정·가전·예산 계산·발행 | 완료 | `internal/pages` |
| 09 홈·상품군 목록·계산 방법·제휴 표시·개인정보 | 완료 | `templates/` |
| 10 sitemap·RSS·IndexNow·캐시·봇 구분 | 완료 | `internal/web/seo.go`, `cache.go` |
| 11 배포·복구 | 일부 | 백업·복구·복구 후 결과 비교 완료. **Dockerfile 없음** |
| 12~15 재확인 대기열, 대시보드·경고, JSON-LD, 주간 보고서 | 완료 | `internal/web/ops.go` |

제외: 작업 16~18(M2). 외부 승인(검색 도구, 제휴·광고)과 실제 원천 데이터는 가상 데이터·stub으로 대체했다.

## 실행

```bash
export ADMIN_USER=ops ADMIN_PASSWORD='바꿔서-사용'   # 운영자 계정
scripts/run.sh seed      # DB 기동 + 마이그레이션 + 가상 데이터 + 운영자 생성
scripts/run.sh serve     # http://localhost:8080
scripts/run.sh test      # go vet + 전체 테스트
scripts/run.sh restore-check   # 백업 → 복구 → 같은 결과인지 비교
```

`scripts/run.sh` 명령: `up`, `reset`, `migrate`, `seed`, `serve`, `test`, `backup`, `restore`, `restore-check`.

환경 변수: `DATABASE_URL`, `ADDR`(기본 `:8080`), `BASE_URL`, `COOKIE_SECURE=1`, `AFFILIATE_ACTIVE=1`(제휴 승인 후에만), `INDEXNOW_KEY`, `HOURLY_COST_WON`.

## 구조

```
cmd/server          서버 진입점 (serve, migrate, seed, create-admin, snapshot)
migrations/         순번 SQL (정책은 덮어쓰지 않고 버전 추가)
internal/compare    순수 계산: 결제 총액, 순위, 예산 내 최대 용량 (DB·네트워크 없음)
internal/offer      판매 조건 조회, 후보 변환, 트랜잭션 재확인
internal/pages      질문 설정, 입력 검증, 결과 계산, 공개·갱신
internal/core       DB 연결, 마이그레이션, 운영자 인증(세션·CSRF), 작업 실행기(재시도)
internal/web        HTTP 핸들러, 템플릿, 캐시, 봇 구분, SEO, 운영 화면
internal/seed       개발·테스트용 가상 데이터
```

## 주요 경로

| 경로 | 설명 |
|---|---|
| `GET /compare/{상품군}/{질문}` | 비교 페이지. `min_l`, `max_won`, `bottles`, `budget_won` 으로 조건 변경 |
| `GET /go/{offer_id}` | 상태 재확인 후 등록된 판매처로 302. 불가하면 410 + 재비교 링크 |
| `POST /api/price-reports` | 가격 오류 신고 (중복 방지, IP당 시간당 10건) |
| `POST /api/admin/offers/{id}/verify` | 재확인·수정 (JSON, CSRF 필요) |
| `POST /api/admin/offers` | 상품·규격·판매 조건 등록 |
| `POST /api/admin/pages/{id}/publish` | 질문 공개·비공개 (`{"publish": false}`) |
| `/admin`, `/admin/queue`, `/admin/report` | 운영 화면, 재확인 대기열, 주간 보고서 |
| `/robots.txt`, `/sitemap.xml`, `/rss.xml`, `/api/healthz` | 노출·상태 확인 |

## 계산 규칙 요약

- 결제 총액 = 상품 가격 × 묶음 수 + 배송비 + 필수 옵션비 + 설치·수거비. 금액은 원 단위 정수, 곱셈 오버플로는 해당 후보 제외.
- 배송비: 주문당 고정비, 묶음당, 상자당, 무료배송 기준. 기준을 채우려고 더 사는 편이 싸면 그 수량을 선택한다.
- 미확인 비용은 NULL이며 무료(0)와 구분한다. 미확인이면 후보에서 제외하고 사유를 표시한다.
- 제외: 품절, 필수 비용 미확인, 유효 시간 경과(정확히 만료 시각 포함), 조건 불일치, 권한 철회, 재고 부족, 예산 초과.
- 순위: 총액 → 판매처 수 → 가장 오래된 확인 시각이 최근인 순 → 판매 조건 ID. 제휴·수수료는 입력에 없다.
- 생수는 최대 두 판매처 조합, 가전은 한 판매처 한 대. 판매처당 최대 5,000묶음까지 계산한다.
- 권한이 철회된 데이터는 HTML·JSON-LD·구매 링크 어디에도 남기지 않는다.

## 알려진 한계

- Dockerfile, 실제 브라우저·모바일 확인은 하지 못했다(환경에 Chrome 없음).
- 판매처당 판매 조건 하나로만 조합을 계산한다. 같은 판매자의 묶음배송 그룹 계산은 미구현.
- 방문·이동 식별자의 보관 기간은 공개 전 확정해야 하며, 현재 개인정보 안내에 "확정 예정"으로 적혀 있다.
- 시드 운영자 비밀번호는 개발용이다. 배포 전 반드시 바꾼다.

## 테스트

`go test ./...` — 계산 단위 테스트(완전 탐색 대조 포함)와 임시 DB를 만드는 통합 테스트(1주차 시연 시나리오, 캐시 만료, 권한 철회, 감사 로그, 봇 제외, sitemap·JSON-LD 일치 등). DB 연결이 없으면 통합 테스트는 건너뛴다.
