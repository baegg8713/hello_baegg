-- TASK-20·21·22: 단위, 상품군별 속성(타입 컬럼 EAV), 상품군 판별 정보.

ALTER TABLE categories
    ADD COLUMN product_type text NOT NULL DEFAULT 'general',
    ADD COLUMN required_policies text[] NOT NULL DEFAULT '{shipping}',
    ADD COLUMN active boolean NOT NULL DEFAULT true;
ALTER TABLE products ADD COLUMN active boolean NOT NULL DEFAULT true;
ALTER TABLE variants ADD COLUMN active boolean NOT NULL DEFAULT true;

UPDATE categories SET product_type = 'consumable' WHERE slug = 'water';
UPDATE categories SET product_type = 'appliance', required_policies = '{shipping,installation}' WHERE slug = 'washer';

-- 단위. 1 단위 = factor_num / factor_den 기본 단위. 내장 사본: internal/catalog/unit.DefaultUnits (테스트가 일치를 검사)
CREATE TABLE units (
    code        text PRIMARY KEY,
    name        text NOT NULL,
    dimension   text NOT NULL,
    factor_num  bigint NOT NULL CHECK (factor_num > 0),
    factor_den  bigint NOT NULL CHECK (factor_den > 0),
    is_base     boolean NOT NULL DEFAULT false
);
CREATE UNIQUE INDEX units_one_base_per_dimension ON units (dimension) WHERE is_base;
INSERT INTO units (code, name, dimension, factor_num, factor_den, is_base) VALUES
 ('mL','밀리리터','volume',1,1,true), ('L','리터','volume',1000,1,false),
 ('g','그램','mass',1,1,true), ('kg','킬로그램','mass',1000,1,false),
 ('mm','밀리미터','length',1,1,true), ('cm','센티미터','length',10,1,false), ('m','미터','length',1000,1,false),
 ('개','개','item',1,1,true), ('병','병','bottle',1,1,true), ('묶음','묶음','pack',1,1,true), ('롤','롤','roll',1,1,true),
 ('B','바이트','data_decimal',1,1,true), ('KB','킬로바이트','data_decimal',1000,1,false),
 ('MB','메가바이트','data_decimal',1000000,1,false), ('GB','기가바이트','data_decimal',1000000000,1,false),
 ('TB','테라바이트','data_decimal',1000000000000,1,false),
 ('iB','바이트(이진)','data_binary',1,1,true), ('KiB','키비바이트','data_binary',1024,1,false),
 ('MiB','메비바이트','data_binary',1048576,1,false), ('GiB','기비바이트','data_binary',1073741824,1,false),
 ('TiB','테비바이트','data_binary',1099511627776,1,false),
 ('원','원','currency',1,1,true);

-- 속성 정의. 값은 항상 기본 단위의 int64(고정소수점은 decimal_scale 만큼 곱한 정수)로 저장한다.
CREATE TABLE attribute_definitions (
    id            bigserial PRIMARY KEY,
    code          text NOT NULL UNIQUE CHECK (code ~ '^[a-z][a-z0-9_]*$'),
    name          text NOT NULL,
    data_type     text NOT NULL CHECK (data_type IN ('int','decimal','string','bool','enum','date')),
    dimension     text,                                  -- 숫자형이면 단위 차원
    base_unit     text REFERENCES units(code),
    allowed_units text[] NOT NULL DEFAULT '{}',
    decimal_scale smallint NOT NULL DEFAULT 0 CHECK (decimal_scale BETWEEN 0 AND 9),
    min_value     bigint,
    max_value     bigint,
    enum_values   text[] NOT NULL DEFAULT '{}',
    searchable    boolean NOT NULL DEFAULT false,
    comparable    boolean NOT NULL DEFAULT false,
    sortable      boolean NOT NULL DEFAULT false,
    description   text NOT NULL DEFAULT '',
    created_at    timestamptz NOT NULL DEFAULT now(),
    CHECK (data_type NOT IN ('int','decimal') OR dimension IS NOT NULL),
    CHECK (data_type <> 'enum' OR cardinality(enum_values) > 0),
    CHECK (min_value IS NULL OR max_value IS NULL OR min_value <= max_value)
);

