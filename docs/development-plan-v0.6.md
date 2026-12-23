# 개발 계획 v0.6 — 기존 코드 분석과 구현 계획

작성 기준: 기획.md v0.5, 추가 개발 지시서 v0.6, 2026-12-23 시점 소스. 원격 저장소(`baegg8713/hello_baegg`)의 `main`(471edf8)을 내려받아 로컬 소스와 비교했고, 두 소스는 동일했다(로컬에만 빈 디렉터리 `internal/catalog`, `internal/growth` 존재). 로컬 작업 폴더는 git 저장소가 아니므로 이번 작업 결과는 로컬 파일로만 존재하며, 푸시는 요청 시 수행한다.

## 1. 현재 상태 분석

### 1.1 실행 흐름
`GET /compare/{category}/{question}` → `web.comparePage` → `pages.PageByPath` → `pages.ParseInput`(모드별 switch) → `pages.Evaluate` → `offer.RowsForPage`(조인 SQL) → `Row.Candidate()` → `compare.Calculate | CalculateBudget` → `buildCompareData` → 템플릿. 캐시 키는 `URL.Query().Encode()` 전체. 변경은 `offer.Verify`(트랜잭션) → `pages.Refresh` → `cache.Invalidate()`.

### 1.2 기준 테스트
`go test ./...` 통과(compare 단위 테스트 + web 통합 테스트 약 25개). 이 결과를 회귀 기준으로 삼는다.

### 1.3 지시서 요구와의 차이(코드 근거)

| # | 현재 | 문제 |
|---|---|---|
| 1 | `offer/store.go` `Candidate()`에서 `Appliance: !r.BundleML.Valid` | 가전 여부를 NULL로 추정(TASK-22) |
| 2 | `pages/pages.go` `Evaluate`의 `switch p.Mode`, `ParseInput`의 모드별 case, `compare_pages.mode` CHECK 제약 | 상품군·질문 추가마다 코드 수정(3.1) |
| 3 | `variants.bundle_ml`, `model_code` 고정 컬럼 | 상품군별 속성 없음(TASK-20) |
| 4 | `offers.option_fee/install_fee/removal_fee` 고정 컬럼, 직렬 설치 키트·작업비를 질문 `config`의 고정값으로 처리 | 판매처별 부가 비용 불가(TASK-25) |
| 5 | `admin.go createOffer`는 `source_licenses` 존재만 검사 | 저장 허용·철회 미검증(TASK-19) |
| 6 | `calc.go`는 판매처당 판매 조건 1개, 묶음배송 그룹 없음 | TASK-24 |
| 7 | `budget.go` 판매처 쌍마다 수량 이중 루프, 취소·상한 없음 | TASK-27 |
| 8 | 배송 정책: 주문/묶음/상자/무료기준만. 지역·무게·적용 기간·소유 검증 없음 | TASK-23 |
| 9 | 캐시 키에 임의 쿼리 포함, `max-age` 공개 헤더 | TASK-30 |
| 10 | `/go`는 판매 상태만 확인, 비교 조건 미보존, 질문 연결 미검증 | TASK-31 |
| 11 | `admin.go` 620줄에 인증·조회·등록·SQL 혼재 | 모듈 분리(3.2) |
| 12 | 방문 기록은 `visits`+`outbound_clicks`뿐 | TASK-34~39 |
| 13 | Dockerfile·CI 없음, 테스트가 DB 없으면 조용히 skip | TASK-32·33 |

### 1.4 재사용하는 코드
- `compare`의 안전한 정수 연산(`mul/add/sum`), 순위 규칙, 제외 사유 체계, 완전 탐색 대조 테스트
- `core`의 인증·세션·CSRF·작업 실행기·마이그레이션 러너
- `offer.Verify` 트랜잭션 패턴(수정·이력·감사·작업)
- 템플릿·CSS, 봇 판별, 유입 분류, sitemap/RSS/JSON-LD, 시연 시나리오 통합 테스트

## 2. 설계 결정

### 2.1 상품군별 속성: 타입 컬럼 EAV 선택
| 안 | 장점 | 단점 |
|---|---|---|
| JSONB | 읽기 단순, 스키마 변경 없음 | 범위 조건·무결성·단위 검증이 앱에 의존, 인덱스 설계 어려움 |
| 상품군별 테이블 | 무결성 최고 | 상품군 추가마다 마이그레이션, 지시서 3.1 위반 |
| **타입 컬럼 EAV** (`attribute_definitions` + `variant_attributes`) | 숫자 범위 인덱스, FK·CHECK, 정의 기반 검증, 설정만으로 상품군 추가 | 조건 N개면 조인 N회 |

