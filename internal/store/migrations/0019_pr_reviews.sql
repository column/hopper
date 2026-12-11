-- Each reviewer's standing verdict on the task's PR (approved or changes
-- requested), so the page can say who approved it.
ALTER TABLE pr ADD COLUMN reviews TEXT NOT NULL DEFAULT '[]';
