package store

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/aaronburt/netscan/internal/config"
)

func newCoverageDB(t *testing.T) (*sql.DB, *StoreWriter, *StoreReader) {
	t.Helper()
	db, err := OpenDB(filepath.Join(t.TempDir(), "cov.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := InitSchema(db); err != nil {
		t.Fatal(err)
	}
	return db, NewStoreWriter(db, config.DefaultConfig()), NewStoreReader(db)
}

func flushQueued(t *testing.T, w *StoreWriter) {
	t.Helper()
	var batch []writeItem
	for {
		select {
		case it := <-w.inCh:
			batch = append(batch, it)
			continue
		default:
		}
		break
	}
	w.flush(batch)
}

type covRow struct {
	start, hb int64
	end       sql.NullInt64
	reason    sql.NullString
}

func coverageRows(t *testing.T, db *sql.DB) []covRow {
	t.Helper()
	rows, err := db.Query(`SELECT start_ms, heartbeat_ms, end_ms, end_reason FROM coverage ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []covRow
	for rows.Next() {
		var r covRow
		if err := rows.Scan(&r.start, &r.hb, &r.end, &r.reason); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func TestCoverageTrackerLifecycle(t *testing.T) {
	db, w, rd := newCoverageDB(t)
	c, err := NewCoverageTracker(db, w, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	c.Beat(t0, false)
	c.Beat(t0.Add(time.Minute), false)
	c.Beat(t0.Add(2*time.Minute), true)
	c.Beat(t0.Add(3*time.Minute), true)
	c.Beat(t0.Add(4*time.Minute), false)
	c.Beat(t0.Add(5*time.Minute), false)
	c.Beat(t0.Add(65*time.Minute), false)
	c.Beat(t0.Add(66*time.Minute), false)
	c.Close(t0.Add(66*time.Minute + 30*time.Second))
	c.Beat(t0.Add(67*time.Minute), false)
	flushQueued(t, w)

	rows := coverageRows(t, db)
	if len(rows) != 3 {
		t.Fatalf("want 3 coverage rows, got %d: %+v", len(rows), rows)
	}
	want := []struct {
		start, end time.Duration
		reason     string
	}{
		{0, 2 * time.Minute, CoverageEndPaused},
		{4 * time.Minute, 5 * time.Minute, CoverageEndGap},
		{65 * time.Minute, 66*time.Minute + 30*time.Second, CoverageEndShutdown},
	}
	for i, wnt := range want {
		r := rows[i]
		if r.start != t0.Add(wnt.start).UnixMilli() || !r.end.Valid || r.end.Int64 != t0.Add(wnt.end).UnixMilli() || r.reason.String != wnt.reason {
			t.Fatalf("row %d = %+v, want %+v", i, r, wnt)
		}
	}

	cov, err := rd.QueryCoverage(t0.UnixMilli(), t0.Add(70*time.Minute).UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	wantMS := int64((2*time.Minute + time.Minute + 90*time.Second) / time.Millisecond)
	if !cov.Have || cov.CoveredMS != wantMS {
		t.Fatalf("covered %d ms, want %d (%+v)", cov.CoveredMS, wantMS, cov)
	}
}

func TestCoverageClosesUncleanRowsOnStart(t *testing.T) {
	db, w, _ := newCoverageDB(t)
	c, _ := NewCoverageTracker(db, w, time.Minute)
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	c.Beat(t0, false)
	c.Beat(t0.Add(3*time.Minute), false)
	flushQueued(t, w)

	c2, err := NewCoverageTracker(db, w, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	rows := coverageRows(t, db)
	if len(rows) != 1 || !rows[0].end.Valid || rows[0].end.Int64 != t0.Add(3*time.Minute).UnixMilli() || rows[0].reason.String != CoverageEndUnclean {
		t.Fatalf("leftover row not closed at its heartbeat: %+v", rows)
	}
	c2.Beat(t0.Add(10*time.Minute), false)
	flushQueued(t, w)
	if rows := coverageRows(t, db); len(rows) != 2 {
		t.Fatalf("want a new row after restart, got %+v", rows)
	}
}

func TestQueryCoverageClipsAndStartsLate(t *testing.T) {
	_, w, rd := newCoverageDB(t)
	cov, err := rd.QueryCoverage(0, 1000)
	if err != nil || cov.Have {
		t.Fatalf("empty table should have no coverage: %+v %v", cov, err)
	}
	end := int64(5_000)
	w.flush([]writeItem{
		{itemType: writeItemCoverage, coverage: CoverageRecord{ID: 1, StartMS: 1_000, HeartbeatMS: 5_000, EndMS: &end, EndReason: "x"}},
		{itemType: writeItemCoverage, coverage: CoverageRecord{ID: 2, StartMS: 8_000, HeartbeatMS: 12_000}},
	})
	cov, err = rd.QueryCoverage(0, 10_000)
	if err != nil {
		t.Fatal(err)
	}
	if !cov.Have || cov.FromMS != 1_000 || cov.CoveredMS != 4_000+2_000 {
		t.Fatalf("unexpected coverage %+v", cov)
	}
	if got := cov.Pct(); got < 66.6 || got > 66.7 {
		t.Fatalf("pct %v", got)
	}
	cov, _ = rd.QueryCoverage(0, 20_000)
	if cov.CoveredMS != 4_000+12_000 {
		t.Fatalf("the open row should count up to the end of the period: %+v", cov)
	}
	cov, _ = rd.QueryCoverage(3_000, 9_000)
	if cov.FromMS != 3_000 || cov.CoveredMS != 2_000+1_000 {
		t.Fatalf("unexpected clipped coverage %+v", cov)
	}
}
