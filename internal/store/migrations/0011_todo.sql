-- A todo is one product-level step of a task's or chat's work: not started,
-- in progress, done or dropped. With the goal, a task's todos are its brief.
CREATE TABLE todo (
    id         TEXT PRIMARY KEY,
    task_id    TEXT NOT NULL REFERENCES task (id),
    text       TEXT NOT NULL,
    state      TEXT NOT NULL,
    added_by   TEXT NOT NULL,
    note       TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX todo_task ON todo (task_id, created_at);
