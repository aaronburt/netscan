package health

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestDiskCheck(t *testing.T) {
	free := uint64(500 << 20)
	fn := func(string) (uint64, error) { return free, nil }
	c := DiskCheck("/data", 1024<<20, fn)()
	if c.OK || c.Live {
		t.Fatalf("500 MB free under a 1024 MB minimum should fail and not be a liveness check: %+v", c)
	}
	free = 2048 << 20
	if c := DiskCheck("/data", 1024<<20, fn)(); !c.OK || c.Detail != "2048 MB free" {
		t.Fatalf("want ok, got %+v", c)
	}
	broken := func(string) (uint64, error) { return 0, errors.New("no statfs") }
	if c := DiskCheck("/data", 1, broken)(); !c.OK {
		t.Fatalf("an unknown free space should not fail the check: %+v", c)
	}
}

func TestDBSizeCheck(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "netscan.db")
	if c := DBSizeCheck(db, 10)(); !c.OK {
		t.Fatalf("missing files count as empty: %+v", c)
	}
	if err := os.WriteFile(db, make([]byte, 8), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(db+"-wal", make([]byte, 8), 0644); err != nil {
		t.Fatal(err)
	}
	if c := DBSizeCheck(db, 10)(); c.OK {
		t.Fatalf("16 bytes over a 10 byte limit should fail: %+v", c)
	}
	if c := DBSizeCheck(db, 100)(); !c.OK {
		t.Fatalf("want ok under the limit: %+v", c)
	}
}

func TestAliveOnlyLooksAtLivenessChecks(t *testing.T) {
	r := Report{Status: StatusUnhealthy, Checks: []Check{{Name: "probes", OK: true, Live: true}, {Name: "disk", OK: false}}}
	if !r.Alive() || r.Healthy() {
		t.Fatal("a full disk is unhealthy but still alive")
	}
	r.Checks[0].OK = false
	if r.Alive() {
		t.Fatal("stalled probes are not alive")
	}
}
