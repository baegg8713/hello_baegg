-- TASK-23·25: 배송 정책 확장, 판매처별 부가 비용, 호환 근거.

-- 배송 정책: 같은 policy_key 의 행들이 버전이다(덮어쓰지 않고 새 행 추가).
ALTER TABLE shipping_policies
    ADD COLUMN policy_key text,
    ADD COLUMN name text NOT NULL DEFAULT '',
    ADD COLUMN bundled boolean NOT NULL DEFAULT false,         -- true: 같은 정책의 상품끼리 주문당 비용을 공유
    ADD COLUMN per_weight bigint CHECK (per_weight >= 0),      -- 무게 단계당 요금
    ADD COLUMN weight_step_g integer NOT NULL DEFAULT 0 CHECK (weight_step_g >= 0),
    ADD COLUMN valid_from timestamptz NOT NULL DEFAULT now(),
    ADD COLUMN valid_to timestamptz,
    ADD COLUMN supersedes_id bigint REFERENCES shipping_policies(id),
    ADD COLUMN active boolean NOT NULL DEFAULT true,
    ADD COLUMN created_by bigint;
UPDATE shipping_policies SET policy_key = 'p' || id, valid_from = created_at, bundled = (bundle_group <> '');
ALTER TABLE shipping_policies ALTER COLUMN policy_key SET NOT NULL;
ALTER TABLE shipping_policies DROP CONSTRAINT IF EXISTS shipping_policies_seller_id_region_bundle_group_version_key;
CREATE UNIQUE INDEX shipping_policies_version_uq ON shipping_policies (seller_id, policy_key, version);
CREATE UNIQUE INDEX shipping_policies_id_seller_uq ON shipping_policies (id, seller_id);
CREATE INDEX shipping_policies_key_idx ON shipping_policies (seller_id, policy_key, version DESC);

-- 판매 조건이 참조하는 배송 정책은 같은 판매처의 것이어야 한다.
ALTER TABLE offers DROP CONSTRAINT IF EXISTS offers_shipping_policy_id_fkey;
ALTER TABLE offers ADD CONSTRAINT offers_shipping_policy_owner_fk
    FOREIGN KEY (shipping_policy_id, seller_id) REFERENCES shipping_policies (id, seller_id);

-- 지역별 추가 배송비와 배송 불가 지역. surcharge NULL 은 미확인이다.
CREATE TABLE shipping_region_rules (
    policy_id   bigint NOT NULL REFERENCES shipping_policies(id) ON DELETE CASCADE,
    region      text NOT NULL,                 -- '*' 는 그 밖의 모든 지역
    deliverable boolean NOT NULL DEFAULT true,
    surcharge   bigint CHECK (surcharge >= 0),
    PRIMARY KEY (policy_id, region)
);

-- 부가 비용. amount NULL 은 미확인, 0 은 무료로 확인.
--   basis: per_order(주문당 1회) | per_line(판매 조건당 1회) | per_unit(구매 단위 수량당)
--   required: true 이면 질문이 고르지 않아도 항상 포함하고, 미확인이면 후보에서 제외한다.
--   waive_over: 해당 판매 조건의 상품 금액이 이 값 이상이면 비용 면제.
CREATE TABLE offer_costs (
    id         bigserial PRIMARY KEY,
    offer_id   bigint NOT NULL REFERENCES offers(id) ON DELETE CASCADE,
    kind       text NOT NULL CHECK (kind ~ '^[a-z][a-z0-9_]*$'),
    basis      text NOT NULL CHECK (basis IN ('per_order','per_line','per_unit')),
    amount     bigint CHECK (amount >= 0),
    required   boolean NOT NULL DEFAULT false,
    region     text NOT NULL DEFAULT '*',
    waive_over bigint CHECK (waive_over > 0),
    evidence   text NOT NULL DEFAULT '',
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (offer_id, kind, region)
);

-- 기존 offers 의 비용 컬럼을 offer_costs 로 복사한다. 이후 코드는 offer_costs 만 사용한다.
INSERT INTO offer_costs (offer_id, kind, basis, amount, required)
SELECT id, 'option', CASE WHEN option_per_bundle THEN 'per_unit' ELSE 'per_order' END, option_fee, true FROM offers;
INSERT INTO offer_costs (offer_id, kind, basis, amount, required)
SELECT id, 'install', 'per_unit', install_fee, false FROM offers WHERE install_fee IS NOT NULL;
INSERT INTO offer_costs (offer_id, kind, basis, amount, required)
SELECT id, 'removal', 'per_unit', removal_fee, false FROM offers WHERE removal_fee IS NOT NULL;

COMMENT ON COLUMN offers.option_fee IS '폐기 예정: offer_costs(kind=option) 를 사용한다.';
COMMENT ON COLUMN offers.install_fee IS '폐기 예정: offer_costs(kind=install) 를 사용한다.';
COMMENT ON COLUMN offers.removal_fee IS '폐기 예정: offer_costs(kind=removal) 를 사용한다.';

-- 호환 근거(예: 세탁기와 건조기 직렬 설치). 근거가 비어 있으면 안 된다.
CREATE TABLE variant_compat (
    variant_id       bigint NOT NULL REFERENCES variants(id) ON DELETE CASCADE,
    other_variant_id bigint NOT NULL REFERENCES variants(id) ON DELETE CASCADE,
    relation         text NOT NULL CHECK (relation ~ '^[a-z][a-z0-9_]*$'),
    evidence         text NOT NULL CHECK (length(evidence) > 0),
    confirmed_on     date NOT NULL,
    PRIMARY KEY (variant_id, other_variant_id, relation),
    CHECK (variant_id <> other_variant_id)
);

-- 가격 확인 이력은 확인 당시 적용된 배송 정책 행을 계속 참조한다(offer_observations.shipping_policy_id).
