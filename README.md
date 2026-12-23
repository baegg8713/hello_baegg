# 검색 프록시 사이트

배송비·필수 비용을 포함한 **결제 총액**으로 판매 조건을 비교하고 판매처로 이동시키는 상품 비교 플랫폼. 생수·세탁기로 시작했고, 상품군에 종속되지 않는 구조(v0.6)로 휴지·SSD 같은 상품군을 운영자 설정만으로 추가할 수 있다. 결제는 판매처에서 진행한다.

상세 문서는 `docs/`: [architecture](docs/architecture.md) · [database-schema](docs/database-schema.md) · [comparison-algorithm](docs/comparison-algorithm.md) · [category-extension-guide](docs/category-extension-guide.md) · [api](docs/api.md) · [benchmark](docs/benchmark.md) · [testing](docs/testing.md) · [deployment](docs/deployment.md) · [operations](docs/operations.md) · [remaining-tasks](docs/remaining-tasks.md) · [development-plan-v0.6](docs/development-plan-v0.6.md)

## 실행

```bash
export ADMIN_USER=ops ADMIN_PASSWORD='바꿔서-사용'   # 개발용 운영자
scripts/run.sh seed      # DB(PostgreSQL 18) 기동 + 마이그레이션 + 가상 데이터 + 운영자
scripts/run.sh serve     # http://localhost:8080  (운영 화면 /admin)
scripts/run.sh test      # go vet + go test ./...
scripts/run.sh restore-check   # 백업 → 복구 → 같은 결과인지 비교
```
운영 배포는 `docs/deployment.md`(`APP_ENV=production` 에서는 약한 설정과 `seed` 를 거부한다).

## 현재 구현 상태 (v0.6)

| 영역 | 내용 |
|---|---|
| 상품군 범용화 | 속성 정의·단위·질문 설정으로 상품군 추가(코드 변경 없음). 계산기 4종 레지스트리 |
| 계산 | 묶음배송 그룹, 지역·무게·상자·무료배송 기준, 판매처별 부가 비용, 호환 근거, 최대 2판매처 조합, 파레토 프런티어 최적화 |
| 데이터 관리 | 원천 권한(저장·재게시·재정렬·광고·철회), 배송 정책 버전, 가격 확인 이력, 변경 이력, 운영자 화면·API |
| 공개 | 서버 렌더링 HTML(JS 불필요), 공개 JSON API + OpenAPI, 구매 링크 재검증, sitemap·RSS·JSON-LD·IndexNow |
| 운영·사업성 | 방문 세션·유입 분류, 대시보드·CSV, 제휴·정산, 광고 실험, AI 노출 시험, 상품 피드·매칭·동기화 |

실제 구현 여부의 기준은 이 README 가 아니라 소스와 테스트다. 작업별 근거와 한계는 `docs/remaining-tasks.md`.

## 알아 둘 점
- 결과는 가상 데이터로 검증했다. 실제 원천 데이터, 제휴·광고 승인, 검색 도구 소유 확인은 외부 승인이 필요해 포함하지 않았다.
- Playwright 브라우저 테스트(`e2e/`)는 작성만 했고 실행하지 못했다(이 개발 환경에서 브라우저를 받을 수 없었다). `docs/testing.md`.
- v0.5 데이터는 마이그레이션 0002~0009 가 변환한다(`core/migrate_test.go` 로 검증). 폐기 예정 컬럼은 호환을 위해 남겨 두었다.

## 환경 변수
| 변수 | 설명 |
|---|---|
| `APP_ENV` | `development`(기본) / `production`. production 은 약한 DB·운영자 비밀번호, 개발 DB 주소, Secure 쿠키 누락, http 주소, `seed` 를 거부한다 |
| `DATABASE_URL` | PostgreSQL 접속 문자열(개발 기본값은 compose DB) |
| `ADDR`, `BASE_URL`, `COOKIE_SECURE` | 수신 주소, 공개 주소(https), Secure 쿠키(`1`) |
| `AFFILIATE_ACTIVE`, `ADS_ACTIVE` | 제휴·광고 승인 후에만 `1`. 기본 `0`(수수료·광고 없음, 광고 실험 시작 불가) |
| `RETENTION_DAYS` | 방문 기록 보관 일수(기본 180) |
| `INDEXNOW_KEY`, `HOURLY_COST_WON`, `LOG_FORMAT` | IndexNow 키, 검수 시간당 비용, `json`/`text` |
| `ADMIN_USER`, `ADMIN_PASSWORD` | `create-admin`/`seed` 에서만 사용 |
| `REQUIRE_DB` | 테스트에서 `1` 이면 DB 가 없을 때 건너뛰지 않고 실패 |

전체 목록은 `.env.example`.

## 알려진 한계
- 서버 한 대 전제: 캐시가 프로세스 메모리라 여러 대로 늘리려면 무효화 방식을 바꿔야 한다.
- 판매처 3곳 이상 조합은 지원하지 않는다(질문 설정 `max_sellers` 는 1~2).
- 오프사이트 백업, 모니터링·알림, 실서버 배포는 구성하지 않았다.

## 구조
```
cmd/server        서버 진입점 (serve | migrate | seed | create-admin | snapshot | healthcheck)
migrations/       순번 SQL (기존 파일은 수정하지 않는다)
internal/core     DB·마이그레이션·인증·감사·작업·페이지네이션
internal/catalog  상품군·속성·단위·상품·규격
internal/offer    원천·판매처·배송 정책·부가 비용·등록·재확인·계산 입력 변환
internal/compare  순수 계산(레지스트리, 계산기, 적격성, 주문 그룹, 프런티어)
internal/pages    질문 설정·입력·평가·발행
internal/growth   분석·제휴·수익·실험·AI 시험·대시보드
internal/integration  feed(수집·매칭·동기화), indexnow
internal/web      HTTP 핸들러·템플릿·캐시·SEO
e2e/              Playwright (미실행)
```
