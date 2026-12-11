-- A later is a ticket a task filed in Backlog for work that cannot happen
-- now. At wake_at the daemon moves it to Todo, and ingest makes it a task of
-- its own. task_id is the task that filed it.
CREATE TABLE later (
    id         TEXT PRIMARY KEY,
    task_id    TEXT NOT NULL REFERENCES task (id),
    ticket     TEXT NOT NULL,
    title      TEXT NOT NULL,
    url        TEXT NOT NULL DEFAULT '',
    parent_id  TEXT NOT NULL,
    wake_at    TEXT NOT NULL,
    state      TEXT NOT NULL,
    note       TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX later_state ON later (state, wake_at);
