# API

공개 API 는 `GET /openapi.json`(OpenAPI 3.0.3)이 기준이다. 응답은 `TestPublicAPIMatchesHTMLAndOpenAPI` 가 스키마와 HTML 순위표 금액 일치를 검사한다. 관리자 API 는 로그인 세션 쿠키 + `X-CSRF-Token` 헤더(쓰기)가 필요하고, 쓰기는 쓰기 권한 계정만 가능하다. 오류는 `{"error": "..."}` 이며 400 입력 오류, 401 로그인 필요, 403 권한·CSRF, 404 없음, 409 중복·충돌, 422 공개 불가·계산 범위 초과, 503 시간 초과.

## 공개
| 메서드·경로 | 설명 |
|---|---|
| `GET /compare/{category}/{question}` | 비교 HTML. 질문이 정의한 GET 매개변수만 읽는다. 400 은 수정 안내와 함께 폼을 보여 준다 |
| `GET /api/compare/{category}/{question}` | 같은 계산 결과의 JSON(질문, 입력, 기준 시각, 결과 버전, 순위·주문·구매 수량·비용 상세·배송 정책 버전, 제외 사유, 출처, 확인·유효 시각, 다음 만료, 비교 페이지 URL). 비공개 질문과 권한이 철회된 데이터는 나오지 않는다 |
| `GET /openapi.json` | 스키마 |
| `GET /go/{offer_id}?from=&q=&{조건}` | 이동 직전 재검증(상태·재고·권한·유효 시간·필수 비용·질문 공개·질문과의 연결·도메인·https). 통과하면 DB 에 등록된 URL(또는 승인된 제휴 링크)로 302, 아니면 410 과 같은 조건의 재비교 링크 |
| `POST /api/price-reports` | 가격 오류 신고(중복·빈도 제한) |
| `GET /api/healthz`, `/robots.txt`, `/sitemap.xml`, `/rss.xml` | |

## 관리자 (`/api/admin/...`)
| 영역 | 경로 |
|---|---|
| 판매 조건 | `GET offers`(q, category_id, seller_id, license_id, status, expired, page, per_page) · `POST offers`(등록) · `POST offers/{id}/verify`(price, stock, status, costs{kind:금액\|null}, note, seconds) · `POST/DELETE offers/{id}/costs` |
| 원천 권한 | `GET/POST sources` · `PUT sources/{id}` · `POST sources/{id}/revoke`(`restore:true` 로 복구) |
| 배송 정책 | `GET/POST shipping-policies` · `POST shipping-policies/{id}/versions` · `POST .../active` · `GET .../history` |
| 판매처 | `GET/POST sellers` · `PUT sellers/{id}`(`active`) |
| 상품군·속성 | `GET/POST categories` · `PUT categories/{id}` · `GET/PUT categories/{id}/attributes` · `GET/POST attributes` · `PUT attributes/{id}` |
| 상품·규격 | `GET/POST products` · `PUT products/{id}` · `GET/POST products/{id}/variants` · `PUT variants/{id}` · `POST variants/{id}/compat` |
| 질문 | `GET/POST pages` · `GET/PUT pages/{id}` · `POST pages/{id}/publish`(`{"publish":false}` 로 비공개) · `POST pages/{id}/clone` · `GET pages/{id}/preview` · `GET pages/{id}/revisions` |
| 이력 | `GET audit`(entity, id, action 접두사, 페이지네이션) |
| 지표·수익 | `GET metrics`(from, to) · `POST revenue` |
| 제휴 | `POST affiliate/partners` · `PUT affiliate/partners/{id}` · `POST .../status` · `POST affiliate/links` · `POST affiliate/links/{id}/active` · `POST affiliate/import?partner_id=`(본문 CSV) |
| 광고 실험 | `POST experiments` · `POST experiments/{id}/state`(start/stop) · `GET experiments/{id}/result` |
| AI 노출 시험 | `POST aitest/questions` · `POST aitest/runs` · `POST aitest/import`(CSV) · `GET aitest/metrics` |
| 피드 | `GET/POST feeds/sources` · `POST feeds/sources/{id}/batches`(JSON) · `POST feeds/sources/{id}/csv?kind=&complete=1` · `GET feeds/batches` · `GET feeds/review` · `POST feeds/review/{id}/resolve` |

### 호환성
v0.5 의 `POST /api/admin/offers`(`bundle_ml`, `model_code`, `option_fee`, `install_fee`, `removal_fee`, `option_per_bundle`, `page_ids`), `POST /api/admin/offers/{id}/verify`(`option_fee` 등), `POST /api/admin/pages/{id}/publish`(본문 없으면 공개), 공개 URL·매개변수(`min_l`, `max_won`, `bottles`, `budget_won`)는 그대로 동작한다. 정의되지 않은 JSON 필드는 오류(오타로 값이 무시되지 않게)이다.
