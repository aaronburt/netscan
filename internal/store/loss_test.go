package store

import (
	"testing"
	"time"

	"github.com/aaronburt/netscan/internal/probe"
)

func TestRollupsLeaveOutFollowUpsAndSkips(t *testing.T) {
	_, w, _ := newCoverageDB(t)
	tg := probe.Target{ID: 5, Layer: probe.LayerDNS, Address: "1.1.1.1"}
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	w.accumulateRollup(probe.ProbeResult{TargetID: 5, Target: tg, SendTimeUTC: base, OK: true, Reached: true, RTTUS: 1000})
	w.accumulateRollup(probe.ProbeResult{TargetID: 5, Target: tg, SendTimeUTC: base + 1000, Flags: probe.FlagConfirm})
	w.accumulateRollup(probe.ProbeResult{TargetID: 5, Target: tg, SendTimeUTC: base + 2000, Flags: probe.FlagSkipped})
	w.accumulateRollup(probe.ProbeResult{TargetID: 5, Target: tg, SendTimeUTC: base + 3000})
	acc := w.rollups[rollupBucketKey{bucketMS: base, targetID: 5}]
	if acc == nil || acc.sent != 2 || acc.ok != 1 {
		t.Fatalf("want 2 sent 1 ok, got %+v", acc)
	}
}

func TestMinuteLossPctWeighsMinutesEqually(t *testing.T) {
	db, w, rd := newCoverageDB(t)
	if _, err := db.Exec(`INSERT INTO targets (id, layer, address, label, first_seen_ms) VALUES (1, 'dns', '1.1.1.1', 'a', 0), (2, 'isp_hop', '81.2.69.1', 'hop', 0)`); err != nil {
		t.Fatal(err)
	}
	_ = w
	rows := []struct {
		bucket, target, sent, ok int
	}{
		{0, 1, 2, 2},
		{60_000, 1, 2, 2},
		{120_000, 1, 2, 2},
		{180_000, 1, 40, 0},
		{0, 2, 10, 0},
	}
	for _, r := range rows {
		if _, err := db.Exec(`INSERT INTO rollups_1m (bucket_ms, target_id, sent, reached, ok, flagged) VALUES (?, ?, ?, ?, ?, 0)`, r.bucket, r.target, r.sent, r.ok, r.ok); err != nil {
			t.Fatal(err)
		}
	}
	got, err := rd.MinuteLossPct(0, 200_000)
	if err != nil {
		t.Fatal(err)
	}
	if got != 25 {
		t.Fatalf("want 25%% (one bad minute of four, hop left out), got %v", got)
	}
}
