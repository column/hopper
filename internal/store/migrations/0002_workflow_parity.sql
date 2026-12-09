ALTER TABLE task ADD COLUMN start_error TEXT NOT NULL DEFAULT '';
ALTER TABLE task ADD COLUMN start_attempts INTEGER NOT NULL DEFAULT 0;

-- Before this index a ticket could have several tasks. The newest keeps it;
-- each other one loses it, with the task.updated event the store would write.
CREATE TEMP TABLE ticket_lost AS
SELECT id
FROM task
WHERE
    ticket <> ''
    AND EXISTS (
        SELECT 1
        FROM task AS newer
        WHERE
            newer.ticket = task.ticket
            AND (newer.created_at > task.created_at OR (newer.created_at = task.created_at AND newer.id > task.id))
    );

INSERT INTO event (task_id, type, payload, at)
SELECT
    id,
    'task.updated',
    json_object(
        'id', id,
        'kind', kind,
        'ticket', '',
        'title', title,
        'repo', repo,
        'parent_id', parent_id,
        'branch', branch,
        'worktree', worktree,
        'stage', stage,
        'autonomy', autonomy,
        'pr_url', pr_url,
        'snooze_until', nullif(snooze_until, ''),
        'snooze_reason', snooze_reason,
        'created_at', created_at,
        'closed_at', nullif(closed_at, ''),
        'start_error', start_error,
        'start_attempts', start_attempts
    ),
    strftime('%Y-%m-%dT%H:%M:%f000Z', 'now')
FROM task
WHERE id IN (SELECT id FROM ticket_lost)
ORDER BY created_at, id;

UPDATE task
SET ticket = ''
WHERE id IN (SELECT id FROM ticket_lost);

DROP TABLE ticket_lost;

CREATE UNIQUE INDEX task_ticket ON task (ticket) WHERE ticket <> '';

ALTER TABLE session ADD COLUMN model TEXT NOT NULL DEFAULT '';
ALTER TABLE session ADD COLUMN resumed_from TEXT NOT NULL DEFAULT '';

CREATE TABLE parent (
    id             TEXT PRIMARY KEY,
    linear_id      TEXT NOT NULL,
    ticket         TEXT NOT NULL DEFAULT '',
    title          TEXT NOT NULL DEFAULT '',
    kind           TEXT NOT NULL,
    comment_cursor TEXT NOT NULL DEFAULT '',
    tracked_at     TEXT NOT NULL,
    untracked_at   TEXT NOT NULL DEFAULT ''
);

CREATE TABLE agent (
    task_id    TEXT NOT NULL REFERENCES task (id),
    role       TEXT NOT NULL,
    harness    TEXT NOT NULL,
    model      TEXT NOT NULL DEFAULT '',
    fail_count INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (task_id, role)
);

CREATE TABLE message (
    id           TEXT PRIMARY KEY,
    task_id      TEXT NOT NULL REFERENCES task (id),
    role         TEXT NOT NULL,
    kind         TEXT NOT NULL,
    body         TEXT NOT NULL,
    state        TEXT NOT NULL,
    attempts     INTEGER NOT NULL DEFAULT 0,
    last_error   TEXT NOT NULL DEFAULT '',
    created_at   TEXT NOT NULL,
    delivered_at TEXT NOT NULL DEFAULT ''
);

CREATE INDEX message_task_role_state ON message (task_id, role, state);

CREATE TABLE loop (
    task_id    TEXT PRIMARY KEY REFERENCES task (id),
    round      INTEGER NOT NULL DEFAULT 0,
    phase      TEXT NOT NULL,
    waiting_on TEXT NOT NULL,
    extended   INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT NOT NULL
);

CREATE TABLE loop_event (
    id         TEXT PRIMARY KEY,
    task_id    TEXT NOT NULL REFERENCES task (id),
    round      INTEGER NOT NULL,
    type       TEXT NOT NULL,
    body       TEXT NOT NULL DEFAULT '',
    session_id TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);

CREATE INDEX loop_event_task_round ON loop_event (task_id, round);

CREATE TABLE doc (
    id         TEXT PRIMARY KEY,
    task_id    TEXT NOT NULL REFERENCES task (id),
    kind       TEXT NOT NULL,
    title      TEXT NOT NULL DEFAULT '',
    path       TEXT NOT NULL,
    round      INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL
);

CREATE INDEX doc_task_id ON doc (task_id);

CREATE TABLE comment (
    id         TEXT PRIMARY KEY,
    task_id    TEXT NOT NULL REFERENCES task (id),
    doc_id     TEXT NOT NULL REFERENCES doc (id),
    thread_id  TEXT NOT NULL,
    anchor     TEXT NOT NULL DEFAULT '{}',
    quote      TEXT NOT NULL DEFAULT '',
    body       TEXT NOT NULL,
    author     TEXT NOT NULL,
    state      TEXT NOT NULL,
    round      INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL
);

CREATE INDEX comment_task_state ON comment (task_id, state);

CREATE TABLE pr (
    task_id     TEXT PRIMARY KEY REFERENCES task (id),
    number      INTEGER NOT NULL,
    url         TEXT NOT NULL,
    head_sha    TEXT NOT NULL DEFAULT '',
    state       TEXT NOT NULL,
    ci          TEXT NOT NULL DEFAULT 'none',
    mergeable   TEXT NOT NULL DEFAULT 'unknown',
    review      TEXT NOT NULL DEFAULT '',
    reviewers   TEXT NOT NULL DEFAULT '[]',
    failing     TEXT NOT NULL DEFAULT '[]',
    rebase_head TEXT NOT NULL DEFAULT '',
    checked_at  TEXT NOT NULL DEFAULT ''
);

CREATE TABLE note (
    id          TEXT PRIMARY KEY,
    task_id     TEXT NOT NULL REFERENCES task (id),
    source      TEXT NOT NULL,
    external_id TEXT NOT NULL,
    author      TEXT NOT NULL DEFAULT '',
    body        TEXT NOT NULL,
    url         TEXT NOT NULL DEFAULT '',
    state       TEXT NOT NULL,
    created_at  TEXT NOT NULL,
    UNIQUE (source, external_id)
);

CREATE INDEX note_task_state ON note (task_id, state);

CREATE TABLE posted (
    linear_comment_id TEXT PRIMARY KEY,
    task_id           TEXT NOT NULL REFERENCES task (id),
    ticket            TEXT NOT NULL,
    created_at        TEXT NOT NULL
);

CREATE TABLE chat (
    task_id    TEXT PRIMARY KEY REFERENCES task (id),
    repo       TEXT NOT NULL,
    spare      INTEGER NOT NULL DEFAULT 0,
    claimed_at TEXT NOT NULL DEFAULT '',
    seen_turn  INTEGER NOT NULL DEFAULT 0
);
