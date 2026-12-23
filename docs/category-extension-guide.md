# 신규 상품군 확장 가이드

기존 계산 방식으로 풀 수 있는 상품군은 **Go 코드를 바꾸지 않고** 운영자 화면(`/admin/...`) 또는 관리자 API 설정만으로 추가하고 질문을 발행할 수 있다. 아래 순서는 `internal/web/extension_test.go` 가 휴지와 SSD 로 실제 검증한다.

## 1. 신규 상품군 등록
`POST /api/admin/categories` (`/admin/categories`)
```json
{"slug":"toilet-paper","name":"휴지","ttl_seconds":43200,"product_type":"consumable","required_policies":["shipping"]}
```
`slug` 는 질문 경로 앞부분(`/compare/toilet-paper/...`)이 되며 이후 바꿀 수 없다. `product_type`: general | consumable | appliance | component. `ttl_seconds` 는 가격 확인 유효 시간이다(원천 유효 시간과 짧은 쪽이 적용된다).

## 2. 속성 정의 (필요할 때만)
`POST /api/admin/attributes`
```json
{"code":"roll_length","name":"롤당 길이","data_type":"int","dimension":"length","allowed_units":["m","cm","mm"],"min_value":1,"searchable":true,"comparable":true}
```
자료형: int, decimal(`decimal_scale`), string, bool, enum(`enum_values`), date. 숫자형은 단위 **차원**(volume, mass, length, data_decimal, data_binary, roll, bottle, pack, item, currency)을 고르면 기본 단위가 정해지고 값은 기본 단위 정수로 저장된다(예: 25m → 25,000mm). 이미 있는 속성(`pack_volume`, `bottle_volume`, `bottles_per_pack`, `model_code`, `brand`, `gtin`)은 재사용한다.

## 3. 상품군에 속성 연결
`PUT /api/admin/categories/{id}/attributes`
```json
[{"code":"rolls_per_pack","required":true,"order":1},{"code":"roll_length","required":true,"order":2},{"code":"ply","required":true,"order":3}]
```
필수 속성은 규격을 만들 때 검증된다(누락·단위 오류·범위 초과·정밀도 초과는 400).

## 4. 판매 조건 등록
`POST /api/admin/offers` — 상품·규격이 없으면 속성 검증 후 함께 만든다. 배송 정책(`shipping_policy_id`)은 해당 판매처의 것이어야 하고, 원천이 저장을 허용해야 한다. 옵션비를 주지 않으면 **미확인**으로 등록되어 확인 전까지 비교에서 제외된다(무료로 처리하지 않는다).
```json
{"category":"toilet-paper","product_name":"가상 휴지","variant_label":"3겹 24롤 x 25m",
 "attrs":{"rolls_per_pack":{"Value":"24","Unit":"롤"},"roll_length":{"Value":"25","Unit":"m"},"ply":{"Value":"3","Unit":"개"}},
 "seller_id":2,"source_license_id":1,"shipping_policy_id":2,"url":"https://shop-b.example.test/tp2","price":15000,
 "costs":[{"kind":"option","amount":0,"required":true}]}
```

## 5. 질문 만들기·발행
`POST /api/admin/pages` 후 `POST /api/admin/pages/{id}/publish`. 계산 방식을 고르고(아래 표) 입력·조건을 설정한다.
```json
{"category_id":5,"path":"toilet-paper/total-length","question":"3겹 휴지를 총길이 600m 이상 사려면?",
 "calculator":"min_requirement","selection":"attribute","title_template":"3겹 휴지를 총길이 {min_m}m 이상 사려면?",
 "conditions":[{"attr":"ply","op":"eq","value":"3","unit":"개"}],
 "params":{"target":{"param":"min_m","label":"최소 총길이(m)","unit":"m","default":600,"min":1,"max":100000,"presets":[600,1200]},
           "metric":["rolls_per_pack","roll_length"],"metric_unit":"m","max_sellers":2}}
```
- `selection`: `explicit`(규격을 직접 고름, `variant_ids`) / `attribute`(상품군 전체에서 `conditions` 로 선택. 새 규격이 조건에 맞으면 자동 포함)
- `metric`: 정수 속성 코드들의 **곱**이 구매 단위당 지표량(예: 롤 수 × 롤당 길이)
- 입력은 `target`(최소량), `cap`(총액 상한), `budget`(예산), `region`(지역)이며 GET 매개변수 이름을 `param` 으로 정한다. 숫자만 다른 질문은 새 페이지가 아니라 이 매개변수다.
- `conditions` 연산: eq, gte, lte, in. 값은 속성 단위로 입력하고 기본 단위로 변환해 비교한다(500mL 40병 질문에서 2L×10병은 `bottle_volume` 조건 때문에 제외).
- `cost_kinds`: 질문이 포함할 부가 비용(`install`, `removal`, `kit`, `extra_work`, ...). 판매처가 그 비용을 확인하지 않았으면 그 판매 조건은 제외된다.
- `compat`: `{ "relation":"stack","attr":"model_code","value":"DX-200" }` — 호환 근거(`POST /api/admin/variants/{id}/compat`, 근거 문구 필수)가 있는 규격만 후보.
- 발행 전 검증: 계산 방식·입력·속성·제목 템플릿 검사 + 기본 조건에서 유효한 후보가 있어야 한다. `GET /api/admin/pages/{id}/preview` 로 미리 본다. 공개 중인 질문의 경로는 바꿀 수 없고, 수정이 공개 검사를 깨면 저장되지 않는다.

