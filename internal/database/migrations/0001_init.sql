-- Core schema: audit, tasks, approvals, grants, settings.
CREATE TABLE settings (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE TABLE audit_log (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    time         INTEGER NOT NULL,
    request_id   TEXT NOT NULL,
    execution_id TEXT NOT NULL,
    client_id    TEXT NOT NULL,
    client_kind  TEXT NOT NULL,
    action_id    TEXT NOT NULL,
    risk         TEXT NOT NULL,
    status       TEXT NOT NULL,
    error_code   TEXT NOT NULL DEFAULT '',
    duration_ms  INTEGER NOT NULL DEFAULT 0,
    dry_run      INTEGER NOT NULL DEFAULT 0,
    input_hash   TEXT NOT NULL DEFAULT ''
);
CREATE INDEX audit_log_time ON audit_log(time);
CREATE INDEX audit_log_action ON audit_log(action_id, time);

CREATE TABLE tasks (
    id           TEXT PRIMARY KEY,
    action_id    TEXT NOT NULL,
    execution_id TEXT NOT NULL,
    client_id    TEXT NOT NULL,
    status       TEXT NOT NULL,
    progress     REAL,
    message      TEXT NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL,
    started_at   INTEGER,
    finished_at  INTEGER,
    result       TEXT,
    error        TEXT
);
CREATE INDEX tasks_created ON tasks(created_at);
CREATE INDEX tasks_status ON tasks(status);

CREATE TABLE approvals (
    id           TEXT PRIMARY KEY,
    action_id    TEXT NOT NULL,
    input_hash   TEXT NOT NULL,
    input        TEXT NOT NULL,
    requested_by TEXT NOT NULL,
    requester_kind TEXT NOT NULL,
    execution_id TEXT NOT NULL,
    status       TEXT NOT NULL,
    risk         TEXT NOT NULL,
    summary      TEXT NOT NULL,
    created_at   INTEGER NOT NULL,
    expires_at   INTEGER NOT NULL,
    resolved_by  TEXT NOT NULL DEFAULT '',
    resolved_at  INTEGER
);
CREATE INDEX approvals_status ON approvals(status, expires_at);

CREATE TABLE permission_grants (
    subject    TEXT NOT NULL,
    permission TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (subject, permission)
);
