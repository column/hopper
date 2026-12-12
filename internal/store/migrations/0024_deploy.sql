-- A deploy is where a ticket's shipping ended: what went live, from which
-- commit, and when. Each ship attempt of a task has at most one. A fix to
-- shipped work starts the next attempt (task.ship_attempt).
CREATE TABLE deploy (
    id       TEXT PRIMARY KEY,
    task_id  TEXT NOT NULL REFERENCES task (id),
    attempt  INTEGER NOT NULL,
    repo     TEXT NOT NULL DEFAULT '',
    kind     TEXT NOT NULL,
    sha      TEXT NOT NULL DEFAULT '',
    ref      TEXT NOT NULL DEFAULT '',
    at       TEXT NOT NULL,
    note     TEXT NOT NULL DEFAULT ''
);

CREATE UNIQUE INDEX deploy_task_attempt ON deploy (task_id, attempt);

ALTER TABLE task ADD COLUMN ship_attempt INTEGER NOT NULL DEFAULT 1;

-- The merge commit and time GitHub gives a merged PR.
ALTER TABLE pr ADD COLUMN merge_sha TEXT NOT NULL DEFAULT '';
ALTER TABLE pr ADD COLUMN merged_at TEXT NOT NULL DEFAULT '';

-- An upgrade is one-off work in Go that a migration asks for, such as a
-- backfill that reads the config. The daemon does each pending one once.
CREATE TABLE upgrade (
    name    TEXT PRIMARY KEY,
    done_at TEXT NOT NULL DEFAULT ''
);

INSERT INTO upgrade (name) VALUES ('deploy_backfill');
