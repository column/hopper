package dbmigrate

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	_ "modernc.org/sqlite"
)

func openDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	return db
}

func files(m map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for name, body := range m {
		fsys[name] = &fstest.MapFile{Data: []byte(body)}
	}
	return fsys
}

func applied(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query("SELECT version, name FROM schema_migrations ORDER BY version")
	if err != nil {
		t.Fatalf("query schema_migrations: %v", err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var (
			v    int
			name string
		)
		if err := rows.Scan(&v, &name); err != nil {
			t.Fatal(err)
		}
		got = append(got, name)
	}
	return got
}

func tableExists(t *testing.T, db *sql.DB, name string) bool {
	t.Helper()
	var n int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?", name).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n > 0
}

func TestApplyRunsEachFileOnceInOrder(t *testing.T) {
	ctx := context.Background()
	db := openDB(t, filepath.Join(t.TempDir(), "a.db"))
	v1 := files(map[string]string{
		"0001_first.sql": "CREATE TABLE a (x INTEGER);",
		"0002_second.sql": "ALTER TABLE a ADD COLUMN y TEXT NOT NULL DEFAULT '';\n" +
			"INSERT INTO a (x) VALUES (1);",
	})
	if err := Apply(ctx, db, v1); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if err := Apply(ctx, db, v1); err != nil {
		t.Fatalf("apply again: %v", err)
	}
	var rows int
	if err := db.QueryRow("SELECT count(*) FROM a WHERE y = ''").Scan(&rows); err != nil || rows != 1 {
		t.Errorf("rows in a = %d, %v; want 1, from one run of 0002", rows, err)
	}
	if got := applied(t, db); strings.Join(got, ",") != "first,second" {
		t.Errorf("applied = %v, want first, second", got)
	}

	v1["0003_third.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE b (x INTEGER);")}
	pending, err := Pending(ctx, db, v1)
	if err != nil || len(pending) != 1 || pending[0].Version != 3 || pending[0].Name != "third" {
		t.Fatalf("pending = %+v, %v; want 0003_third", pending, err)
	}
	if err := Apply(ctx, db, v1); err != nil {
		t.Fatalf("apply 0003: %v", err)
	}
	if !tableExists(t, db, "b") {
		t.Error("0003 did not run")
	}
}

func TestAFailedMigrationLeavesNoTrace(t *testing.T) {
	ctx := context.Background()
	db := openDB(t, filepath.Join(t.TempDir(), "a.db"))
	fsys := files(map[string]string{
		"0001_first.sql":  "CREATE TABLE a (x INTEGER);",
		"0002_broken.sql": "CREATE TABLE b (x INTEGER);\nALTER TABLE missing ADD COLUMN y TEXT;",
	})
	err := Apply(ctx, db, fsys)
	if err == nil || !strings.Contains(err.Error(), "0002_broken") {
		t.Fatalf("apply: %v, want an error naming 0002_broken", err)
	}
	if !tableExists(t, db, "a") {
		t.Error("0001 was rolled back with 0002")
	}
	if tableExists(t, db, "b") {
		t.Error("0002's first statement survived its failure")
	}
	if got := applied(t, db); strings.Join(got, ",") != "first" {
		t.Errorf("applied = %v, want only first", got)
	}
}

func TestLoadRejectsBadSets(t *testing.T) {
	for name, set := range map[string]map[string]string{
		"gap":       {"0001_a.sql": "", "0003_c.sql": ""},
		"repeat":    {"0001_a.sql": "", "0001_b.sql": ""},
		"not one":   {"0002_b.sql": ""},
		"bad name":  {"0001_a.sql": "", "2_b.sql": ""},
		"uppercase": {"0001_Add.sql": ""},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(files(set)); err == nil {
				t.Errorf("load %v: no error", set)
			}
		})
	}
}

