-- TASK-36: 제휴 링크·정산·수익. 승인 전 제휴 기능은 꺼져 있다(partner.status = draft, 서버 설정 AFFILIATE_ACTIVE=0).

CREATE TABLE affiliate_partners (
    id            bigserial PRIMARY KEY,
    code          text NOT NULL UNIQUE CHECK (code ~ '^[a-z][a-z0-9_-]*$'),
    name          text NOT NULL,
    status        text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'approved', 'suspended')),
    approved_at   timestamptz,
    click_param   text NOT NULL DEFAULT 'subid' CHECK (click_param ~ '^[A-Za-z][A-Za-z0-9_]*$'),
    allowed_hosts text[] NOT NULL DEFAULT '{}',          -- 제휴 링크가 이동할 수 있는 도메인
    import_format text NOT NULL DEFAULT 'generic',        -- 정산 파일 형식(growth.Importer 이름)
    notes         text NOT NULL DEFAULT '',
    created_at    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE affiliate_links (
    id         bigserial PRIMARY KEY,
    partner_id bigint NOT NULL REFERENCES affiliate_partners(id),
    offer_id   bigint NOT NULL REFERENCES offers(id),
    url        text NOT NULL,
    valid_from timestamptz NOT NULL,
    valid_to   timestamptz,
    active     boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (valid_to IS NULL OR valid_to > valid_from)
);
CREATE INDEX affiliate_links_offer_idx ON affiliate_links (offer_id) WHERE active;

ALTER TABLE outbound_clicks
    ADD COLUMN click_token       text UNIQUE,                 -- 제휴사에 넘기는 클릭 식별자
    ADD COLUMN affiliate_link_id bigint REFERENCES affiliate_links(id);

CREATE TABLE affiliate_import_batches (
    id         bigserial PRIMARY KEY,
    partner_id bigint NOT NULL REFERENCES affiliate_partners(id),
    filename   text NOT NULL DEFAULT '',
    total_rows integer NOT NULL,
    inserted   integer NOT NULL,
    updated    integer NOT NULL,
    unchanged  integer NOT NULL,
    rejected   integer NOT NULL,
    created_by bigint,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE affiliate_conversions (
    id                bigserial PRIMARY KEY,
    partner_id        bigint NOT NULL REFERENCES affiliate_partners(id),
    external_order_id text NOT NULL,
    click_token       text,
    offer_id          bigint REFERENCES offers(id),
    order_amount      bigint NOT NULL CHECK (order_amount >= 0),
    commission        bigint NOT NULL CHECK (commission >= 0),
    status            text NOT NULL CHECK (status IN ('pending', 'approved', 'canceled')),
    ordered_at        timestamptz NOT NULL,
    batch_id          bigint REFERENCES affiliate_import_batches(id),
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    UNIQUE (partner_id, external_order_id)                    -- 같은 주문을 두 번 정산하지 않는다
);
CREATE INDEX affiliate_conversions_click_idx ON affiliate_conversions (click_token);
CREATE INDEX affiliate_conversions_ordered_idx ON affiliate_conversions (ordered_at);

-- 광고 수익 등 제휴 정산 밖의 수익. experiment_group 이 비어 있으면 그룹별로 구분할 수 없는 수익이다.
CREATE TABLE revenue_reports (
    id               bigserial PRIMARY KEY,
    period_start     date NOT NULL,
    period_end       date NOT NULL CHECK (period_end >= period_start),
    source           text NOT NULL CHECK (source IN ('ad', 'other')),
    category_id      bigint REFERENCES categories(id),
    experiment_group text,
    amount           bigint NOT NULL,
    status           text NOT NULL DEFAULT 'confirmed' CHECK (status IN ('estimated', 'confirmed', 'canceled')),
    note             text NOT NULL DEFAULT '',
    created_by       bigint,
    created_at       timestamptz NOT NULL DEFAULT now()
);
