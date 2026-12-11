-- A paused task stops at the end of its turn and keeps its worktree: nothing
-- is sent to it and nothing starts it until it is resumed.
ALTER TABLE task ADD COLUMN paused_at TEXT NOT NULL DEFAULT '';
ALTER TABLE task ADD COLUMN pause_reason TEXT NOT NULL DEFAULT '';

-- A living plan keeps what its children suggested, the pauses its planner
-- asked Ben for, the tickets whose landing it was told of, and its retro.
ALTER TABLE plan ADD COLUMN suggestions TEXT NOT NULL DEFAULT '[]';
ALTER TABLE plan ADD COLUMN pauses TEXT NOT NULL DEFAULT '[]';
ALTER TABLE plan ADD COLUMN heard TEXT NOT NULL DEFAULT '[]';
ALTER TABLE plan ADD COLUMN retro_asked INTEGER NOT NULL DEFAULT 0;
ALTER TABLE plan ADD COLUMN retro_doc_id TEXT NOT NULL DEFAULT '';
