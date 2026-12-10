-- A chat Ben closed keeping its worktree: clearing it away leaves the worktree.
ALTER TABLE chat ADD COLUMN keep_worktree INTEGER NOT NULL DEFAULT 0;
