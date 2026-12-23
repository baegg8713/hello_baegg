# 작업 진행 상태

상태: TODO / IN_PROGRESS / IMPLEMENTED(구현, 테스트 미완) / TESTED(구현 + 자동 테스트 통과) / BLOCKED
최종 확인: `go vet ./...`, `gofmt -l .`(출력 없음), `go test -race -count=1 ./...` 전 패키지 통과.

| 작업 | 상태 | 근거 | 비고 |
|---|---|---|---|
| Phase 1 분석·계획 | TESTED | `development-plan-v0.6.md`, 기준 테스트 | |
| TASK-19 원천 권한 | TESTED | `offer/license.go`, `web/admin_sources.go`, `TestLicense*`, `TestAdsDisabled*` | 저장·재게시·재정렬·광고·철회·유효 시간·근거·이력·캐시 무효화·링크 차단 |
| TASK-20 속성 구조 | TESTED | `catalog/attribute.go`, 0002, `TestAttributeValidation*` | 타입 컬럼 EAV 채택 이유는 `database-schema.md` |
| TASK-21 단위 변환 | TESTED | `catalog/unit` | GB≠GiB, 차원 차단, 정확 변환, 오버플로 |
| TASK-22 상품군 판별 | TESTED | `categories.product_type/required_policies`, 질문 `calculator` | `bundle_ml` NULL 추정 제거 |
| TASK-23 배송 정책 | TESTED | `offer/shipping.go`, 0003, `TestShippingPolicy*`, `TestRegion*` | 버전·지역·무게·기간·소유 FK |
| TASK-24 묶음배송 | TESTED | `compare/order.go`, `TestSameSellerBundledShipping`, `TestBundledShippingEndToEnd` | 판매처 조합 상한 2 유지(질문별 설정 `max_sellers`) |
| TASK-25 부가 비용 | TESTED | `offer_costs`, `variant_compat`, `TestPublishGating`, `TestModelInstall*` | 판매처별 비용, 호환 근거, 지역 일치 |
| TASK-26 계산 범용화 | TESTED | `compare/registry.go` 외 계산기 4종 | 지시서 6방식 매핑은 `comparison-algorithm.md` |
| TASK-27 성능 | TESTED | `frontier.go`, `docs/benchmark.md` | 실측 수치만 기록 |
| TASK-28 운영자 상품 관리 | TESTED(API·화면 렌더) | `web/admin_*.go`, `TestCatalogAdminAPI`, `TestAdminScreensRender` | 화면의 폼 동작은 API 와 같은 도메인 함수를 호출하며 사람 손으로 클릭해 확인하지는 못했다 |
| TASK-29 질문 관리 | TESTED | `pages/admin.go`, `TestPageManagement` | 생성·복제·수정·미리보기·발행·비공개·이력·발행 전 검증 |
| TASK-30 캐시·변경 | TESTED | `TestCacheInvalidationOnEveryDataChange`, `TestCacheKeyIgnoresArbitraryParams`, `TestWorksWithoutCache` | 브라우저·CDN 은 `no-cache`+ETag 재검증(이전 `max-age` 방식 폐기) |
| TASK-31 구매 링크 | TESTED | `web/go.go`, `TestGoKeepsConditionsAndValidates` | |
| TASK-32 운영 배포 구성 | IMPLEMENTED | Dockerfile, compose.prod.yml, Caddyfile, scripts/, docs/ | 이미지 빌드는 alpine 런타임으로만 확인(gcr.io 차단). 서버 프로비저닝·실제 배포는 하지 않음. 운영 위험 설정 차단은 `cmd/server` 테스트로 확인 |
| TASK-33 CI·테스트 | IMPLEMENTED | `.github/workflows/ci.yml`, `REQUIRE_DB`, `e2e/` | CI 워크플로는 GitHub 에서 실행해 보지 못했다. **Playwright 테스트는 한 번도 실행하지 못했다(BLOCKED: 브라우저 다운로드 차단).** 나머지 필수 테스트 항목은 `testing.md` 참고 |
| TASK-34 방문 세션·분석 | TESTED | `growth/analytics.go`, 0006, `TestSessionsAndSourceSeparation` 외 | 보관 기간·자동 삭제 포함 |
| TASK-35 운영 대시보드 | TESTED | `growth/dashboard.go`, `TestDashboardMetricsAndCSV` | 기간 조회·CSV |
| TASK-36 제휴·정산 | TESTED | `growth/affiliate.go`, 0007 | 승인 전 비활성, 중복 정산 방지. 실제 제휴사 연동은 없다(CSV 가져오기) |
| TASK-37 비교 API·OpenAPI | TESTED | `web/api.go`, `openapi.go` | 스키마와 응답·HTML 일치 테스트 |
| TASK-38 AI 노출 시험 | TESTED | `growth/aitest.go`, 0008 | 수동 입력·CSV |
| TASK-39 광고 실험 | TESTED | `growth/experiment.go` | 실제 광고 서비스 승인 전에는 시작 불가. 통계 검정은 하지 않음 |
| TASK-40 수집 구조 | TESTED | `integration/feed/pipeline.go` | 외부 API 실연동 없음, JSON·CSV·수동 입력만 |
| TASK-41 상품 매칭 | TESTED | `integration/feed/match.go` | 이름 유사만으로 확정하지 않음 |
| TASK-42 동기화 | TESTED | `TestFeedSyncSemantics` 외 | 전체·변경분, 불완전 목록·실패 ≠ 판매 종료, 멱등 |
| 범용성 검증(휴지·SSD) | TESTED | `web/extension_test.go` | Go 코드 변경 없음 |

## 남은 일 / 알려진 한계
1. 실제 브라우저(Playwright) 실행과 CI 워크플로 첫 실행.
2. 같은 판매 조건 목록이 수천 개가 되는 규모의 부하 시험은 하지 않았다(벤치마크만). 서버 캐시는 프로세스 메모리라 서버를 여러 대로 늘리려면 무효화 방식을 바꿔야 한다.
3. 판매처 3곳 이상 조합, 한 판매처 주문 그룹의 판매 조건이 매우 많은 경우(조합 상한 초과 시 근사)는 지원하지 않는다.
4. 오프사이트 백업, 모니터링·알림, 실제 서버 배포는 구성하지 않았다.
5. 외부 승인·실제 데이터가 필요한 항목: 제휴사 승인과 정산 파일 형식, 광고 서비스 승인, 판매처 API/피드 계약, 검색 도구(Google·Bing·네이버·다음) 소유 확인과 IndexNow 키, 원천별 사용 허가 근거 문서, 개인정보 보관 기간의 법무 확인.
6. 호환용으로 남긴 옛 컬럼·테이블(`bundle_ml`, `option_fee` 등, `visits`) 제거는 다음 마이그레이션에서 한다.
