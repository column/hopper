CREATE TABLE IF NOT EXISTS schema_version (
    version INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS task (
    id            TEXT PRIMARY KEY,
    kind          TEXT NOT NULL,
    ticket        TEXT NOT NULL DEFAULT '',
    title         TEXT NOT NULL,
    repo          TEXT NOT NULL DEFAULT '',
    parent_id     TEXT NOT NULL DEFAULT '',
    branch        TEXT NOT NULL DEFAULT '',
    worktree      TEXT NOT NULL DEFAULT '',
    stage         TEXT NOT NULL DEFAULT '',
    autonomy      TEXT NOT NULL DEFAULT '',
    pr_url        TEXT NOT NULL DEFAULT '',
    snooze_until  TEXT NOT NULL DEFAULT '',
    snooze_reason TEXT NOT NULL DEFAULT '',
    created_at    TEXT NOT NULL,
    closed_at     TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS task_created_at ON task (created_at);

CREATE TABLE IF NOT EXISTS event (
    seq     INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id TEXT NOT NULL DEFAULT '',
    type    TEXT NOT NULL,
    payload TEXT NOT NULL DEFAULT '{}',
    at      TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS event_task_seq ON event (task_id, seq);
