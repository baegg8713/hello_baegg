-- TASK-34·35: 익명 방문자 / 방문 세션 / 페이지 조회 / 비교 조건 변경 / 서비스 지표.
-- 개인정보 최소화: IP 와 전체 User-Agent 는 저장하지 않고, 유입 경로는 referrer 도메인만 남긴다. 보관 기간은 growth.Purge 가 지킨다.

CREATE TABLE visitors (
    id           text PRIMARY KEY,            -- 무작위 익명 식별자(쿠키)
    first_source text NOT NULL,               -- 방문자의 최초 유입 경로
    first_seen   timestamptz NOT NULL,
    last_seen    timestamptz NOT NULL
);

CREATE TABLE visit_sessions (
    id            text PRIMARY KEY,
    visitor_id    text NOT NULL REFERENCES visitors(id) ON DELETE CASCADE,
    kind          text NOT NULL CHECK (kind IN ('human', 'admin', 'test')),
    source        text NOT NULL,              -- 이번 방문의 유입 경로
    referrer_host text NOT NULL DEFAULT '',
    landing_path  text NOT NULL,
    started_at    timestamptz NOT NULL,
    last_seen_at  timestamptz NOT NULL,
    page_views    integer NOT NULL DEFAULT 0
);
CREATE INDEX visit_sessions_started_idx ON visit_sessions (started_at);
CREATE INDEX visit_sessions_visitor_idx ON visit_sessions (visitor_id);

CREATE TABLE page_views (
    id         bigserial PRIMARY KEY,
    session_id text NOT NULL REFERENCES visit_sessions(id) ON DELETE CASCADE,
    path       text NOT NULL,
    page_kind  text NOT NULL,                 -- home | category | compare | about | api | other
    page_path  text NOT NULL DEFAULT '',      -- 비교 질문 경로(예: water/delivered-price)
    created_at timestamptz NOT NULL
);
CREATE INDEX page_views_created_idx ON page_views (created_at);
CREATE INDEX page_views_page_idx ON page_views (page_path, created_at);

CREATE TABLE comparison_events (
    id         bigserial PRIMARY KEY,
    session_id text NOT NULL REFERENCES visit_sessions(id) ON DELETE CASCADE,
    page_path  text NOT NULL,
    event      text NOT NULL,                 -- condition_change
    params     jsonb NOT NULL DEFAULT '{}',   -- 정규화된 조건(정의된 매개변수만)
    created_at timestamptz NOT NULL
);
CREATE INDEX comparison_events_created_idx ON comparison_events (created_at);

ALTER TABLE outbound_clicks
    ADD COLUMN session_id   text,
    ADD COLUMN visit_source text NOT NULL DEFAULT 'unknown',
    ADD COLUMN units        integer NOT NULL DEFAULT 1;
CREATE INDEX outbound_clicks_session_idx ON outbound_clicks (session_id);

-- 요청·캐시 지표(시간 단위 집계). 서버가 메모리에 모았다가 주기적으로 반영한다.
CREATE TABLE request_stats (
    hour         timestamptz NOT NULL,
    route        text NOT NULL,
    status_class integer NOT NULL,            -- 2, 3, 4, 5
    requests     bigint NOT NULL DEFAULT 0,
    total_ms     bigint NOT NULL DEFAULT 0,
    max_ms       bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (hour, route, status_class)
);
CREATE TABLE cache_stats (
    hour   timestamptz PRIMARY KEY,
    hits   bigint NOT NULL DEFAULT 0,
    misses bigint NOT NULL DEFAULT 0
);
