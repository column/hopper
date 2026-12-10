-- A reply is the last thing an agent said in a turn of a chat.
CREATE TABLE reply (
    id         TEXT PRIMARY KEY,
    task_id    TEXT NOT NULL REFERENCES task (id),
    session_id TEXT NOT NULL,
    turn       INTEGER NOT NULL,
    body       TEXT NOT NULL,
    created_at TEXT NOT NULL
);

CREATE INDEX reply_task ON reply (task_id, created_at);
