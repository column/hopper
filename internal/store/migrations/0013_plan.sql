-- A plan is a task of kind plan and this row: what Ben asked for, the plan
-- doc and ticket file its agent last put on a card, the tickets filing made
-- of them, and why the last filing failed. Each change's event carries a note
-- for the plan's changelog.
CREATE TABLE plan (
    task_id         TEXT PRIMARY KEY REFERENCES task (id),
    prompt          TEXT NOT NULL DEFAULT '',
    doc_id          TEXT NOT NULL DEFAULT '',
    tickets         TEXT NOT NULL DEFAULT '',
    tickets_doc_id  TEXT NOT NULL DEFAULT '',
    filed           TEXT NOT NULL DEFAULT '[]',
    filing_error    TEXT NOT NULL DEFAULT '',
    created_at      TEXT NOT NULL,
    updated_at      TEXT NOT NULL
);
