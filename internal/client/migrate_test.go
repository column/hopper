package client

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

func columnsOf(t *testing.T, db *sql.DB, table string) []string {
	t.Helper()
	rows, err := db.Query("SELECT name FROM pragma_table_info(?)", table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	return names
}

func schemaOf(t *testing.T, db *sql.DB) [][4]string {
	t.Helper()
	rows, err := db.Query("SELECT type, name, tbl_name, coalesce(sql, '') FROM sqlite_master ORDER BY type, name")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var schema [][4]string
	for rows.Next() {
		var r [4]string
		if err := rows.Scan(&r[0], &r[1], &r[2], &r[3]); err != nil {
			t.Fatal(err)
		}
		schema = append(schema, r)
	}
	return schema
}

func TestALaptopFileFromBeforeMigrationsGainsTheRunlogColumns(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "client.db")
	dump, err := os.ReadFile("testdata/laptop-before-migrations.sql")
	if err != nil {
		t.Fatal(err)
	}
	seed, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seed.Exec(string(dump)); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}

	c := openCursors(t, path)
	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Errorf("close cursors: %v", err)
		}
	})
	if seq, err := c.Get(ctx, "http://daemon"); err != nil || seq != 42 {
		t.Errorf("cursor = %d, %v; want 42", seq, err)
	}
	cols := columnsOf(t, c.DB(), "runlog")
	if !slices.Contains(cols, "decision") || !slices.Contains(cols, "bytes") {
		t.Errorf("runlog columns = %v, want decision and bytes", cols)
	}
	var (
		summary, decision string
		bytes, version    int
	)
	err = c.DB().QueryRow("SELECT summary, decision, bytes, version FROM runlog WHERE run_id = 'run-1'").Scan(&summary, &decision, &bytes, &version)
	if err != nil || summary != "ok" || decision != "" || bytes != 0 || version != 3 {
		t.Errorf("runlog row = %q %q %d %d, %v", summary, decision, bytes, version, err)
	}
	var approvals int
	if err := c.DB().QueryRow("SELECT count(*) FROM approval WHERE decision = 'approved'").Scan(&approvals); err != nil || approvals != 1 {
		t.Errorf("approvals = %d, %v; want 1", approvals, err)
	}
	if _, err := os.Stat(path + ".bak-1"); err != nil {
		t.Errorf("no backup before the migration: %v", err)
	}

	fresh := openCursors(t, filepath.Join(t.TempDir(), "client.db"))
	t.Cleanup(func() {
		if err := fresh.Close(); err != nil {
			t.Errorf("close cursors: %v", err)
		}
	})
	if got, want := schemaOf(t, c.DB()), schemaOf(t, fresh.DB()); !reflect.DeepEqual(got, want) {
		t.Errorf("migrated laptop schema differs from a fresh one\n got: %v\nwant: %v", got, want)
	}
}
