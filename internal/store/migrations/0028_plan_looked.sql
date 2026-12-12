-- The plan page records the last snapshot it showed Ben: its event sequence,
-- and when.
ALTER TABLE plan ADD COLUMN looked_seq INTEGER NOT NULL DEFAULT 0;
ALTER TABLE plan ADD COLUMN looked_at TEXT NOT NULL DEFAULT '';
