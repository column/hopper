CREATE TABLE IF NOT EXISTS cursor (
    stream     TEXT PRIMARY KEY,
    seq        INTEGER NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS approval (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    request_id TEXT NOT NULL,
    task_id    TEXT NOT NULL,
    site       TEXT NOT NULL,
    step       INTEGER NOT NULL,
    run_id     TEXT NOT NULL,
    digest     TEXT NOT NULL,
    decision   TEXT NOT NULL,
    reason     TEXT NOT NULL DEFAULT '',
    run        TEXT NOT NULL,
    at         TEXT NOT NULL,
    UNIQUE (request_id, step)
);

CREATE TABLE IF NOT EXISTS runlog (
    run_id           TEXT PRIMARY KEY,
    request_id       TEXT NOT NULL,
    task_id          TEXT NOT NULL,
    step             INTEGER NOT NULL,
    site             TEXT NOT NULL,
    argv             TEXT NOT NULL,
    target           TEXT NOT NULL,
    digest           TEXT NOT NULL,
    state            TEXT NOT NULL,
    started_at       TEXT NOT NULL DEFAULT '',
    ended_at         TEXT NOT NULL DEFAULT '',
    exit_code        INTEGER,
    stdout_path      TEXT NOT NULL DEFAULT '',
    stderr_path      TEXT NOT NULL DEFAULT '',
    summary          TEXT NOT NULL DEFAULT '',
    version          INTEGER NOT NULL DEFAULT 1,
    reported_version INTEGER NOT NULL DEFAULT 0,
    UNIQUE (request_id, step)
);
