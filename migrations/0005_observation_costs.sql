-- 가격 확인 이력에 모든 부가 비용(종류별)을 함께 기록한다. 기존 option/install/removal 컬럼은 호환을 위해 유지한다.
ALTER TABLE offer_observations ADD COLUMN costs jsonb NOT NULL DEFAULT '{}';

-- 같은 상품 안에서 규격 이름은 하나다(중복 등록 방지).
CREATE UNIQUE INDEX variants_product_label_uq ON variants (product_id, label);
CREATE UNIQUE INDEX products_category_name_uq ON products (category_id, name);
