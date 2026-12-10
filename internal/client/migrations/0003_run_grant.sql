CREATE TABLE run_grant (
    id         TEXT PRIMARY KEY,
    request_id TEXT NOT NULL UNIQUE,
    task_id    TEXT NOT NULL,
    asked      TEXT NOT NULL,
    decision   TEXT NOT NULL,
    note       TEXT NOT NULL DEFAULT '',
    decided_at TEXT NOT NULL,
    expires_at TEXT NOT NULL DEFAULT '',
    max_runs   INTEGER NOT NULL DEFAULT 0,
    used       INTEGER NOT NULL DEFAULT 0,
    revoked_at TEXT NOT NULL DEFAULT '',
    reported   INTEGER NOT NULL DEFAULT 0
);

-- seen_at is when this laptop first saw a run, so a grant covers only runs
-- raised after Ben approved it.
CREATE TABLE run_seen (
    request_id TEXT PRIMARY KEY,
    seen_at    TEXT NOT NULL
);

ALTER TABLE approval ADD COLUMN run_grant_id TEXT NOT NULL DEFAULT '';
ALTER TABLE runlog ADD COLUMN run_grant_id TEXT NOT NULL DEFAULT '';
