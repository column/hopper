-- A task whose repo lands on main records the commit it landed as and when
-- it was deployed.
ALTER TABLE task ADD COLUMN landed_sha TEXT NOT NULL DEFAULT '';
ALTER TABLE task ADD COLUMN deployed_at TEXT NOT NULL DEFAULT '';
