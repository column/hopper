-- A plan ticket marked look comes to Ben on its dev server before it ships,
-- however it was filed: by a plan's card or by hopper plan file. Filing
-- records it here by its Linear identifier; filing again sets or clears it.
CREATE TABLE look_ticket (
    ticket TEXT PRIMARY KEY,
    created_at TEXT NOT NULL
);
