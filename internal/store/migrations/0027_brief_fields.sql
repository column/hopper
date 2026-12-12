-- A ticket's brief says what is live and the next step; a plan's says where
-- it stands, its decisions so far (a JSON list of {id, text}) and the next
-- step.
ALTER TABLE brief ADD COLUMN live TEXT NOT NULL DEFAULT '';
ALTER TABLE brief ADD COLUMN next TEXT NOT NULL DEFAULT '';
ALTER TABLE brief ADD COLUMN where_stands TEXT NOT NULL DEFAULT '';
ALTER TABLE brief ADD COLUMN decisions TEXT NOT NULL DEFAULT '[]';
