-- A task's retro: hopper asks its coder for one once the work lands or
-- merges, and holds the close card until the retro's turn has ended and the
-- cards it raised are decided.
ALTER TABLE task ADD COLUMN retro TEXT NOT NULL DEFAULT '';
ALTER TABLE task ADD COLUMN held_close TEXT NOT NULL DEFAULT '';