### 계산 방식 선택
| 질문 유형 | calculator |
|---|---|
| "N 이상을 가장 싸게" (용량·길이·수량) | `min_requirement` |
| "예산 안에서 가장 많이" | `budget_max` |
| 동일 모델·특정 규격(+설치비 등) 최저가 | `lowest_total` |
| 단위당 가격 | `unit_price` |

## 6. 새 계산 방식이 필요하면
기존 계산기를 바꾸지 않고 `internal/compare` 에 파일을 추가한다.
```go
type myCalc struct{}
func (myCalc) Name() string { return "my_calc" }
func (myCalc) Validate(c compare.Cond) error { ... }
func (myCalc) Calculate(ctx context.Context, in compare.Input) (compare.Result, error) { ... }
func init() { compare.Register(myCalc{}) } // registry.go 의 init 과 같은 패키지에 둔다
```
`Eligible`, `evalGroup`(주문 비용), `finalize`(정렬·순위)를 재사용한다. 테스트는 `oracle_test.go` 의 완전 탐색 비교 방식을 따른다. 질문 설정의 `calculator` 에 이름만 쓰면 된다. 질문 검증(`pages.ValidateParams`)이 계산기별 필수 입력을 확인하므로, 새 계산기의 필수 입력이 있으면 그 함수에 규칙을 추가한다.

## 7. 그 밖의 확장
- **새 단위**: `units` 테이블 행 추가 + `catalog/unit.DefaultUnits`(내장 사본, `unit_test` 가 DB 시드와 일치를 확인하는 대상)에 같은 행을 추가한다. 같은 차원이면 기본 단위 대비 정수 비율(`factor_num/factor_den`)만 있으면 된다. GB 와 GiB 처럼 의미가 다른 단위는 **다른 차원**으로 둔다.
- **새 배송 정책**: `POST /api/admin/shipping-policies`(주문당·수량당·상자당·무게·무료배송 기준·지역별 추가·배송 불가·묶음배송 `bundled`). 수정은 `/versions` 로 새 버전을 만든다.
- **새 데이터 원천**: `POST /api/admin/sources`(저장·재게시·재정렬·광고 허용, 유효 시간, 근거, 확인일). 허용하려면 근거와 확인일이 필요하다. 피드는 `/api/admin/feeds/sources`.
- **새 제휴사**: `POST /api/admin/affiliate/partners`(초안으로 시작, 허용 도메인 지정 → 승인). 정산 파일 형식이 다르면 `growth.RegisterImporter` 로 파서를 추가한다.

## 8. 테스트 작성
- 새 상품군의 시나리오는 `internal/web/extension_test.go` 를 본뜬다(관리자 API 로 데이터를 만들고 HTML/API 결과를 확인).
- 계산 로직 변경은 `internal/compare` 단위 테스트와 완전 탐색 대조를 추가한다.
- 경계값(예산 ±1원, 만료 시각 정각), 미확인 vs 무료, 오버플로를 포함한다.

## 9. 실제 사례와 변경 범위 (시나리오 C)
| 항목 | 휴지 (`TestNewCategoryToiletPaper`) | SSD (`TestNewCategorySSD`) |
|---|---|---|
| 수정한 기존 파일 | 없음 | 없음 |
| 새로 추가한 Go 파일 | 테스트 파일 `extension_test.go` 하나(두 사례 공용) | 〃 |
| 추가한 DB 설정(관리자 API) | 속성 3개, 상품군 1개, 속성 연결, 판매 조건 4개, 질문 1개 | 속성 3개, 상품군 1개, 속성 연결, 배송 정책 1개, 판매 조건 5개, 질문 1개 |
| 추가한 DB 마이그레이션 | 없음 | 없음 |
| 추가한 계산 로직 | 없음(`min_requirement` 재사용) | 없음(`lowest_total` 재사용, 세탁기와 공유) |
| 기존 상품군에 미친 영향 | 없음(생수·세탁기 결과를 같은 테스트에서 재확인) | 없음. 설치비 항목이 붙은 판매 조건도 질문이 고르지 않으면 계산하지 않음 |
