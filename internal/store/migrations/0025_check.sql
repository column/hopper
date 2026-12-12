-- A check is what proves a ticket works once it is live, which its coder
-- runs and reports when its timer (kind 'check') comes due, at an offset
-- after the deploy. deploy_id is the deploy it ran against, once it ran.
CREATE TABLE checks (
    id         TEXT PRIMARY KEY,
    task_id    TEXT NOT NULL REFERENCES task (id),
    timer_id   TEXT NOT NULL REFERENCES timer (id),
    what       TEXT NOT NULL,
    offset_s   INTEGER NOT NULL DEFAULT 0,
    state      TEXT NOT NULL,
    evidence   TEXT NOT NULL DEFAULT '',
    deploy_id  TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    decided_at TEXT NOT NULL DEFAULT ''
);

CREATE INDEX checks_task ON checks (task_id, state);
