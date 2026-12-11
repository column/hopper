package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"runtime"
	"sync"
	"syscall"
	"time"

	_ "modernc.org/sqlite"

	"github.com/column/hopper/internal/dbmigrate"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// legacySchemaVersion is the schema_version a database had before numbered
// migrations. It equals migration 0001.
const legacySchemaVersion = 6

const timeLayout = "2006-01-02T15:04:05.000000Z07:00"

// slowTx is how long a transaction may hold the database before it is logged.
// The store has one connection, so every other read and write, the page's
// among them, waits behind it.
const slowTx = 100 * time.Millisecond

var (
	ErrNotFound = errors.New("not found")
	ErrLocked   = errors.New("another process has the hopper database open")
)

type Store struct {
	db   *sql.DB
	lock *os.File
	now  func() time.Time

	watchMu  sync.Mutex
	watchers map[chan struct{}]struct{}
}

type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func Open(ctx context.Context, path string) (*Store, error) {
	lock, err := lockFile(path + ".lock")
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dataSourceName(path))
	if err != nil {
		lock.Close()
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	// One connection serialises every read and write, so the daemon never sees SQLITE_BUSY from itself.
	db.SetMaxOpenConns(1)
	s := &Store{db: db, lock: lock, now: time.Now, watchers: map[chan struct{}]struct{}{}}
	if err := s.migrate(ctx, path); err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	dbErr := s.db.Close()
	lockErr := s.lock.Close()
	if dbErr != nil {
		return fmt.Errorf("close database: %w", dbErr)
	}
	if lockErr != nil {
		return fmt.Errorf("release lock: %w", lockErr)
	}
	return nil
}

func dataSourceName(path string) string {
	uri := url.URL{
		Scheme: "file",
		Path:   path,
		RawQuery: "_pragma=journal_mode(WAL)" +
			"&_pragma=synchronous(NORMAL)" +
			"&_pragma=busy_timeout(5000)" +
			"&_pragma=foreign_keys(1)",
	}
	return uri.String()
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
		return nil, fmt.Errorf("%w (%s is locked)", ErrLocked, path)
	}
	return nil, fmt.Errorf("lock %s: %w", path, err)
}

// migrate brings the database up to the newest file in migrations/. A
// database from before migrations is recorded as having 0001, after today's
// upgrade if it is older than legacySchemaVersion. Nothing is written before
// the backup.
func (s *Store) migrate(ctx context.Context, path string) error {
	files, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		return fmt.Errorf("read migrations: %w", err)
	}
	legacy, err := legacyVersion(ctx, s.db)
	if err != nil {
		return err
	}
	if legacy > legacySchemaVersion {
		return &dbmigrate.NewerError{Have: legacy, Know: legacySchemaVersion}
	}
	pending, err := dbmigrate.Pending(ctx, s.db, files)
	if err != nil {
		return err
	}
	if legacy == legacySchemaVersion {
		pending = pending[1:]
	}
	if err := dbmigrate.BackupBefore(ctx, s.db, path, pending); err != nil {
		return err
	}
	if legacy > 0 {
		if err := s.stampBaseline(ctx, files, legacy); err != nil {
			return err
		}
	}
	return dbmigrate.Apply(ctx, s.db, files)
}

// legacyVersion is the schema_version of a database that predates
// schema_migrations, or 0.
func legacyVersion(ctx context.Context, db *sql.DB) (int, error) {
	var versionTables, migrationTables int
	err := db.QueryRowContext(ctx, `
SELECT
    coalesce(sum(name = 'schema_version'), 0),
    coalesce(sum(name = 'schema_migrations'), 0)
FROM sqlite_master
WHERE type = 'table'`).Scan(&versionTables, &migrationTables)
	if err != nil {
		return 0, fmt.Errorf("look for schema tables: %w", err)
	}
	if versionTables == 0 || migrationTables > 0 {
		return 0, nil
	}
	var version int
	err = db.QueryRowContext(ctx, "SELECT version FROM schema_version").Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read schema version: %w", err)
	}
	return version, nil
}

func (s *Store) stampBaseline(
	ctx context.Context,
	files fs.FS,
	legacy int,
) error {
	migrations, err := dbmigrate.Load(files)
	if err != nil {
		return err
	}
	baseline := migrations[0]
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if legacy < legacySchemaVersion {
			if _, err := tx.ExecContext(ctx, baseline.SQL); err != nil {
				return fmt.Errorf("create schema: %w", err)
			}
			if _, err := tx.ExecContext(ctx, "UPDATE schema_version SET version = ?", legacySchemaVersion); err != nil {
				return fmt.Errorf("record schema version: %w", err)
			}
		}
		return dbmigrate.Stamp(ctx, tx, baseline)
	})
}

func (s *Store) inTx(ctx context.Context, fn func(*sql.Tx) error) error {
	start := s.now()
	defer func() {
		if held := s.now().Sub(start); held > slowTx {
			slog.Warn("slow transaction", "caller", txCaller(), "held", held)
		}
	}()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	s.wakeWatchers()
	return nil
}

// txCaller names the store method that opened the transaction.
func txCaller() string {
	pc, _, _, ok := runtime.Caller(3)
	if !ok {
		return "unknown"
	}
	return runtime.FuncForPC(pc).Name()
}

// WatchEvents returns a channel that receives a value after any write commits.
// Wakes coalesce, so a watcher reads EventsAfter its last sequence number
// rather than counting wakes. Call stop to release the channel.
func (s *Store) WatchEvents() (wake <-chan struct{}, stop func()) {
	ch := make(chan struct{}, 1)
	s.watchMu.Lock()
	s.watchers[ch] = struct{}{}
	s.watchMu.Unlock()
	return ch, func() {
		s.watchMu.Lock()
		delete(s.watchers, ch)
		s.watchMu.Unlock()
	}
}

func (s *Store) wakeWatchers() {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	for ch := range s.watchers {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func storedTime(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return t.UTC().Truncate(time.Microsecond)
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(timeLayout)
}

func parseTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(timeLayout, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse time %q: %w", s, err)
	}
	return t, nil
}
