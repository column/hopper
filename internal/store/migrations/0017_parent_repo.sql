-- A tracked parent may name the repo its tickets' tasks run in, which a
-- ticket's own repo:<name> label overrides. Empty is the config's default.
ALTER TABLE parent ADD COLUMN repo TEXT NOT NULL DEFAULT '';