선택: 타입 컬럼 EAV. 근거: "2TB 이상 NVMe" 같은 범위·동등 조건이 핵심이고, 수만 개 규격에서 `(attribute_id, int_value)` 인덱스로 충분하며, 조건 수는 질문당 보통 5개 이하다. 금액·재고·판매 상태 등 핵심 값은 기존 정형 컬럼 유지. 값은 항상 **기본 단위의 int64**(고정소수점은 `decimal_scale`만큼 곱한 정수)로 저장한다.

### 2.2 단위
`units` 테이블이 기준이며(코드 `unit.Default()`는 같은 내용의 내장 사본), 변환은 정수 분수(`factor_num/factor_den`)로만 한다. 용량·무게·길이·데이터(십진 MB/GB/TB)·데이터(이진 MiB/GiB/TiB)·개수류(개/병/묶음/롤은 서로 다른 차원)·원을 지원한다. GB와 GiB는 서로 다른 차원이라 변환을 차단한다.

### 2.3 상품군과 계산 방식 분리
- `categories`에 `product_type`, `required_policies`를 명시. 질문(`compare_pages`)에 `calculator` + `params`(JSON) + `conditions`(속성 조건)를 둔다. 기존 `mode`는 호환용으로 남기고 마이그레이션이 `calculator/params`로 변환한다.
- 계산 방식(레지스트리): `min_requirement`, `budget_max`, `lowest_total`, `unit_price`. 지시서의 6가지 방식은 다음처럼 대응한다.

| 지시서 방식 | 계산기 |
|---|---|
| 1 최소 요구량 최저 결제 금액 | `min_requirement` |
| 2 예산 내 최대 구매량 | `budget_max` |
| 3 동일 모델 최저 결제 금액 | `lowest_total` + 모델 속성 조건 |
| 4 특정 규격 충족 최저 결제 금액 | `lowest_total` + 속성 조건 |
| 5 단위당 가격 비교 | `unit_price` |
| 6 필수 부가 비용 포함 비교 | `lowest_total`/`min_requirement` + `cost_kinds` |

- 범용 규칙 엔진·수식 문자열은 만들지 않는다. 새 계산 방식은 `compare.Register`로 추가한다.

### 2.4 계산 알고리즘
- 판매처 안의 **주문 단위(배송 그룹)** 별로 수량 조합을 열거해 `(지표량, 비용)` 계획을 만들고, 판매처 단위로 파레토 프런티어를 만든다. 두 판매처 조합은 프런티어 이진 탐색으로 푼다(이중 수량 루프 제거). 무료배송 기준 때문에 비용이 단조가 아니므로 프런티어에서 지배되는 계획만 제거한다.
- 그룹 안 상품 수가 많아 열거량이 상한을 넘으면 단가 상위 후보로 줄이고 `Result.Truncated`로 알린다(정확성 주장 범위를 문서화).
- 원본 완전 탐색은 테스트에서 정답 비교용으로 유지한다.

### 2.5 부가 비용
`offer_costs(kind, basis, amount NULL, required, region)`. 설치·수거·옵션·키트·추가 작업·지역 추가 등을 한 구조로 관리하고, 질문이 `cost_kinds`로 포함할 종류를 고른다. 미확인(NULL)과 무료(0)를 구분한다. 기존 `offers`의 비용 컬럼은 마이그레이션이 `offer_costs`로 복사하고 이후 코드는 `offer_costs`만 사용한다(컬럼은 호환을 위해 남기며 폐기 예정).

### 2.6 패키지 구조
지시서 4절 구조는 참고용이므로 코드 크기에 맞게 단순화한다: `core`(+`core/audit` 없음, 같은 패키지), `catalog`(속성·단위), `offer`(원천 권한, 배송, 비용, 판매 조건 저장소), `compare`(계산기·레지스트리), `pages`, `growth`(분석·제휴·실험·AI 시험), `integration`(indexnow, feed), `web`(핸들러 파일을 책임별로 분리, SQL은 각 도메인 패키지로 이동).

## 3. 작업 순서
Phase 1 분석·기준 확보(완료) → Phase 2 TASK-19~22 → Phase 3 TASK-23~27 → Phase 4 TASK-28·29 → Phase 5 TASK-30~33 → Phase 6 휴지·SSD 검증 → Phase 7 TASK-34~39 → Phase 8 TASK-40~42.
진행 상태는 `docs/remaining-tasks.md`에 TODO / IN_PROGRESS / IMPLEMENTED / TESTED / BLOCKED로 기록한다.

## 구현 중 바뀐 점 (사후 기록)
- 브라우저·CDN 캐시는 `max-age` 대신 `no-cache` + ETag 재검증으로 바꿨다(서버 내부 캐시만 5분·가격 만료 상한을 지킨다).
- 요청당 계산 작업량 상한은 8,000,000(`docs/benchmark.md` 의 측정으로 정함).
- 판매 중지(판매 종료)는 비교 대상에서 아예 제외하고, 품절과 구분한다.
- 실제 진행 상태와 근거는 `docs/remaining-tasks.md` 를 기준으로 한다.
