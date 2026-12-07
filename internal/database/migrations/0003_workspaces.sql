-- Workspaces: reproducible development environments.
CREATE TABLE workspaces (
    name            TEXT PRIMARY KEY,
    definition      TEXT NOT NULL,
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL,
    last_state      TEXT NOT NULL DEFAULT 'stopped',
    last_started_at INTEGER,
    last_stopped_at INTEGER
);
