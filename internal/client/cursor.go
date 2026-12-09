package client

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"syscall"
	"time"

	_ "modernc.org/sqlite"

	"github.com/column/hopper/internal/dbmigrate"
)

var ErrClientRunning = errors.New("another hopper up is running")

// The laptop's file holds cursor, approval and runlog. 0001 is the three
// tables as they were before migrations, so it applies to an older file too.
//
//go:embed migrations/*.sql
var migrationFiles embed.FS

// Cursors keeps, in the laptop's own SQLite file, the last daemon event the
// client applied, so a restarted client carries on from there. Only one
// client can hold the file.
type Cursors struct {
	db   *sql.DB
	lock *os.File
	now  func() time.Time
}

func OpenCursors(ctx context.Context, path string) (*Cursors, error) {
	lock, err := lockFile(path + ".lock")
	if err != nil {
		return nil, err
	}
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		lock.Close()
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)
	c := &Cursors{db: db, lock: lock, now: time.Now}
	if err := migrate(ctx, db, path); err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("migrate %s: %w", path, err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("chmod %s: %w", path, err)
	}
	return c, nil
}

// DB is the laptop's SQLite file, for the other laptop tables to share.
func (c *Cursors) DB() *sql.DB { return c.db }

func (c *Cursors) Close() error {
	dbErr := c.db.Close()
	lockErr := c.lock.Close()
	if dbErr != nil {
		return fmt.Errorf("close cursor database: %w", dbErr)
	}
	if lockErr != nil {
		return fmt.Errorf("release cursor lock: %w", lockErr)
	}
	return nil
}

// Get returns 0 for a stream never read.
func (c *Cursors) Get(ctx context.Context, stream string) (int64, error) {
	var seq int64
	err := c.db.QueryRowContext(ctx, "SELECT seq FROM cursor WHERE stream = ?", stream).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read cursor %s: %w", stream, err)
	}
	return seq, nil
}

func (c *Cursors) Set(
	ctx context.Context,
	stream string,
	seq int64,
) error {
	_, err := c.db.ExecContext(ctx, `
INSERT INTO cursor (stream, seq, updated_at)
VALUES (?, ?, ?)
ON CONFLICT (stream) DO UPDATE SET
    seq = excluded.seq,
    updated_at = excluded.updated_at`, stream, seq, c.now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("write cursor %s: %w", stream, err)
	}
	return nil
}

func migrate(
	ctx context.Context,
	db *sql.DB,
	path string,
) error {
	files, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		return fmt.Errorf("read migrations: %w", err)
	}
	pending, err := dbmigrate.Pending(ctx, db, files)
	if err != nil {
		return err
	}
	if err := dbmigrate.BackupBefore(ctx, db, path, pending); err != nil {
		return err
	}
	return dbmigrate.Apply(ctx, db, files)
}

func lockFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		return f, nil
	}
	f.Close()
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil, fmt.Errorf("%w (%s is locked)", ErrClientRunning, path)
	}
	return nil, fmt.Errorf("lock %s: %w", path, err)
}
