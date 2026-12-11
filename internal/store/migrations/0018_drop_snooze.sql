-- A task held until a time is a date wait (hopper wait), so the snooze
-- columns, which nothing ever set, go.
ALTER TABLE task DROP COLUMN snooze_until;
ALTER TABLE task DROP COLUMN snooze_reason;
