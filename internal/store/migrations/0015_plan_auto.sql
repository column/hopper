-- Auto mode lets a plan's agent decide its tickets' suggestions itself,
-- without a card for Ben. It is Ben's setting, off by default.
ALTER TABLE plan ADD COLUMN auto INTEGER NOT NULL DEFAULT 0;
