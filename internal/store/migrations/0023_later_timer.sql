-- A later's due time moves to a timer of kind 'to_todo', owned by the task
-- that filed it, whose payload names the ticket it moves to Todo. The later
-- row keeps the ticket's record; the timer says when.
INSERT INTO timer (id, owner_kind, owner_id, kind, due_at, state, payload, reason, created_at)
SELECT
    'timr_' || substr(upper(hex(randomblob(14))), 1, 27),
    CASE WHEN t.kind = 'plan' THEN 'plan' ELSE 'task' END,
    l.task_id,
    'to_todo',
    l.wake_at,
    'pending',
    json_object('ticket', l.ticket),
    'Move ' || l.ticket || ' to Todo',
    l.created_at
FROM later l
JOIN task t ON t.id = l.task_id
WHERE l.state = 'waiting';

-- SQLite drops no column an index names, so the index goes first.
DROP INDEX later_state;

ALTER TABLE later DROP COLUMN wake_at;

CREATE INDEX later_state ON later (state);
