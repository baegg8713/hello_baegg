-- TASK-22·26·29: 질문이 계산 방식과 입력·조건을 직접 가진다. 기존 mode/config 는 호환용으로 남기고 변환한다.

ALTER TABLE compare_pages DROP CONSTRAINT IF EXISTS compare_pages_mode_check;
ALTER TABLE compare_pages ALTER COLUMN mode SET DEFAULT '';
ALTER TABLE compare_pages
    ADD COLUMN calculator     text NOT NULL DEFAULT '',
    ADD COLUMN params         jsonb NOT NULL DEFAULT '{}',
    ADD COLUMN conditions     jsonb NOT NULL DEFAULT '[]',
    ADD COLUMN selection      text NOT NULL DEFAULT 'explicit' CHECK (selection IN ('explicit','attribute')),
    ADD COLUMN title_template text NOT NULL DEFAULT '',
    ADD COLUMN description    text NOT NULL DEFAULT '',
    ADD COLUMN ads_allowed    boolean NOT NULL DEFAULT true,
    ADD COLUMN updated_by     bigint,
    ADD COLUMN updated_at     timestamptz NOT NULL DEFAULT now();

-- 기존 모드를 계산기·입력·조건으로 변환한다.
UPDATE compare_pages SET calculator = 'min_requirement',
  title_template = replace(question, coalesce(config->>'default_min_l', '20') || 'L', '{min_l}L'),
  params = jsonb_build_object(
    'target', jsonb_build_object('param','min_l','label','최소 용량','unit','L',
        'default', coalesce((config->>'default_min_l')::bigint, 20), 'min', 1, 'max', 1000,
        'presets', coalesce(config->'min_l_options', '[]'::jsonb)),
    'cap', jsonb_build_object('param','max_won','label','총액 상한','unit','원','min',1,'max',1000000000),
    'metric', jsonb_build_array('pack_volume'), 'metric_unit', 'L', 'cost_kinds', '[]'::jsonb, 'max_sellers', 2)
WHERE mode = 'water_min';

UPDATE compare_pages SET calculator = 'min_requirement',
  title_template = replace(question, coalesce(config->>'default_bottles', '40') || '병', '{bottles}병'),
  params = jsonb_build_object(
    'target', jsonb_build_object('param','bottles','label','최소 병 수','unit','병',
        'default', coalesce((config->>'default_bottles')::bigint, 40), 'min', coalesce((config->>'min_bottles')::bigint, 1), 'max', 100000),
    'cap', jsonb_build_object('param','max_won','label','총액 상한','unit','원','min',1,'max',1000000000),
    'metric', jsonb_build_array('bottles_per_pack'), 'metric_unit', '병', 'cost_kinds', '[]'::jsonb, 'max_sellers', 2),
  conditions = jsonb_build_array(jsonb_build_object('attr','bottle_volume','op','eq',
        'value', coalesce(config->>'bottle_ml', '500'), 'unit', 'mL'))
WHERE mode = 'water_small';

UPDATE compare_pages SET calculator = 'budget_max',
  title_template = replace(question, '2만 원', '{budget_won}원'),
  params = jsonb_build_object(
    'budget', jsonb_build_object('param','budget_won','label','예산','unit','원',
        'default', coalesce((config->>'default_budget')::bigint, 20000), 'min', 1, 'max', 1000000000),
    'metric', jsonb_build_array('pack_volume'), 'metric_unit', 'L', 'cost_kinds', '[]'::jsonb, 'max_sellers', 2)
WHERE mode = 'water_budget';

UPDATE compare_pages SET calculator = 'lowest_total',
  params = jsonb_build_object('cost_kinds', CASE mode
        WHEN 'appliance_install' THEN '["install"]'::jsonb
        WHEN 'appliance_removal' THEN '["install","removal"]'::jsonb
        ELSE '["install","kit","extra_work"]'::jsonb END,
      'quantity', 1, 'max_sellers', 1,
      'compat', CASE WHEN mode = 'appliance_stacking'
          THEN jsonb_build_object('relation','stack','model', config->>'dryer') ELSE NULL END),
  conditions = jsonb_build_array(jsonb_build_object('attr','model_code','op','eq','value', config->>'model'))
WHERE mode IN ('appliance_install','appliance_removal','appliance_stacking');

-- 직렬 설치 키트·작업비는 질문 고정값이 아니라 판매처별 비용이다. 기존 질문 설정 값을 각 판매 조건의 비용으로 옮긴다.
INSERT INTO offer_costs (offer_id, kind, basis, amount, required, evidence)
SELECT o.id, 'kit', 'per_unit', (p.config->>'kit_price')::bigint, false, coalesce(p.config->>'stack_evidence', '')
FROM compare_pages p JOIN compare_page_variants cv ON cv.page_id = p.id JOIN offers o ON o.variant_id = cv.variant_id
WHERE p.mode = 'appliance_stacking' AND p.config ? 'kit_price' AND jsonb_typeof(p.config->'kit_price') = 'number'
ON CONFLICT (offer_id, kind, region) DO NOTHING;
INSERT INTO offer_costs (offer_id, kind, basis, amount, required, evidence)
SELECT o.id, 'extra_work', 'per_unit', (p.config->>'work_fee')::bigint, false, coalesce(p.config->>'stack_evidence', '')
FROM compare_pages p JOIN compare_page_variants cv ON cv.page_id = p.id JOIN offers o ON o.variant_id = cv.variant_id
WHERE p.mode = 'appliance_stacking' AND p.config ? 'work_fee' AND jsonb_typeof(p.config->'work_fee') = 'number'
ON CONFLICT (offer_id, kind, region) DO NOTHING;
INSERT INTO variant_compat (variant_id, other_variant_id, relation, evidence, confirmed_on)
SELECT DISTINCT cv.variant_id, d.id, 'stack', p.config->>'stack_evidence', CURRENT_DATE
FROM compare_pages p JOIN compare_page_variants cv ON cv.page_id = p.id
JOIN variants d ON d.model_code = p.config->>'dryer'
WHERE p.mode = 'appliance_stacking' AND coalesce(p.config->>'stack_evidence', '') <> ''
ON CONFLICT DO NOTHING;

-- 질문 변경 이력(발행 전 검증·복제·롤백 참고용)
CREATE TABLE page_revisions (
    id         bigserial PRIMARY KEY,
    page_id    bigint NOT NULL REFERENCES compare_pages(id) ON DELETE CASCADE,
    admin_id   bigint,
    action     text NOT NULL,
    snapshot   jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX page_revisions_page_idx ON page_revisions (page_id, id DESC);

-- 원천 변경 시각
ALTER TABLE source_licenses ADD COLUMN updated_at timestamptz NOT NULL DEFAULT now(), ADD COLUMN terms_url text NOT NULL DEFAULT '';
