-- TASK-40~42: 외부 상품 데이터(피드) 수집, 상품 매칭, 동기화.
-- 외부 데이터는 기존 상품·판매 조건 테이블에 직접 쓰지 않고 batch → item 단계를 거쳐 검증·매칭·반영한다.

CREATE TABLE feed_sources (
    id             bigserial PRIMARY KEY,
    name           text NOT NULL UNIQUE,
    kind           text NOT NULL CHECK (kind IN ('manual', 'csv', 'json', 'api')),
    seller_id      bigint NOT NULL REFERENCES sellers(id),
    license_id     bigint NOT NULL REFERENCES source_licenses(id),
    shipping_policy_id bigint,                             -- 새 판매 조건의 기본 배송 정책(판매처 소유여야 함)
    auto_create    boolean NOT NULL DEFAULT false,          -- 매칭되는 상품이 없을 때 자동 등록(기본은 운영자 검토)
    active         boolean NOT NULL DEFAULT true,
    created_at     timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (shipping_policy_id, seller_id) REFERENCES shipping_policies (id, seller_id)
);

CREATE TABLE feed_batches (
    id             bigserial PRIMARY KEY,
    source_id      bigint NOT NULL REFERENCES feed_sources(id),
    kind           text NOT NULL CHECK (kind IN ('full', 'delta')),   -- 전체 목록 / 변경분
    complete       boolean NOT NULL DEFAULT false,                    -- 전체 목록이 끝까지 수신되었는가
    expected_count integer,
    idempotency_key text NOT NULL,                                    -- 같은 내용을 두 번 받아도 한 번만 처리한다
    status         text NOT NULL DEFAULT 'received' CHECK (status IN ('received', 'applied', 'partial', 'failed')),
    error          text NOT NULL DEFAULT '',
    stats          jsonb NOT NULL DEFAULT '{}',
    received_at    timestamptz NOT NULL,
    finished_at    timestamptz,
    UNIQUE (source_id, idempotency_key)
);

CREATE TABLE feed_items (
    id            bigserial PRIMARY KEY,
    batch_id      bigint NOT NULL REFERENCES feed_batches(id) ON DELETE CASCADE,
    listing_id    text NOT NULL,
    option_id     text NOT NULL DEFAULT '',
    op            text NOT NULL DEFAULT 'upsert' CHECK (op IN ('upsert', 'delete')),
    raw           jsonb NOT NULL,
    status        text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'invalid', 'needs_review', 'applied', 'unchanged', 'stale', 'rejected', 'ended')),
    error         text NOT NULL DEFAULT '',
    offer_id      bigint REFERENCES offers(id),
    variant_id    bigint REFERENCES variants(id),
    match_score   integer NOT NULL DEFAULT 0,
    match_reason  text NOT NULL DEFAULT '',
    candidates    jsonb NOT NULL DEFAULT '[]',                         -- 검토용 후보(규격 ID, 점수, 이유)
    reviewed_by   bigint,
    reviewed_at   timestamptz,
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX feed_items_review_idx ON feed_items (status) WHERE status = 'needs_review';
CREATE INDEX feed_items_batch_idx ON feed_items (batch_id);

-- 피드 항목과 판매 조건의 연결. (원천, 게시물, 옵션)이 같으면 같은 판매 조건이다.
CREATE TABLE offer_feed_links (
    offer_id           bigint PRIMARY KEY REFERENCES offers(id),
    source_id          bigint NOT NULL REFERENCES feed_sources(id),
    listing_id         text NOT NULL,
    option_id          text NOT NULL DEFAULT '',
    last_seen_batch_id bigint REFERENCES feed_batches(id),
    last_seen_at       timestamptz NOT NULL,
    ended_by_feed      boolean NOT NULL DEFAULT false,                -- 피드의 판매 종료로 중지했는가(재판매 시 되살린다)
    UNIQUE (source_id, listing_id, option_id)
);

-- 매칭에 쓰는 표준 식별 속성
INSERT INTO attribute_definitions (code, name, data_type, searchable, comparable, description)
VALUES ('gtin', 'GTIN(바코드)', 'string', true, true, '국제 상품 식별 번호. 매칭의 가장 강한 근거')
ON CONFLICT (code) DO NOTHING;

-- 운영자가 거부한 피드 항목은 같은 항목이 다시 와도 다시 검토 대기열에 올리지 않는다.
CREATE TABLE feed_rejections (
    source_id  bigint NOT NULL REFERENCES feed_sources(id),
    listing_id text NOT NULL,
    option_id  text NOT NULL DEFAULT '',
    reason     text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (source_id, listing_id, option_id)
);
