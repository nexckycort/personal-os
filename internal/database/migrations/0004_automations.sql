-- Automations, their run history and scheduler jobs.
CREATE TABLE automations (
    name       TEXT PRIMARY KEY,
    definition TEXT NOT NULL,
    enabled    INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);

-- History is kept after an automation is deleted (no foreign key).
CREATE TABLE automation_runs (
    id          TEXT PRIMARY KEY,
    automation  TEXT NOT NULL,
    trigger     TEXT NOT NULL,
    status      TEXT NOT NULL,
    dry_run     INTEGER NOT NULL DEFAULT 0,
    started_at  INTEGER NOT NULL,
    finished_at INTEGER,
    steps       TEXT NOT NULL DEFAULT '[]',
    error       TEXT
);
CREATE INDEX automation_runs_started ON automation_runs(automation, started_at);

CREATE TABLE scheduler_jobs (
    id            TEXT PRIMARY KEY,
    automation    TEXT NOT NULL REFERENCES automations(name) ON DELETE CASCADE,
    kind          TEXT NOT NULL,
    value         TEXT NOT NULL,
    timezone      TEXT NOT NULL DEFAULT '',
    missed_policy TEXT NOT NULL DEFAULT 'skip',
    enabled       INTEGER NOT NULL DEFAULT 0,
    last_run      INTEGER,
    next_run      INTEGER,
    created_at    INTEGER NOT NULL
);
CREATE INDEX scheduler_jobs_next ON scheduler_jobs(enabled, next_run);
