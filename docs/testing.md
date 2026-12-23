# 테스트

```bash
scripts/run.sh test            # DB 기동 + go vet + go test ./...
go test -race -count=1 ./...   # 레이스 검사 (CI 와 동일)
REQUIRE_DB=1 go test ./...     # DB 에 연결하지 못하면 건너뛰지 않고 실패 (CI 설정)
go test -run '^$' -bench . -benchmem ./internal/compare
```

통합 테스트는 `core.NewTestDB` 가 테스트마다 임시 데이터베이스를 만들고 마이그레이션을 적용한다(`DATABASE_URL` 기본값은 개발용 compose DB). `REQUIRE_DB=1` 이 없으면 DB 가 없을 때 건너뛴다.

## 구성
| 위치 | 내용 |
|---|---|
| `internal/catalog/unit` | 단위 변환·정밀도·차원 차단·오버플로 |
| `internal/catalog` | 속성 검증(자료형·단위·범위), 조건 컴파일 |
| `internal/compare` | 표 기반 사례, **완전 탐색 정답 대조**(무작위), 예산 경계, 취소·상한, 벤치마크, 이전 구현과의 일치 |
| `internal/core` | v0.5 → v0.6 **업그레이드 마이그레이션 데이터 보존**, 인증·세션 만료·약한 비밀번호 |
| `internal/growth` | 유입 분류 |
| `internal/pages` | 설정으로 만든 질문의 계산, 입력 정규화 |
| `internal/integration/feed` | 매칭 규칙, 피드 동기화(멱등·재판매·종료·불완전 목록·권한 철회), CSV |
| `internal/web` | 통합: 시연 시나리오, 원천 권한, 속성·규격, 배송 정책 버전·소유 관계, 묶음배송, 지역 배송, 모델·설치 지역 불일치, 무료와 미확인, 동시 수정, 캐시 무효화(모든 변경 경로), 구매 링크, 공개 API 와 OpenAPI 스키마 일치, 질문 관리, 세션·유입, 대시보드·CSV, 제휴·정산·실험·AI 시험, 새 상품군(휴지·SSD), JS 없음·모바일 마크업 |
| `cmd/server` | 운영 환경 위험 설정 차단, seed 차단 |

## 요구 목록과 대응
첫 시연 시나리오(`TestFirstDemoScenario`), 속성 검증(`TestAttributeValidationOnRegistration`), 규격 불일치(`TestSpecMismatchBottleVolume`), 단위 변환(`unit_test`), 권한 철회·저장 금지(`TestLicense*`), 잘못된 배송 정책(`TestShippingPolicyValidationAndVersions`), 묶음배송(`TestSameSellerBundledShipping`, `TestBundledShippingEndToEnd`), 지역별 배송비(`TestRegionShippingAndInstallRegion`), 모델 불일치·설치 조건 불일치·필수 비용 미확인·무료와 미확인(`TestModelInstallRegionAndUnknownCosts`, `TestAppliance`), 예산 경계(`TestBudgetMaxExamples`), 가격 만료 경계(`TestExclusions`), 정수 오버플로(`TestOverflowIsExcludedNotWrapped`), 중복 상품 등록(`TestOfferRegistration`), 동시 수정(`TestConcurrentVerifyKeepsConsistentHistory`, `-race`), 캐시 무효화(`TestCacheInvalidationOnEveryDataChange`), 운영자 인증·권한(`TestAdminProtection`), 백업과 복구(`scripts/run.sh restore-check`).

## 실행하지 못한 것 (정직한 기록)
- **실제 브라우저(Playwright) 테스트**: `e2e/` 에 모바일(iPhone 12)·JS 비활성·구매 링크 시험을 작성했지만, 개발 환경이 외부 다운로드를 막아 Chromium 을 설치하지 못해 **한 번도 실행하지 못했다.** `.github/workflows/e2e.yml`(수동 실행)로 처음 돌려 보고 확인해야 한다. 대신 `TestNoJavaScriptAndMobileReady` 가 마크업 수준(스크립트 없음, viewport, 카드 레이아웃용 `data-label`, 모바일 CSS)을 검사한다. 이것은 렌더링된 화면의 가로 스크롤 여부를 확인하는 것이 아니다.
- **distroless 이미지 빌드**: 개발 환경에서 `gcr.io` 가 막혀 `--build-arg RUNTIME_IMAGE=alpine:3.20` 으로 같은 Dockerfile 을 빌드해 비루트 사용자·운영 설정 차단을 확인했다. 기본(distroless) 이미지는 CI 에서 확인된다.
- 부하·장시간 시험은 하지 않았다(벤치마크만).
