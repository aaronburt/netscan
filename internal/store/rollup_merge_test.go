package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/aaronburt/netscan/internal/config"
	"github.com/aaronburt/netscan/internal/probe"
)

func TestRollupForTheSameMinuteMergesAfterRestart(t *testing.T) {
	db, err := OpenDB(filepath.Join(t.TempDir(), "merge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := InitSchema(db); err != nil {
		t.Fatal(err)
	}
	tg := probe.Target{ID: 7, Layer: probe.LayerWANTCP, Address: "1.1.1.1:443"}
	bucket := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	add := func(w *StoreWriter, sec int, ok bool, rtt int64) {
		w.accumulateRollup(probe.ProbeResult{TargetID: 7, Target: tg, SendTimeUTC: bucket.Add(time.Duration(sec) * time.Second).UnixMilli(), Reached: ok, OK: ok, RTTUS: rtt})
	}

	first := NewStoreWriter(db, config.DefaultConfig())
	add(first, 1, true, 20000)
	add(first, 2, true, 30000)
	add(first, 3, false, 0)
	first.flushMatureRollups(bucket.Add(time.Hour))

	second := NewStoreWriter(db, config.DefaultConfig())
	add(second, 40, true, 10000)
	add(second, 41, false, 0)
	second.flushMatureRollups(bucket.Add(time.Hour))

	var sent, okN int
	var minUS, maxUS int64
	if err := db.QueryRow(`SELECT sent, ok, min_us, max_us FROM rollups_1m WHERE bucket_ms = ? AND target_id = 7`, bucket.UnixMilli()).Scan(&sent, &okN, &minUS, &maxUS); err != nil {
		t.Fatal(err)
	}
	if sent != 5 || okN != 3 || minUS != 10000 || maxUS != 30000 {
		t.Fatalf("want sent 5 ok 3 min 10000 max 30000, got %d %d %d %d", sent, okN, minUS, maxUS)
	}
}