func TestADatabaseNewerThanTheFilesIsRefused(t *testing.T) {
	ctx := context.Background()
	db := openDB(t, filepath.Join(t.TempDir(), "a.db"))
	three := files(map[string]string{"0001_a.sql": "", "0002_b.sql": "", "0003_c.sql": ""})
	if err := Apply(ctx, db, three); err != nil {
		t.Fatal(err)
	}
	two := files(map[string]string{"0001_a.sql": "", "0002_b.sql": ""})
	err := Apply(ctx, db, two)
	var newer *NewerError
	if !errors.As(err, &newer) {
		t.Fatalf("apply: %v, want a NewerError", err)
	}
	if want := "database schema version 3 is newer than this hopper understands (2)"; err.Error() != want {
		t.Errorf("message = %q, want %q", err.Error(), want)
	}
}

func TestARenamedMigrationIsRefused(t *testing.T) {
	ctx := context.Background()
	db := openDB(t, filepath.Join(t.TempDir(), "a.db"))
	if err := Apply(ctx, db, files(map[string]string{"0001_a.sql": "", "0002_mine.sql": ""})); err != nil {
		t.Fatal(err)
	}
	err := Apply(ctx, db, files(map[string]string{"0001_a.sql": "", "0002_theirs.sql": ""}))
	if err == nil || !strings.Contains(err.Error(), "mine") || !strings.Contains(err.Error(), "theirs") {
		t.Errorf("apply: %v, want an error naming both", err)
	}
}

func TestBackupBeforeCopiesAnExistingDatabase(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "a.db")
	db := openDB(t, path)
	fsys := files(map[string]string{"0001_a.sql": "CREATE TABLE a (x INTEGER);"})

	pending, err := Pending(ctx, db, fsys)
	if err != nil {
		t.Fatal(err)
	}
	if err := BackupBefore(ctx, db, path, pending); err != nil {
		t.Fatalf("backup of an empty database: %v", err)
	}
	if entries, _ := filepath.Glob(path + ".bak-*"); len(entries) != 0 {
		t.Errorf("an empty database was backed up: %v", entries)
	}
	if err := Apply(ctx, db, fsys); err != nil {
		t.Fatal(err)
	}
	// Held in the WAL, not yet in the main file.
	if _, err := db.Exec("INSERT INTO a (x) VALUES (7)"); err != nil {
		t.Fatal(err)
	}

	fsys["0002_b.sql"] = &fstest.MapFile{Data: []byte("ALTER TABLE a ADD COLUMN y TEXT;")}
	if pending, err = Pending(ctx, db, fsys); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".bak-2", []byte("an older copy"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := BackupBefore(ctx, db, path, pending); err != nil {
		t.Fatalf("backup: %v", err)
	}
	info, err := os.Stat(path + ".bak-2")
	if err != nil {
		t.Fatalf("no backup: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("backup mode = %v, want 0600", info.Mode().Perm())
	}
	if _, err := os.Stat(path + ".bak-2.tmp"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("temporary copy left behind: %v", err)
	}
	bak, err := sql.Open("sqlite", "file:"+path+".bak-2?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { bak.Close() })
	var x int
	if err := bak.QueryRow("SELECT x FROM a").Scan(&x); err != nil || x != 7 {
		t.Errorf("backup row = %d, %v; want 7", x, err)
	}
	if got := applied(t, bak); strings.Join(got, ",") != "a" {
		t.Errorf("backup applied = %v, want only a", got)
	}

	if err := Apply(ctx, db, fsys); err != nil {
		t.Fatal(err)
	}
	if pending, err = Pending(ctx, db, fsys); err != nil || len(pending) != 0 {
		t.Fatalf("pending after apply = %v, %v", pending, err)
	}
	if err := BackupBefore(ctx, db, path, pending); err != nil {
		t.Fatal(err)
	}
	if entries, _ := filepath.Glob(path + ".bak-*"); len(entries) != 1 {
		t.Errorf("backups = %v, want only .bak-2", entries)
	}
}
