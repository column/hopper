-- A timer is something hopper does when it comes due: at due_at, or, while
-- due_at is NULL, after_offset seconds after its owner's after_event happens.
-- Its kind says what firing does. Date waits (hopper wait --until) are the
-- first kind, 'wait', so their wait rows move here and the wait table keeps
-- only conditions hopper checks again.
CREATE TABLE timer (
    id           TEXT PRIMARY KEY,
    owner_kind   TEXT NOT NULL,
    owner_id     TEXT NOT NULL REFERENCES task (id),
    kind         TEXT NOT NULL,
    due_at       TEXT,
    after_event  TEXT,
    after_offset INTEGER NOT NULL DEFAULT 0,
    state        TEXT NOT NULL,
    payload      TEXT NOT NULL DEFAULT '{}',
    reason       TEXT NOT NULL DEFAULT '',
    created_at   TEXT NOT NULL,
    fired_at     TEXT
);

CREATE INDEX timer_due ON timer (state, due_at);
CREATE INDEX timer_owner ON timer (owner_id, state);

INSERT INTO timer (id, owner_kind, owner_id, kind, due_at, state, reason, created_at)
SELECT
    'timr_' || substr(upper(hex(randomblob(14))), 1, 27),
    CASE WHEN t.kind = 'plan' THEN 'plan' ELSE 'task' END,
    w.task_id,
    'wait',
    w.until,
    'pending',
    w.reason,
    w.created_at
FROM wait w
JOIN task t ON t.id = w.task_id
WHERE w.kind = 'date';

DELETE FROM wait WHERE kind = 'date';

ALTER TABLE wait DROP COLUMN until;
