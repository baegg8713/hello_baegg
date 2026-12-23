# 아키텍처

Go 단일 서버 + PostgreSQL 18. 공개 화면은 `html/template` 으로 완성된 HTML 을 보낸다. 별도 프런트엔드·큐·캐시 서버는 없다.

## 패키지 (internal/)

| 패키지 | 책임 | 비고 |
|---|---|---|
| `core` | DB 연결, 마이그레이션, 운영자 인증(세션·CSRF), 감사 로그(`Audit`), 작업 실행기(`RunDue`), 페이지네이션, 공통 오류 | 다른 패키지가 의존 |
| `catalog` | 상품군, 속성 정의·검증(`AttrDef.Parse`), 속성 조건(`Compile`/`SQL`), 상품·규격·호환 근거 | `catalog/unit`: 정확한 단위 변환 |
| `offer` | 원천 권한(`license.go`), 판매처, 배송 정책 버전(`shipping.go`), 부가 비용(`costs.go`), 등록(`Registrar`), 재확인(`Verify`), 계산 입력 변환(`Load`) | SQL 은 여기 |
| `compare` | **순수 계산**: 계산기 레지스트리, 적격성, 주문 그룹, 파레토 프런티어 | DB·HTTP·시각에 의존하지 않음 |
| `pages` | 질문 설정(`Params`), 입력 검증, `Engine.Evaluate`, 공개·갱신·복제·이력 | 계산기와 데이터를 연결 |
| `growth` | 방문 세션, 유입 분류, 보관 정리, 지표, 제휴, 수익, 광고 실험, AI 노출 시험, 대시보드 | 순위 계산과 무관 |
| `integration/feed` | 외부 피드 수집·매칭·동기화 파이프라인 | `integration/indexnow` |
| `web` | HTTP 핸들러만. 공개(`public_*`, `go.go`, `api.go`), 운영(`admin_*`), 캐시, 봇 판별, SEO | |
| `seed` | 개발·테스트 가상 데이터 | 운영에서는 실행 차단 |

`admin.go` 에 몰려 있던 책임은 `admin_auth / admin_offers / admin_sources / admin_shipping / admin_catalog / admin_pages / admin_growth / admin_feeds / admin_routes` 로 나누었고, SQL 은 각 도메인 패키지로 옮겼다. 핸들러는 입력 해석과 응답 렌더링만 한다.

## 요청 흐름 (공개 비교 페이지)

```
GET /compare/{category}/{question}
 → web.comparePage
   → pages.PageByPath → pages.ParseInput (정의된 매개변수만 읽음)
   → track()                      방문·세션·조건 변경 기록 (봇은 crawler_hits 만)
   → 광고 실험 그룹 배정(해당 시)  → 캐시 키 = 질문 경로 + 정규화된 조건 (+ 배너 그룹)
   → 서버 캐시 적중이면 응답
   → pages.Engine.Evaluate
       → offer.Load      (후보·속성·비용·배송 정책·지역 규칙·호환 근거를 읽어 compare.Item 으로 변환)
       → compare.Calculate(calculator, Input{Items, Cond, Now})
   → 템플릿 렌더링 → 캐시 저장(TTL = min(5분, 다음 가격 만료)) → ETag + no-cache 로 응답
```

## 확장 지점

- 새 상품군·속성·질문: 운영자 화면/API 설정만으로 추가 (`category-extension-guide.md`).
- 새 계산 방식: `compare.Register(Calculator)` 로 등록. 기존 계산기는 건드리지 않는다.
- 새 제휴사 정산 형식: `growth.RegisterImporter`.
- 새 외부 데이터 공급자: `feed.Item` 으로 변환해 `Pipeline.Process` 에 넣는다.

## 작업 실행기와 주기 작업
`jobs` 테이블(`core.RunDue`)이 `page.refresh`, `indexnow` 를 처리하고 실패하면 지수 백오프로 재시도한다. 30초마다 `RunJobs`, `RefreshPages`(가격 만료로 바뀐 결과의 버전·lastmod 갱신), `Maintain`(지표 반영, 하루 한 번 보관 기간 정리)을 실행한다.

## 도입하지 않은 것
Kubernetes, Kafka, Redis, Elasticsearch, 마이크로서비스, 범용 규칙 엔진. 캐시는 프로세스 내부 메모리이며 서버가 하나라는 전제다(여러 대로 늘리면 캐시 무효화 방식을 다시 정해야 한다).
