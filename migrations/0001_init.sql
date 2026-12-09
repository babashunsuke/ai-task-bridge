-- 0001_init.sql : AI Task Bridge initial schema
CREATE TABLE IF NOT EXISTS schema_migrations (
    version    INTEGER PRIMARY KEY,
    applied_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS agents (
    agent_id                TEXT PRIMARY KEY,
    agent_name              TEXT NOT NULL,
    hostname                TEXT NOT NULL DEFAULT '',
    role                    TEXT NOT NULL,
    capabilities_json       TEXT NOT NULL DEFAULT '[]',
    supported_projects_json TEXT NOT NULL DEFAULT '[]',
    supported_task_types_json TEXT NOT NULL DEFAULT '[]',
    token_sha256            TEXT NOT NULL UNIQUE,
    enabled                 INTEGER NOT NULL DEFAULT 1,
    created_at              TEXT NOT NULL,
    updated_at              TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS tasks (
    schema_version   INTEGER NOT NULL DEFAULT 1,
    task_id          TEXT PRIMARY KEY,
    idempotency_key  TEXT UNIQUE,
    project          TEXT NOT NULL,
    task_type        TEXT NOT NULL,
    title            TEXT NOT NULL,
    description      TEXT NOT NULL DEFAULT '',
    priority         TEXT NOT NULL DEFAULT 'normal',
    status           TEXT NOT NULL,
    requester        TEXT NOT NULL,
    assigned_agent   TEXT,
    source_json      TEXT NOT NULL DEFAULT '{}',
    related_items_json TEXT NOT NULL DEFAULT '[]',
    repository       TEXT NOT NULL DEFAULT '',
    git_ref          TEXT NOT NULL DEFAULT '',
    git_commit       TEXT NOT NULL DEFAULT '',
    requested_actions_json TEXT NOT NULL DEFAULT '[]',
    constraints_json TEXT NOT NULL DEFAULT '{}',
    acceptance_criteria_json TEXT NOT NULL DEFAULT '[]',
    attempt          INTEGER NOT NULL DEFAULT 0,
    lease_id         TEXT,
    lease_expires_at TEXT,
    progress         INTEGER NOT NULL DEFAULT 0,
    progress_note    TEXT NOT NULL DEFAULT '',
    block_reason     TEXT NOT NULL DEFAULT '',
    fail_reason      TEXT NOT NULL DEFAULT '',
    gitea_owner      TEXT NOT NULL DEFAULT '',
    gitea_repo       TEXT NOT NULL DEFAULT '',
    gitea_issue_number INTEGER,
    created_at       TEXT NOT NULL,
    updated_at       TEXT NOT NULL,
    completed_at     TEXT
);
CREATE INDEX IF NOT EXISTS idx_tasks_status ON tasks(status);
CREATE INDEX IF NOT EXISTS idx_tasks_project ON tasks(project);
CREATE INDEX IF NOT EXISTS idx_tasks_type ON tasks(task_type);
CREATE INDEX IF NOT EXISTS idx_tasks_agent ON tasks(assigned_agent);
CREATE UNIQUE INDEX IF NOT EXISTS idx_tasks_gitea_issue
    ON tasks(gitea_owner, gitea_repo, gitea_issue_number)
    WHERE gitea_issue_number IS NOT NULL;

CREATE TABLE IF NOT EXISTS task_comments (
    id                   INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id              TEXT NOT NULL REFERENCES tasks(task_id) ON DELETE CASCADE,
    author               TEXT NOT NULL,
    author_name          TEXT NOT NULL DEFAULT '',
    kind                 TEXT NOT NULL,
    body                 TEXT NOT NULL,
    related_work_item_id TEXT NOT NULL DEFAULT '',
    reason               TEXT NOT NULL DEFAULT '',
    answered             INTEGER NOT NULL DEFAULT 0,
    created_at           TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_comments_task ON task_comments(task_id);

CREATE TABLE IF NOT EXISTS task_artifacts (
    id            TEXT PRIMARY KEY,
    task_id       TEXT NOT NULL REFERENCES tasks(task_id) ON DELETE CASCADE,
    run           INTEGER NOT NULL,
    category      TEXT NOT NULL,
    filename      TEXT NOT NULL,
    relative_path TEXT NOT NULL,
    size_bytes    INTEGER NOT NULL,
    content_type  TEXT NOT NULL,
    sha256        TEXT NOT NULL,
    registered_by TEXT NOT NULL,
    created_at    TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_artifacts_task ON task_artifacts(task_id);

CREATE TABLE IF NOT EXISTS task_results (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id        TEXT NOT NULL REFERENCES tasks(task_id) ON DELETE CASCADE,
    run            INTEGER NOT NULL,
    submitted_by   TEXT NOT NULL,
    summary        TEXT NOT NULL,
    repro_status   TEXT NOT NULL DEFAULT 'not-tested',
    payload_json   TEXT NOT NULL DEFAULT '{}',
    markdown       TEXT NOT NULL DEFAULT '',
    review_status  TEXT NOT NULL DEFAULT 'pending',
    review_comment TEXT NOT NULL DEFAULT '',
    reviewed_by    TEXT NOT NULL DEFAULT '',
    reviewed_at    TEXT,
    created_at     TEXT NOT NULL,
    UNIQUE(task_id, run)
);

CREATE TABLE IF NOT EXISTS task_runs (
    task_id       TEXT NOT NULL REFERENCES tasks(task_id) ON DELETE CASCADE,
    run           INTEGER NOT NULL,
    agent_id      TEXT NOT NULL,
    lease_id      TEXT NOT NULL,
    storage_path  TEXT NOT NULL DEFAULT '',
    started_at    TEXT NOT NULL,
    ended_at      TEXT,
    outcome       TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (task_id, run)
);

CREATE TABLE IF NOT EXISTS gitea_outbox (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id         TEXT NOT NULL,
    action          TEXT NOT NULL,
    payload_json    TEXT NOT NULL DEFAULT '{}',
    dedup_key       TEXT NOT NULL UNIQUE,
    status          TEXT NOT NULL DEFAULT 'pending',
    attempts        INTEGER NOT NULL DEFAULT 0,
    last_error      TEXT NOT NULL DEFAULT '',
    next_attempt_at TEXT NOT NULL,
    created_at      TEXT NOT NULL,
    updated_at      TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_outbox_status ON gitea_outbox(status, next_attempt_at);

CREATE TABLE IF NOT EXISTS audit_logs (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    at         TEXT NOT NULL,
    actor      TEXT NOT NULL,
    actor_role TEXT NOT NULL,
    action     TEXT NOT NULL,
    task_id    TEXT NOT NULL DEFAULT '',
    project    TEXT NOT NULL DEFAULT '',
    result     TEXT NOT NULL,
    detail     TEXT NOT NULL DEFAULT '',
    remote_addr TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_audit_at ON audit_logs(at);