CREATE TABLE category_attributes (
    category_id   bigint NOT NULL REFERENCES categories(id),
    attribute_id  bigint NOT NULL REFERENCES attribute_definitions(id),
    required      boolean NOT NULL DEFAULT false,
    display_order integer NOT NULL DEFAULT 0,
    PRIMARY KEY (category_id, attribute_id)
);

CREATE TABLE variant_attributes (
    variant_id   bigint NOT NULL REFERENCES variants(id) ON DELETE CASCADE,
    attribute_id bigint NOT NULL REFERENCES attribute_definitions(id),
    int_value    bigint,     -- int, decimal(스케일 적용 정수)
    str_value    text,       -- string, enum
    bool_value   boolean,
    date_value   date,
    PRIMARY KEY (variant_id, attribute_id),
    CHECK (num_nonnulls(int_value, str_value, bool_value, date_value) = 1)
);
CREATE INDEX variant_attributes_int_idx ON variant_attributes (attribute_id, int_value) WHERE int_value IS NOT NULL;
CREATE INDEX variant_attributes_str_idx ON variant_attributes (attribute_id, str_value) WHERE str_value IS NOT NULL;

-- 기존 상품군(생수·세탁기)에서 쓰던 속성. 상품군 코드는 데이터일 뿐이며 Go 코드는 이 값을 참조하지 않는다.
INSERT INTO attribute_definitions (code, name, data_type, dimension, base_unit, allowed_units, min_value, max_value, searchable, comparable, sortable) VALUES
 ('pack_volume',      '묶음 총용량',   'int', 'volume', 'mL', '{mL,L}', 1, 1000000, true, true, true),
 ('bottle_volume',    '병당 용량',     'int', 'volume', 'mL', '{mL,L}', 1, 100000, true, true, true),
 ('bottles_per_pack', '묶음당 병 수',  'int', 'bottle', '병', '{병}',   1, 10000, true, true, true);
INSERT INTO attribute_definitions (code, name, data_type, searchable, comparable) VALUES
 ('model_code', '모델명', 'string', true, true),
 ('brand',      '제조사', 'string', true, true);

INSERT INTO category_attributes (category_id, attribute_id, required, display_order)
SELECT c.id, a.id, a.code = 'pack_volume', CASE a.code WHEN 'pack_volume' THEN 1 WHEN 'bottle_volume' THEN 2 ELSE 3 END
FROM categories c, attribute_definitions a
WHERE c.slug = 'water' AND a.code IN ('pack_volume','bottle_volume','bottles_per_pack');
INSERT INTO category_attributes (category_id, attribute_id, required, display_order)
SELECT c.id, a.id, a.code = 'model_code', CASE a.code WHEN 'model_code' THEN 1 ELSE 2 END
FROM categories c, attribute_definitions a
WHERE c.slug = 'washer' AND a.code IN ('model_code','brand');

-- 기존 데이터 변환: bundle_ml → pack_volume, 라벨의 "500mL x 40병" → 병당 용량·묶음당 병 수, model_code → 속성
INSERT INTO variant_attributes (variant_id, attribute_id, int_value)
SELECT v.id, (SELECT id FROM attribute_definitions WHERE code = 'pack_volume'), v.bundle_ml FROM variants v WHERE v.bundle_ml IS NOT NULL;
INSERT INTO variant_attributes (variant_id, attribute_id, int_value)
SELECT v.id, (SELECT id FROM attribute_definitions WHERE code = 'bottle_volume'), substring(v.label from '^(\d+)mL')::bigint
FROM variants v WHERE v.label ~ '^\d+mL\s*[xX×]\s*\d+병';
INSERT INTO variant_attributes (variant_id, attribute_id, int_value)
SELECT v.id, (SELECT id FROM attribute_definitions WHERE code = 'bottles_per_pack'), substring(v.label from '[xX×]\s*(\d+)병')::bigint
FROM variants v WHERE v.label ~ '^\d+mL\s*[xX×]\s*\d+병';
INSERT INTO variant_attributes (variant_id, attribute_id, str_value)
SELECT v.id, (SELECT id FROM attribute_definitions WHERE code = 'model_code'), v.model_code FROM variants v WHERE v.model_code IS NOT NULL;

COMMENT ON COLUMN variants.bundle_ml IS '폐기 예정: variant_attributes(pack_volume) 를 사용한다. 호환을 위해 유지.';
COMMENT ON COLUMN variants.model_code IS '폐기 예정: variant_attributes(model_code) 를 사용한다. 호환을 위해 유지.';
