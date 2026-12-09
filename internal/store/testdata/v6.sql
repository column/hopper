-- A database hopper wrote at schema version 6 (4958da0), dumped with sqlite3 .dump.
PRAGMA foreign_keys=OFF;
BEGIN TRANSACTION;
CREATE TABLE schema_version (
    version INTEGER NOT NULL
);
INSERT INTO schema_version VALUES(6);
CREATE TABLE task (
    id            TEXT PRIMARY KEY,
    kind          TEXT NOT NULL,
    ticket        TEXT NOT NULL DEFAULT '',
    title         TEXT NOT NULL,
    repo          TEXT NOT NULL DEFAULT '',
    parent_id     TEXT NOT NULL DEFAULT '',
    branch        TEXT NOT NULL DEFAULT '',
    worktree      TEXT NOT NULL DEFAULT '',
    stage         TEXT NOT NULL DEFAULT '',
    autonomy      TEXT NOT NULL DEFAULT '',
    pr_url        TEXT NOT NULL DEFAULT '',
    snooze_until  TEXT NOT NULL DEFAULT '',
    snooze_reason TEXT NOT NULL DEFAULT '',
    created_at    TEXT NOT NULL,
    closed_at     TEXT NOT NULL DEFAULT ''
);
INSERT INTO task VALUES('t-b9s3hmgy','task','ENG-1','v6 task','hopper','','b','/w','coding','','','','','2026-12-09T12:00:00.000000Z','');
CREATE TABLE event (
    seq     INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id TEXT NOT NULL DEFAULT '',
    type    TEXT NOT NULL,
    payload TEXT NOT NULL DEFAULT '{}',
    at      TEXT NOT NULL
);
INSERT INTO event VALUES(1,'t-b9s3hmgy','task.created','{"id":"t-b9s3hmgy","kind":"task","ticket":"ENG-1","title":"v6 task","repo":"hopper","branch":"b","worktree":"/w","stage":"coding","created_at":"2026-12-09T12:00:00Z"}','2026-12-09T12:00:00.000000Z');
INSERT INTO event VALUES(2,'t-b9s3hmgy','session.created','{"id":"s-71s97b48","task_id":"t-b9s3hmgy","role":"main","harness":"claude","tmux_name":"tm","native_id":"native-1","turn":0,"turn_state":"idle","created_at":"2026-12-09T12:00:00Z"}','2026-12-09T12:00:00.000000Z');
INSERT INTO event VALUES(3,'t-b9s3hmgy','request.raised','{"id":"r-8gwtrvb8","task_id":"t-b9s3hmgy","session_id":"s-71s97b48","type":"question","payload":{"q":"why"},"state":"open","raised_by":"agent","created_at":"2026-12-09T12:00:00Z"}','2026-12-09T12:00:00.000000Z');
INSERT INTO event VALUES(4,'t-b9s3hmgy','request.raised','{"id":"r-f79ts2qp","task_id":"t-b9s3hmgy","session_id":"s-71s97b48","type":"run","payload":{"steps":1},"state":"open","raised_by":"agent","created_at":"2026-12-09T12:00:00Z"}','2026-12-09T12:00:00.000000Z');
INSERT INTO event VALUES(5,'t-b9s3hmgy','run.created','{"id":"run-v228r6pb","request_id":"r-f79ts2qp","step":1,"site":"laptop","tool":"aws","target":{"account":"1"},"argv":["aws","sts","get-caller-identity"],"state":"pending"}','2026-12-09T12:00:00.000000Z');
INSERT INTO event VALUES(6,'t-b9s3hmgy','wait.created','{"task_id":"t-b9s3hmgy","kind":"run","key":"r-f79ts2qp","reason":"running on the laptop","created_at":"2026-12-09T12:00:00Z"}','2026-12-09T12:00:00.000000Z');
INSERT INTO event VALUES(7,'t-b9s3hmgy','brief.updated','{"task_id":"t-b9s3hmgy","goal":"keep rows","status":"","done":null,"next":["migrate"],"decided":null,"turn":0,"stale":false}','2026-12-09T12:00:00.000000Z');
CREATE TABLE session (
    id            TEXT PRIMARY KEY,
    task_id       TEXT NOT NULL REFERENCES task (id),
    role          TEXT NOT NULL,
    harness       TEXT NOT NULL,
    tmux_name     TEXT NOT NULL DEFAULT '',
    native_id     TEXT NOT NULL DEFAULT '',
    turn          INTEGER NOT NULL DEFAULT 0,
    turn_state    TEXT NOT NULL,
    last_event_at TEXT NOT NULL DEFAULT '',
    created_at    TEXT NOT NULL,
    ended_at      TEXT NOT NULL DEFAULT ''
);
INSERT INTO session VALUES('s-71s97b48','t-b9s3hmgy','main','claude','tm','native-1',0,'idle','','2026-12-09T12:00:00.000000Z','');
CREATE TABLE request (
    id          TEXT PRIMARY KEY,
    task_id     TEXT NOT NULL REFERENCES task (id),
    session_id  TEXT NOT NULL DEFAULT '',
    type        TEXT NOT NULL,
    payload     TEXT NOT NULL,
    state       TEXT NOT NULL,
    answer      TEXT NOT NULL DEFAULT '',
    raised_by   TEXT NOT NULL,
    created_at  TEXT NOT NULL,
    answered_at TEXT NOT NULL DEFAULT ''
);
INSERT INTO request VALUES('r-8gwtrvb8','t-b9s3hmgy','s-71s97b48','question','{"q":"why"}','open','','agent','2026-12-09T12:00:00.000000Z','');
INSERT INTO request VALUES('r-f79ts2qp','t-b9s3hmgy','s-71s97b48','run','{"steps":1}','open','','agent','2026-12-09T12:00:00.000000Z','');
CREATE TABLE run (
    id         TEXT PRIMARY KEY,
    request_id TEXT NOT NULL REFERENCES request (id),
    step       INTEGER NOT NULL,
    site       TEXT NOT NULL,
    tool       TEXT NOT NULL,
    target     TEXT NOT NULL,
    argv       TEXT NOT NULL,
    state      TEXT NOT NULL,
    started_at TEXT NOT NULL DEFAULT '',
    ended_at   TEXT NOT NULL DEFAULT '',
    exit_code  INTEGER,
    summary    TEXT NOT NULL DEFAULT '',
    output_ref TEXT NOT NULL DEFAULT '',
    UNIQUE (request_id, step)
);
INSERT INTO run VALUES('run-v228r6pb','r-f79ts2qp',1,'laptop','aws','{"account":"1"}','["aws","sts","get-caller-identity"]','pending','','',NULL,'','');
CREATE TABLE wait (
    task_id    TEXT NOT NULL REFERENCES task (id),
    kind       TEXT NOT NULL,
    key        TEXT NOT NULL,
    until      TEXT NOT NULL DEFAULT '',
    reason     TEXT NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (task_id, kind, key)
);
INSERT INTO wait VALUES('t-b9s3hmgy','run','r-f79ts2qp','','running on the laptop','2026-12-09T12:00:00.000000Z');
CREATE TABLE brief (
    task_id              TEXT PRIMARY KEY REFERENCES task (id),
    goal                 TEXT NOT NULL DEFAULT '',
    status               TEXT NOT NULL DEFAULT '',
    done                 TEXT NOT NULL DEFAULT '[]',
    next                 TEXT NOT NULL DEFAULT '[]',
    decided              TEXT NOT NULL DEFAULT '[]',
    session_id           TEXT NOT NULL DEFAULT '',
    turn                 INTEGER NOT NULL DEFAULT 0,
    stale                INTEGER NOT NULL DEFAULT 0,
    stop_blocked_session TEXT NOT NULL DEFAULT '',
    stop_blocked_turn    INTEGER NOT NULL DEFAULT 0,
    updated_at           TEXT NOT NULL DEFAULT ''
);
INSERT INTO brief VALUES('t-b9s3hmgy','keep rows','','[]','["migrate"]','[]','',0,0,'',0,'');
CREATE TABLE pairing (
    id         INTEGER PRIMARY KEY CHECK (id = 1),
    token_hash TEXT NOT NULL,
    created_at TEXT NOT NULL
);
INSERT INTO sqlite_sequence VALUES('event',7);
CREATE INDEX task_created_at ON task (created_at);
CREATE INDEX event_task_seq ON event (task_id, seq);
CREATE INDEX session_task_id ON session (task_id);
CREATE INDEX request_task_state ON request (task_id, state);
COMMIT;
