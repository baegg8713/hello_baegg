-- 상품군. ttl_seconds 는 상품군 기준 확인 유효 시간이다.
CREATE TABLE categories (
    id          bigserial PRIMARY KEY,
    slug        text NOT NULL UNIQUE,
    name        text NOT NULL,
    ttl_seconds integer NOT NULL CHECK (ttl_seconds > 0)
);

CREATE TABLE products (
    id          bigserial PRIMARY KEY,
    category_id bigint NOT NULL REFERENCES categories(id),
    name        text NOT NULL,
    brand       text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now()
);

-- 규격. 같은 상품이라도 규격이 다르면 variants 가 분리되어 가격이 섞이지 않는다.
CREATE TABLE variants (
    id          bigserial PRIMARY KEY,
    product_id  bigint NOT NULL REFERENCES products(id),
    label       text NOT NULL,
    bundle_ml   bigint CHECK (bundle_ml > 0),   -- 묶음당 용량(mL). 가전은 NULL
    model_code  text,                           -- 가전 모델명
    created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE sellers (
    id     bigserial PRIMARY KEY,
    name   text NOT NULL,
    domain text NOT NULL UNIQUE,                -- 구매 링크 도메인 검증에 사용
    active boolean NOT NULL DEFAULT true
);

-- 원천별 사용 범위. 저장·재게시·재정렬·광고 허용 여부와 근거를 기록한다.
CREATE TABLE source_licenses (
    id              bigserial PRIMARY KEY,
    name            text NOT NULL,
    allow_store     boolean NOT NULL,
    allow_republish boolean NOT NULL,
    allow_rerank    boolean NOT NULL,
    allow_ads       boolean NOT NULL,
    ttl_seconds     integer NOT NULL CHECK (ttl_seconds > 0),
    attribution     text NOT NULL DEFAULT '',
    evidence        text NOT NULL DEFAULT '',
    confirmed_on    date,
    revoked_at      timestamptz
);

-- 배송 정책은 덮어쓰지 않고 버전을 추가한다. NULL 은 미확인, 0 은 무료로 확인.
CREATE TABLE shipping_policies (
    id              bigserial PRIMARY KEY,
    seller_id       bigint NOT NULL REFERENCES sellers(id),
    version         integer NOT NULL,
    region          text NOT NULL DEFAULT '*',
    bundle_group    text NOT NULL DEFAULT '',
    per_order       bigint CHECK (per_order >= 0),
    per_bundle      bigint CHECK (per_bundle >= 0),
    per_box         bigint CHECK (per_box >= 0),
    bundles_per_box integer NOT NULL DEFAULT 0 CHECK (bundles_per_box >= 0),
    free_over       bigint CHECK (free_over > 0),
    evidence        text NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (seller_id, region, bundle_group, version)
);

-- 판매 조건. 판매 종료는 삭제하지 않고 status 를 바꾼다.
CREATE TABLE offers (
    id                  bigserial PRIMARY KEY,
    variant_id          bigint NOT NULL REFERENCES variants(id),
    seller_id           bigint NOT NULL REFERENCES sellers(id),
    source_license_id   bigint NOT NULL REFERENCES source_licenses(id),
    shipping_policy_id  bigint REFERENCES shipping_policies(id),
    external_listing_id text NOT NULL DEFAULT '',
    external_option_id  text NOT NULL DEFAULT '',
    url                 text NOT NULL,
    price               bigint NOT NULL CHECK (price > 0),
    stock               bigint CHECK (stock >= 0),             -- NULL 은 제한 없음
    status              text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'sold_out', 'suspended')),
    option_fee          bigint CHECK (option_fee >= 0),        -- NULL 은 미확인
    option_per_bundle   boolean NOT NULL DEFAULT false,
    install_fee         bigint CHECK (install_fee >= 0),
    removal_fee         bigint CHECK (removal_fee >= 0),
    verified_at         timestamptz NOT NULL,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX offers_listing_uq ON offers (seller_id, external_listing_id, external_option_id, variant_id);
CREATE INDEX offers_variant_idx ON offers (variant_id);

CREATE TABLE offer_observations (
    id                 bigserial PRIMARY KEY,
    offer_id           bigint NOT NULL REFERENCES offers(id),
    observed_at        timestamptz NOT NULL,
    price              bigint NOT NULL,
    stock              bigint,
    status             text NOT NULL,
    shipping_policy_id bigint REFERENCES shipping_policies(id),
    option_fee         bigint,
    install_fee        bigint,
    removal_fee        bigint,
    admin_id           bigint,
    note               text NOT NULL DEFAULT ''
);
CREATE INDEX offer_observations_offer_idx ON offer_observations (offer_id, observed_at DESC);

