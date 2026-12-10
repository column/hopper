-- A brief is a goal, a status, what is left and what is done.
ALTER TABLE brief RENAME COLUMN next TO todo;
ALTER TABLE brief DROP COLUMN decided;
