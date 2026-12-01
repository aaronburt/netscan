package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func newBackupTestDB(t *testing.T) (string, *Backups) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "netscan.db")
	db, err := OpenDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := InitSchema(db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO meta(key, value) VALUES ('backup_test', 'kept')`); err != nil {
		t.Fatal(err)
	}
	return dbPath, NewBackups(db, filepath.Join(dir, "backups"), 3, nil)
}

func TestBackupCreateListAndPrune(t *testing.T) {
	_, b := newBackupTestDB(t)
	base := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	reasons := []string{"daily", "pre-update", "daily", "manual", "daily"}
	for i, r := range reasons {
		b.now = func() time.Time { return base.Add(time.Duration(i) * time.Hour) }
		if _, err := b.Create(r); err != nil {
			t.Fatalf("create %d: %v", i, err)
		}
	}
	list, err := b.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Fatalf("kept %d backups, want 3", len(list))
	}
	if list[0].Reason != "daily" || list[1].Reason != "manual" || list[2].Reason != "daily" {
		t.Fatalf("unexpected order or reasons: %+v", list)
	}
	if !time.UnixMilli(list[0].TakenMS).Equal(base.Add(4 * time.Hour)) {
		t.Fatalf("newest backup first, got %v", time.UnixMilli(list[0].TakenMS).UTC())
	}
	for _, bk := range list {
		if err := CheckFile(bk.Path); err != nil {
			t.Fatalf("backup %s failed check: %v", bk.Name, err)
		}
		if bk.SizeByte <= 0 {
			t.Fatalf("backup %s has no size", bk.Name)
		}
	}
	entries, _ := os.ReadDir(b.Dir())
	if len(entries) != 3 {
		t.Fatalf("left %d files in backup dir, want 3", len(entries))
	}
}

func TestBackupDue(t *testing.T) {
	_, b := newBackupTestDB(t)
	now := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return now }
	if !b.Due(24 * time.Hour) {
		t.Fatal("no backups yet, want due")
	}
	if _, err := b.Create("daily"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(23 * time.Hour)
	if b.Due(24 * time.Hour) {
		t.Fatal("23h old backup, want not due")
	}
	now = now.Add(time.Hour)
	if !b.Due(24 * time.Hour) {
		t.Fatal("24h old backup, want due")
	}
}

func TestRestoreLatestBackupSkipsBadFiles(t *testing.T) {
	_, b := newBackupTestDB(t)
	base := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return base }
	good, err := b.Create("daily")
	if err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(b.Dir(), backupName(base.Add(time.Hour), "daily"))
	if err := os.WriteFile(bad, []byte("not a database at all"), 0644); err != nil {
		t.Fatal(err)
	}

	target := filepath.Join(t.TempDir(), "netscan.db")
	if err := os.WriteFile(target+"-wal", []byte("stale"), 0644); err != nil {
		t.Fatal(err)
	}
	got, err := RestoreLatestBackup(target, b.Dir())
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if got.Name != good.Name {
		t.Fatalf("restored %s, want %s", got.Name, good.Name)
	}
	if _, err := os.Stat(target + "-wal"); !os.IsNotExist(err) {
		t.Fatal("stale WAL file was not removed")
	}

	db, err := OpenDB(target)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var v string
	if err := db.QueryRow(`SELECT value FROM meta WHERE key = 'backup_test'`).Scan(&v); err != nil || v != "kept" {
		t.Fatalf("restored data missing: %q %v", v, err)
	}
}

func TestRestoreLatestBackupWithNoBackups(t *testing.T) {
	if _, err := RestoreLatestBackup(filepath.Join(t.TempDir(), "x.db"), filepath.Join(t.TempDir(), "none")); err == nil {
		t.Fatal("want an error with no backups")
	}
}

func TestQuarantineMovesSideFiles(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "netscan.db")
	for _, f := range []string{p, p + "-wal", p + "-shm"} {
		if err := os.WriteFile(f, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := QuarantineCorruptDB(p); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{p, p + "-wal", p + "-shm"} {
		if _, err := os.Stat(f); !os.IsNotExist(err) {
			t.Fatalf("%s still present", f)
		}
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 3 {
		t.Fatalf("want 3 quarantined files, got %d", len(entries))
	}
}
