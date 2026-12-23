-- TASK-38·39: 광고 실험과 AI 노출 시험.

CREATE TABLE experiments (
    id           bigserial PRIMARY KEY,
    name         text NOT NULL UNIQUE,
    status       text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'running', 'stopped')),
    starts_at    timestamptz NOT NULL,
    ends_at      timestamptz,
    category_ids bigint[] NOT NULL DEFAULT '{}',          -- 비어 있으면 모든 상품군
    page_paths   text[] NOT NULL DEFAULT '{}',            -- 비어 있으면 상품군 안의 모든 질문
    min_sample   integer NOT NULL DEFAULT 100 CHECK (min_sample > 0),   -- 그룹별 최소 방문(세션) 수
    created_by   bigint,
    created_at   timestamptz NOT NULL DEFAULT now(),
    CHECK (ends_at IS NULL OR ends_at > starts_at)
);

-- 방문자는 실험 기간 동안 같은 그룹을 유지한다. none: 광고 없음, banner: 순위표 아래 배너 1개.
CREATE TABLE experiment_assignments (
    experiment_id bigint NOT NULL REFERENCES experiments(id) ON DELETE CASCADE,
    visitor_id    text NOT NULL,
    group_name    text NOT NULL CHECK (group_name IN ('none', 'banner')),
    assigned_at   timestamptz NOT NULL,
    PRIMARY KEY (experiment_id, visitor_id)
);

ALTER TABLE page_views
    ADD COLUMN experiment_id    bigint,
    ADD COLUMN experiment_group text;
CREATE INDEX page_views_experiment_idx ON page_views (experiment_id, experiment_group) WHERE experiment_id IS NOT NULL;

CREATE TABLE ai_test_questions (
    id          bigserial PRIMARY KEY,
    question    text NOT NULL,
    category_id bigint REFERENCES categories(id),
    active      boolean NOT NULL DEFAULT true,
    created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE ai_test_runs (
    id              bigserial PRIMARY KEY,
    question_id     bigint NOT NULL REFERENCES ai_test_questions(id),
    service         text NOT NULL,
    run_date        date NOT NULL,
    run_no          integer NOT NULL DEFAULT 1,
    search_executed boolean NOT NULL,                      -- AI 가 웹 검색을 실행했는가
    success         boolean NOT NULL,                      -- 응답을 정상으로 받았는가(시험 실패 구분)
    link_included   boolean NOT NULL,                      -- 답변에 우리 사이트 링크가 있는가
    note            text NOT NULL DEFAULT '',
    created_by      bigint,
    created_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (question_id, service, run_date, run_no)
);

CREATE TABLE ai_test_citations (
    id       bigserial PRIMARY KEY,
    run_id   bigint NOT NULL REFERENCES ai_test_runs(id) ON DELETE CASCADE,
    url      text NOT NULL,
    position integer NOT NULL CHECK (position >= 1),
    is_ours  boolean NOT NULL,
    note     text NOT NULL DEFAULT ''
);
CREATE INDEX ai_test_citations_run_idx ON ai_test_citations (run_id);
