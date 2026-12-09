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

CREATE TABLE IF NOT EXISTS session (
    id            TEXT PRIMARY KEY,
    task_id       TEXT NOT NULL REFERENCES task (id),
    role          TEXT NOT NULL,
    harness       TEXT NOT NULL,
    tmux_name     TEXT NOT NULL DEFAULT '',
    native_id     TEXT NOT NULL DEFAULT '',
    turn          INTEGER NOT NULL DEFAULT 0,
    turn_state    TEXT NOT NULL,
    last_event_at TEXT NOT NULL DEFAULT '',
    created_at    TEXT NOT NULL,
    ended_at      TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS session_task_id ON session (task_id);

CREATE TABLE IF NOT EXISTS request (
    id          TEXT PRIMARY KEY,
    task_id     TEXT NOT NULL REFERENCES task (id),
    session_id  TEXT NOT NULL DEFAULT '',
    type        TEXT NOT NULL,
    payload     TEXT NOT NULL,
    state       TEXT NOT NULL,
    answer      TEXT NOT NULL DEFAULT '',
    raised_by   TEXT NOT NULL,
    created_at  TEXT NOT NULL,
    answered_at TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS request_task_state ON request (task_id, state);

CREATE TABLE IF NOT EXISTS run (
    id         TEXT PRIMARY KEY,
    request_id TEXT NOT NULL REFERENCES request (id),
    step       INTEGER NOT NULL,
    site       TEXT NOT NULL,
    tool       TEXT NOT NULL,
    target     TEXT NOT NULL,
    argv       TEXT NOT NULL,
    state      TEXT NOT NULL,
    started_at TEXT NOT NULL DEFAULT '',
    ended_at   TEXT NOT NULL DEFAULT '',
    exit_code  INTEGER,
    summary    TEXT NOT NULL DEFAULT '',
    output_ref TEXT NOT NULL DEFAULT '',
    UNIQUE (request_id, step)
);

CREATE TABLE IF NOT EXISTS wait (
    task_id    TEXT NOT NULL REFERENCES task (id),
    kind       TEXT NOT NULL,
    key        TEXT NOT NULL,
    until      TEXT NOT NULL DEFAULT '',
    reason     TEXT NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (task_id, kind, key)
);

CREATE TABLE IF NOT EXISTS brief (
    task_id              TEXT PRIMARY KEY REFERENCES task (id),
    goal                 TEXT NOT NULL DEFAULT '',
    status               TEXT NOT NULL DEFAULT '',
    done                 TEXT NOT NULL DEFAULT '[]',
    next                 TEXT NOT NULL DEFAULT '[]',
    decided              TEXT NOT NULL DEFAULT '[]',
    session_id           TEXT NOT NULL DEFAULT '',
    turn                 INTEGER NOT NULL DEFAULT 0,
    stale                INTEGER NOT NULL DEFAULT 0,
    stop_blocked_session TEXT NOT NULL DEFAULT '',
    stop_blocked_turn    INTEGER NOT NULL DEFAULT 0,
    updated_at           TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS pairing (
    id         INTEGER PRIMARY KEY CHECK (id = 1),
    token_hash TEXT NOT NULL,
    created_at TEXT NOT NULL
);
