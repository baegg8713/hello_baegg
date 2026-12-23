# 데이터베이스 스키마

마이그레이션은 `migrations/*.sql` (순번, 파일 단위 트랜잭션, 멱등). 기존 파일은 수정하지 않고 새 파일만 추가한다.

| 파일 | 내용 |
|---|---|
| 0001_init | v0.5 기본 구조(상품군·상품·규격·판매처·원천·배송 정책·판매 조건·이력·운영자·작업·질문·클릭) |
| 0002_units_attributes | `units`, `attribute_definitions`, `category_attributes`, `variant_attributes`, 상품군 `product_type`·`required_policies`·`active`. `bundle_ml`·`model_code` 를 속성으로 변환 |
| 0003_costs_shipping | 배송 정책 확장(`policy_key`·`bundled`·무게·적용 기간·`supersedes_id`), `shipping_region_rules`, `offer_costs`, `variant_compat`, 판매 조건-정책 소유 복합 FK |
| 0004_pages_v2 | 질문에 `calculator`·`params`·`conditions`·`selection`·`title_template` 등. 기존 `mode/config` 변환, `page_revisions` |
| 0005_observation_costs | 확인 이력에 비용 JSON, 상품·규격 이름 유일 인덱스 |
| 0006_analytics | `visitors`, `visit_sessions`, `page_views`, `comparison_events`, 클릭 확장, `request_stats`, `cache_stats` |
| 0007_affiliate_revenue | `affiliate_partners/links/conversions/import_batches`, `revenue_reports`, 클릭 토큰 |
| 0008_experiments_aitests | `experiments`, `experiment_assignments`, `ai_test_*` |
| 0009_feeds | `feed_sources/batches/items`, `offer_feed_links`, `feed_rejections`, `gtin` 속성 |

## 핵심 설계

**속성 저장 = 타입 컬럼 EAV** (`variant_attributes`: `int_value`/`str_value`/`bool_value`/`date_value` 중 정확히 하나, CHECK). 값은 기본 단위 정수(고정소수점은 `decimal_scale` 만큼 곱한 정수). `(attribute_id, int_value)` 인덱스로 범위 조건을 처리한다. 금액·재고·상태 등 핵심 값은 정형 컬럼이다.

**무료(0)와 미확인(NULL)**: `offer_costs.amount`, `shipping_policies.per_*`, `shipping_region_rules.surcharge`. NULL 이거나 행이 없으면 미확인이며 계산에서 제외된다.

**배송 정책 버전**: 같은 `(seller_id, policy_key)` 의 행들이 버전. 새 버전은 이전 행의 `valid_to` 만 닫고 새 행을 추가한다. 판매 조건이 가리키는 행과 `offer_observations.shipping_policy_id` 는 그대로 남아 당시 정책을 재현한다. 조회 시 같은 키의 현재 유효 버전을 쓴다(`offer.Load` 의 LATERAL 조인).

**소유 관계**: `offers(shipping_policy_id, seller_id)` → `shipping_policies(id, seller_id)` 복합 FK. 다른 판매처의 정책은 DB 가 막는다.

**비용 적용 기준**: `per_order`(주문당 1회, 같은 종류는 최대 금액 1회), `per_line`(판매 조건당 1회), `per_unit`(수량당), `waive_over`(상품 금액이 기준 이상이면 면제).

**비활성화 원칙**: 상품군·상품·규격·판매처·정책·제휴 링크는 `active` 로 끄고 삭제하지 않는다. 판매 종료는 `offers.status = 'suspended'` (비교에서 제외, 기록 유지). 품절(`sold_out`)과 구분한다.

**감사**: `audit_logs(action, entity, entity_id, before, after)` 를 변경과 같은 트랜잭션에서 기록한다.

**호환용으로 남긴 것(폐기 예정)**: `variants.bundle_ml/model_code`, `offers.option_fee/install_fee/removal_fee`, `compare_pages.mode/config`, 옛 `visits` 테이블. 코드는 읽지 않는다.
