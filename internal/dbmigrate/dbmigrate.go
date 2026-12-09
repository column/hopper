// Package dbmigrate applies numbered SQL files to a SQLite database, each
// once, in order, and records them in schema_migrations.
package dbmigrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"sort"
	"strconv"
	"time"
)

// Migration is one file, NNNN_name.sql.
type Migration struct {
	Version int
	Name    string
	SQL     string
}

// NewerError is returned for a database that has a migration this binary
// does not know.
type NewerError struct {
	Have int
	Know int
}

func (e *NewerError) Error() string {
	return fmt.Sprintf("database schema version %d is newer than this hopper understands (%d)", e.Have, e.Know)
}

const createTable = `
CREATE TABLE IF NOT EXISTS schema_migrations (
    version    INTEGER PRIMARY KEY,
    name       TEXT NOT NULL,
    applied_at TEXT NOT NULL
);`

var fileName = regexp.MustCompile(`^(\d{4})_([a-z0-9_]+)\.sql$`)

// Load reads every .sql file in the top level of files. Versions must run
// from 1 with no gaps or repeats, so two changes that took the same number
// fail here rather than on a database.
func Load(files fs.FS) ([]Migration, error) {
	entries, err := fs.ReadDir(files, ".")
	if err != nil {
		return nil, fmt.Errorf("read migrations: %w", err)
	}
	var migrations []Migration
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		m := fileName.FindStringSubmatch(e.Name())
		if m == nil {
			return nil, fmt.Errorf("migration file %s is not named NNNN_name.sql", e.Name())
		}
		version, err := strconv.Atoi(m[1])
		if err != nil {
			return nil, fmt.Errorf("migration file %s: %w", e.Name(), err)
		}
		body, err := fs.ReadFile(files, e.Name())
		if err != nil {
			return nil, fmt.Errorf("read migration %s: %w", e.Name(), err)
		}
		migrations = append(migrations, Migration{Version: version, Name: m[2], SQL: string(body)})
	}
	sort.Slice(migrations, func(i, j int) bool { return migrations[i].Version < migrations[j].Version })
	for i, m := range migrations {
		if m.Version != i+1 {
			return nil, fmt.Errorf("migration %04d_%s: want version %d; versions run from 1 with no gaps or repeats", m.Version, m.Name, i+1)
		}
	}
	return migrations, nil
}

// Pending returns the migrations in files that db has not had, oldest first.
// It only reads, so a caller can copy the file before anything changes.
func Pending(ctx context.Context, db *sql.DB, files fs.FS) ([]Migration, error) {
	migrations, err := Load(files)
	if err != nil {
		return nil, err
	}
	applied, err := readApplied(ctx, db)
	if err != nil {
		return nil, err
	}
	if highest := maxVersion(applied); highest > len(migrations) {
		return nil, &NewerError{Have: highest, Know: len(migrations)}
	}
	for version, name := range applied {
		if version < 1 {
			return nil, fmt.Errorf("schema_migrations holds version %d", version)
		}
		if want := migrations[version-1].Name; name != want {
			return nil, fmt.Errorf("migration %04d is %s in the database but %s in this hopper", version, name, want)
		}
	}
	var pending []Migration
	for _, m := range migrations {
		if _, ok := applied[m.Version]; !ok {
			pending = append(pending, m)
		}
	}
	return pending, nil
}

// Apply runs each pending migration in its own transaction with its record.
func Apply(ctx context.Context, db *sql.DB, files fs.FS) error {
	pending, err := Pending(ctx, db, files)
	if err != nil {
		return err
	}
	for _, m := range pending {
		if err := apply(ctx, db, m); err != nil {
			return err
		}
	}
	return nil
}

func apply(ctx context.Context, db *sql.DB, m Migration) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin migration %04d_%s: %w", m.Version, m.Name, err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, m.SQL); err != nil {
		return fmt.Errorf("apply migration %04d_%s: %w", m.Version, m.Name, err)
	}
	if err := Stamp(ctx, tx, m); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit migration %04d_%s: %w", m.Version, m.Name, err)
	}
	return nil
}

// Stamp records m as applied without running it, for a database that
// already has what m makes.
func Stamp(ctx context.Context, tx *sql.Tx, m Migration) error {
	if _, err := tx.ExecContext(ctx, createTable); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}
	_, err := tx.ExecContext(ctx, `
INSERT INTO schema_migrations (version, name, applied_at)
VALUES (?, ?, ?)`, m.Version, m.Name, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("record migration %04d_%s: %w", m.Version, m.Name, err)
	}
	return nil
}

// BackupBefore copies a database that has any tables to <path>.bak-<n>, n
// being the first of pending, so the file as it was before n can be put back.
// It does nothing when nothing is pending or the database is empty.
func BackupBefore(
	ctx context.Context,
	db *sql.DB,
	path string,
	pending []Migration,
) error {
	if len(pending) == 0 {
		return nil
	}
	var tables int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master").Scan(&tables); err != nil {
		return fmt.Errorf("read schema: %w", err)
	}
	if tables == 0 {
		return nil
	}
	return backup(ctx, db, path+".bak-"+strconv.Itoa(pending[0].Version))
}

// backup writes a consistent copy of db, WAL included, to path, replacing an
// earlier copy there.
func backup(
	ctx context.Context,
	db *sql.DB,
	path string,
) error {
	tmp := path + ".tmp"
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", tmp, err)
	}
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", tmp); err != nil {
		return fmt.Errorf("copy database to %s: %w", tmp, err)
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return fmt.Errorf("chmod %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("rename %s: %w", tmp, err)
	}
	return nil
}

func readApplied(ctx context.Context, db *sql.DB) (map[int]string, error) {
	var exists int
	err := db.QueryRowContext(ctx, `
SELECT count(*)
FROM sqlite_master
WHERE
    type = 'table'
    AND name = 'schema_migrations'`).Scan(&exists)
	if err != nil {
		return nil, fmt.Errorf("look for schema_migrations: %w", err)
	}
	applied := map[int]string{}
	if exists == 0 {
		return applied, nil
	}
	rows, err := db.QueryContext(ctx, "SELECT version, name FROM schema_migrations")
	if err != nil {
		return nil, fmt.Errorf("query schema_migrations: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			version int
			name    string
		)
		if err := rows.Scan(&version, &name); err != nil {
			return nil, fmt.Errorf("scan schema_migrations: %w", err)
		}
		applied[version] = name
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read schema_migrations: %w", err)
	}
	return applied, nil
}

func maxVersion(applied map[int]string) int {
	highest := 0
	for v := range applied {
		highest = max(highest, v)
	}
	return highest
}
