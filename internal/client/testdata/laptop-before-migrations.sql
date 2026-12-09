-- A laptop file as hopper up wrote it before migrations: the three table constants and a row in each, dumped with sqlite3 .dump.
PRAGMA foreign_keys=OFF;
BEGIN TRANSACTION;
CREATE TABLE cursor (
    stream     TEXT PRIMARY KEY,
    seq        INTEGER NOT NULL,
    updated_at TEXT NOT NULL
);
INSERT INTO cursor VALUES('http://daemon',42,'2026-12-09T12:00:00Z');
CREATE TABLE approval (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    request_id TEXT NOT NULL,
    task_id    TEXT NOT NULL,
    site       TEXT NOT NULL,
    step       INTEGER NOT NULL,
    run_id     TEXT NOT NULL,
    digest     TEXT NOT NULL,
    decision   TEXT NOT NULL,
    reason     TEXT NOT NULL DEFAULT '',
    run        TEXT NOT NULL,
    at         TEXT NOT NULL,
    UNIQUE (request_id, step)
);
INSERT INTO approval VALUES(1,'r-1','t-1','laptop',1,'run-1','sha256:abc','approved','','{"steps":[]}','2026-12-09T12:00:00Z');
CREATE TABLE runlog (
    run_id           TEXT PRIMARY KEY,
    request_id       TEXT NOT NULL,
    task_id          TEXT NOT NULL,
    step             INTEGER NOT NULL,
    site             TEXT NOT NULL,
    argv             TEXT NOT NULL,
    target           TEXT NOT NULL,
    digest           TEXT NOT NULL,
    state            TEXT NOT NULL,
    started_at       TEXT NOT NULL DEFAULT '',
    ended_at         TEXT NOT NULL DEFAULT '',
    exit_code        INTEGER,
    stdout_path      TEXT NOT NULL DEFAULT '',
    stderr_path      TEXT NOT NULL DEFAULT '',
    summary          TEXT NOT NULL DEFAULT '',
    version          INTEGER NOT NULL DEFAULT 1,
    reported_version INTEGER NOT NULL DEFAULT 0,
    UNIQUE (request_id, step)
);
INSERT INTO runlog VALUES('run-1','r-1','t-1',1,'laptop','["aws","sts","get-caller-identity"]','{}','sha256:abc','succeeded','2026-12-09T12:00:00Z','2026-12-09T12:00:01Z',0,'/runs/out','/runs/err','ok',3,3);
INSERT INTO sqlite_sequence VALUES('approval',1);
COMMIT;
