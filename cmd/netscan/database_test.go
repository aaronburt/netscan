package main

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/aaronburt/netscan/internal/store"
)

func TestOpenDatabaseRestoresFromBackupWhenCorrupt(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "netscan.db")
	backupDir := filepath.Join(dir, "backups")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	db, err := openDatabase(logger, dbPath, backupDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.InitSchema(db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO meta(key, value) VALUES ('marker', 'from-backup')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.NewBackups(db, backupDir, 7, logger).Create("daily"); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	if err := os.WriteFile(dbPath, []byte("this is not a sqlite database, it has been damaged"), 0644); err != nil {
		t.Fatal(err)
	}

	db, err = openDatabase(logger, dbPath, backupDir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var v string
	if err := db.QueryRow(`SELECT value FROM meta WHERE key = 'marker'`).Scan(&v); err != nil || v != "from-backup" {
		t.Fatalf("want data restored from backup, got %q %v", v, err)
	}
	matches, _ := filepath.Glob(dbPath + ".corrupt-*")
	if len(matches) == 0 {
		t.Fatal("damaged database was not kept aside")
	}
}

func TestOpenDatabaseStartsEmptyWithoutBackups(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "netscan.db")
	if err := os.WriteFile(dbPath, []byte("garbage garbage garbage garbage"), 0644); err != nil {
		t.Fatal(err)
	}
	db, err := openDatabase(slog.New(slog.NewTextHandler(io.Discard, nil)), dbPath, filepath.Join(dir, "backups"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.QuickCheck(db); err != nil {
		t.Fatal(err)
	}
}
