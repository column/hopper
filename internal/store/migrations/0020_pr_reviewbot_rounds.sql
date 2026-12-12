-- Reviewbot's unsettled rounds on the task's PR: the heads it requested
-- changes on since it last approved, and when that was, so a plan's ticket
-- counts them past GitHub's window of reviews and a later dismissal of the
-- approval does not bring the older rounds back.
ALTER TABLE pr ADD COLUMN reviewbot_rounds TEXT NOT NULL DEFAULT '{}';