CREATE TABLE admins (
    id            bigserial PRIMARY KEY,
    username      text NOT NULL UNIQUE,
    password_hash text NOT NULL,
    can_write     boolean NOT NULL DEFAULT true,
    created_at    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE admin_sessions (
    token_hash bytea PRIMARY KEY,
    admin_id   bigint NOT NULL REFERENCES admins(id) ON DELETE CASCADE,
    csrf_token text NOT NULL,
    expires_at timestamptz NOT NULL
);

CREATE TABLE audit_logs (
    id         bigserial PRIMARY KEY,
    admin_id   bigint,
    action     text NOT NULL,
    entity     text NOT NULL,
    entity_id  bigint,
    before     jsonb,
    after      jsonb,
    created_at timestamptz NOT NULL DEFAULT now()
);

-- 예약 작업과 실패한 후속 작업 재시도.
CREATE TABLE jobs (
    id         bigserial PRIMARY KEY,
    kind       text NOT NULL,
    payload    jsonb NOT NULL DEFAULT '{}',
    run_at     timestamptz NOT NULL DEFAULT now(),
    attempts   integer NOT NULL DEFAULT 0,
    last_error text,
    done_at    timestamptz
);
CREATE INDEX jobs_pending_idx ON jobs (run_at) WHERE done_at IS NULL;

-- 질문(비교 페이지). path 는 /compare/ 아래 경로다.
CREATE TABLE compare_pages (
    id           bigserial PRIMARY KEY,
    category_id  bigint NOT NULL REFERENCES categories(id),
    path         text NOT NULL UNIQUE,
    question     text NOT NULL,
    mode         text NOT NULL CHECK (mode IN ('water_min', 'water_small', 'water_budget', 'appliance_install', 'appliance_removal', 'appliance_stacking')),
    config       jsonb NOT NULL DEFAULT '{}',
    published    boolean NOT NULL DEFAULT false,
    version      integer NOT NULL DEFAULT 1,
    result_hash  text NOT NULL DEFAULT '',
    lastmod      timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE compare_page_variants (
    page_id    bigint NOT NULL REFERENCES compare_pages(id) ON DELETE CASCADE,
    variant_id bigint NOT NULL REFERENCES variants(id),
    PRIMARY KEY (page_id, variant_id)
);

CREATE TABLE page_snapshots (
    id         bigserial PRIMARY KEY,
    page_id    bigint NOT NULL REFERENCES compare_pages(id),
    version    integer NOT NULL,
    result_hash text NOT NULL,
    body       jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

-- 유입과 이동 기록. 식별자 사용 범위와 보관 기간은 공개 전 확정한다.
CREATE TABLE visits (
    id           bigserial PRIMARY KEY,
    visitor_id   text NOT NULL,
    first_source text NOT NULL,          -- search | ai | direct | other | unknown
    page_path    text NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX visits_created_idx ON visits (created_at);

CREATE TABLE outbound_clicks (
    id               bigserial PRIMARY KEY,
    offer_id         bigint NOT NULL REFERENCES offers(id),
    page_path        text NOT NULL DEFAULT '',
    visitor_id       text NOT NULL DEFAULT '',
    first_source     text NOT NULL DEFAULT 'unknown',
    experiment_group text,
    created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX outbound_clicks_created_idx ON outbound_clicks (created_at);

CREATE TABLE crawler_hits (
    id         bigserial PRIMARY KEY,
    bot_name   text NOT NULL,
    bot_kind   text NOT NULL,            -- search | user | training | other
    path       text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX crawler_hits_created_idx ON crawler_hits (created_at);

CREATE TABLE price_reports (
    id          bigserial PRIMARY KEY,
    offer_id    bigint NOT NULL REFERENCES offers(id),
    reporter    text NOT NULL,           -- 해시된 식별자
    message     text NOT NULL DEFAULT '',
    status      text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'resolved', 'dismissed')),
    created_at  timestamptz NOT NULL DEFAULT now(),
    handled_at  timestamptz,
    handled_by  bigint,
    resolution  text NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX price_reports_open_uq ON price_reports (offer_id, reporter) WHERE status = 'open';

-- 재확인 작업 시간 기록(유지 비용 집계용).
CREATE TABLE reverify_log (
    id         bigserial PRIMARY KEY,
    offer_id   bigint NOT NULL REFERENCES offers(id),
    admin_id   bigint,
    seconds    integer NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now()
);
