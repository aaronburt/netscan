package soak_test

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/aaronburt/netscan/internal/config"
	"github.com/aaronburt/netscan/internal/detector"
	"github.com/aaronburt/netscan/internal/netenv"
	"github.com/aaronburt/netscan/internal/probe"
	"github.com/aaronburt/netscan/internal/store"
)

const step = 5 * time.Second

type clock struct{ t time.Time }

func (c *clock) Now() time.Time { return c.t }

type window struct {
	start, end time.Time
	down       map[probe.Layer]bool
	outage     bool
	name       string
}

func (w window) contains(t time.Time) bool { return !t.Before(w.start) && t.Before(w.end) }

func (w window) overlaps(a, b time.Time) bool { return a.Before(w.end) && b.After(w.start) }

var targets = []probe.Target{
	{ID: probe.GatewayTargetID, Layer: probe.LayerGateway, Address: "192.168.1.1", Label: "Gateway"},
	{ID: 10, Layer: probe.LayerWANICMP, Address: "1.1.1.1", Label: "icmp a"},
	{ID: 11, Layer: probe.LayerWANICMP, Address: "8.8.8.8", Label: "icmp b"},
	{ID: 20, Layer: probe.LayerWANTCP, Address: "1.1.1.1:443", Label: "tcp a"},
	{ID: 21, Layer: probe.LayerWANTCP, Address: "8.8.8.8:443", Label: "tcp b"},
	{ID: 30, Layer: probe.LayerDNS, Address: "1.1.1.1:53", Label: "dns a"},
	{ID: 31, Layer: probe.LayerDNS, Address: "8.8.8.8:53", Label: "dns b"},
	{ID: 50, Layer: probe.LayerHTTP, Address: "http://a/204", Label: "http a"},
	{ID: 51, Layer: probe.LayerHTTP, Address: "http://b/204", Label: "http b"},
}

func layers(ls ...probe.Layer) map[probe.Layer]bool {
	m := map[probe.Layer]bool{}
	for _, l := range ls {
		m[l] = true
	}
	return m
}

func soakProfile() config.Profile {
	p := config.Standard()
	p.Intervals.NormalMS = int(step / time.Millisecond)
	p.Intervals.FastMS = int(step / time.Millisecond)
	p.Intervals.ISPHopMS = p.Intervals.NormalMS
	p.Intervals.WANICMPSecondaryMS = p.Intervals.NormalMS
	p.Intervals.WANTCPMS = p.Intervals.NormalMS
	p.Intervals.DNSMS = p.Intervals.NormalMS
	p.Intervals.HTTPMS = p.Intervals.NormalMS
	p.Targets.WANICMP = []string{"1.1.1.1", "8.8.8.8"}
	p.Targets.WANTCP = []string{"1.1.1.1:443", "8.8.8.8:443"}
	p.Targets.DNS = []string{"1.1.1.1:53", "8.8.8.8:53"}
	p.Targets.DNSIncludeSystem = false
	p.Targets.HTTP = []config.HTTPTargetConfig{{URL: "http://a/204", Status: 204}, {URL: "http://b/204", Status: 204}}
	return p
}

type app struct {
	db     *sql.DB
	writer *store.StoreWriter
	reader *store.StoreReader
	det    *detector.Detector
	cancel context.CancelFunc
	done   chan struct{}
}

func start(t *testing.T, path string, cfg config.Config, clk *clock) *app {
	t.Helper()
	db, err := store.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.QuickCheck(db); err != nil {
		t.Fatalf("database damaged after restart: %v", err)
	}
	if err := store.InitSchema(db); err != nil {
		t.Fatal(err)
	}
	a := &app{db: db, writer: store.NewStoreWriter(db, cfg), reader: store.NewStoreReader(db), done: make(chan struct{})}
	a.det = detector.NewDetector(cfg, soakProfile(), clk, nil)
	maxID, err := a.reader.MaxEventID()
	if err != nil {
		t.Fatal(err)
	}
	a.det.SetNextEventID(maxID + 1)
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	go func() {
		_ = a.writer.Run(ctx)
		close(a.done)
	}()
	for _, tg := range targets {
		a.writer.QueueTarget(tg)
	}
	return a
}

func (a *app) record(created, closed *detector.Event) {
	if created != nil {
		a.writer.QueueEvent(*created)
	}
	if closed != nil {
		a.writer.QueueEvent(*closed)
	}
}

func (a *app) system(clk *clock, kind netenv.SystemEventKind, detail string) {
	evt := netenv.SystemEvent{Timestamp: clk.t.UnixMilli(), Kind: kind, Detail: detail}
	a.writer.QueueSystemEvent(evt)
	a.record(a.det.ProcessSystemEvent(evt))
}

func (a *app) stop() {
	if evt := a.det.CloseForShutdown(); evt != nil {
		a.writer.QueueEvent(*evt)
	}
	a.cancel()
	<-a.done
	_ = a.db.Close()
}

func (a *app) crash() {
	_ = a.db.Close()
	a.cancel()
	<-a.done
}

func TestSoakWeek(t *testing.T) {
	if os.Getenv("NETSCAN_SOAK") == "" {
		t.Skip("set NETSCAN_SOAK=1 to run the week-long soak simulation")
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))

	cfg := config.DefaultConfig()
	end := time.Now().UTC().Truncate(time.Minute)
	begin := end.Add(-7 * 24 * time.Hour)
	at := func(day int, hh, mm int) time.Time {
		d := begin.Truncate(24 * time.Hour).Add(time.Duration(day) * 24 * time.Hour)
		return d.Add(time.Duration(hh)*time.Hour + time.Duration(mm)*time.Minute)
	}

	wan := layers(probe.LayerWANICMP, probe.LayerWANTCP, probe.LayerDNS, probe.LayerHTTP)
	var script []window
	for day := 1; day <= 6; day++ {
		script = append(script,
			window{start: at(day, 9, 0), end: at(day, 9, 0).Add(time.Duration(day) * time.Minute), down: wan, outage: true, name: fmt.Sprintf("wan day %d", day)},
			window{start: at(day, 21, 30), end: at(day, 21, 30).Add(90 * time.Second), down: layers(probe.LayerDNS, probe.LayerHTTP), outage: true, name: fmt.Sprintf("dns+http day %d", day)},
			window{start: at(day, 15, 0), end: at(day, 15, 10), down: layers(probe.LayerWANICMP), name: fmt.Sprintf("icmp only day %d", day)},
			window{start: at(day, 17, 0), end: at(day, 17, 5), down: layers(probe.LayerDNS), name: fmt.Sprintf("dns only day %d", day)},
		)
	}
	sleepFrom, sleepTo := at(3, 2, 0), at(3, 4, 0)
	crashAt := at(5, 12, 0)
	netChangeAt := at(6, 6, 0)
	for _, w := range script {
		if w.contains(crashAt) || (w.start.Before(sleepTo) && w.end.After(sleepFrom)) {
			t.Fatalf("script error: %s overlaps the crash or sleep", w.name)
		}
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "netscan.db")
	clk := &clock{t: begin}
	a := start(t, path, cfg, clk)

	var lostFrom, lostTo time.Time
	var seq, flushedAt uint64
	slept, crashed, changed := false, false, false
	expected := map[time.Time]int{}

	for clk.t = begin; clk.t.Before(end); clk.t = clk.t.Add(step) {
		now := clk.t
		if !slept && !now.Before(sleepFrom) {
			slept = true
			a.system(clk, netenv.SysEventSuspend, "soak sleep")
			clk.t = sleepTo
			a.system(clk, netenv.SysEventResume, fmt.Sprintf("scheduler resumed after gap of %v", sleepTo.Sub(sleepFrom)))
			now = clk.t
		}
		if !crashed && !now.Before(crashAt) {
			crashed = true
			a.writer.FlushSync()
			if st := a.writer.Stats(); st.DroppedSamples != 0 || st.WriteErrors != 0 {
				t.Errorf("writer lost data before the crash: %+v", st)
			}
			lostFrom = now
			a.crash()
			clk.t = now.Add(30 * time.Second)
			lostTo = clk.t
			a = start(t, path, cfg, clk)
			now = clk.t
		}
		if !changed && !now.Before(netChangeAt) {
			changed = true
			a.system(clk, netenv.SysEventNetworkChange, "soak network change")
		}

		down := map[probe.Layer]bool{}
		for _, w := range script {
			if w.contains(now) {
				for l := range w.down {
					down[l] = true
				}
			}
		}
		for _, tg := range targets {
			seq++
			ok := !down[tg.Layer]
			res := probe.ProbeResult{TargetID: tg.ID, Target: tg, Seq: seq, SendTimeUTC: now.UnixMilli(), SendMonoNS: now.UnixNano(), Reached: ok, OK: ok}
			if ok {
				res.RTTUS = 12000 + int64(seq%7000)
			} else {
				res.ErrCode = probe.ErrTimeout
			}
			annotated, created, closed := a.det.ProcessProbe(res)
			a.writer.QueueSample(annotated)
			a.record(created, closed)
		}
		a.record(a.det.Tick(now))
		expected[now.Truncate(time.Minute)]++
		if seq-flushedAt >= 2000 {
			a.writer.FlushSync()
			flushedAt = seq
		}
	}
	a.writer.FlushSync()

	if st := a.writer.Stats(); st.DroppedSamples != 0 || st.WriteErrors != 0 {
		t.Errorf("writer lost data in the second run: %+v", st)
	}

	events, err := a.reader.QueryEvents(store.EventFilter{FromMS: begin.Add(-time.Hour).UnixMilli(), ToMS: end.UnixMilli(), Limit: 100000})
	if err != nil {
		t.Fatal(err)
	}
	checkEvents(t, events, script)
	checkRollups(t, a.db, expected, sleepFrom, sleepTo, lostFrom, lostTo)

	if err := store.NewCompactor(cfg).Compact(a.db, end); err != nil {
		t.Fatalf("compaction failed: %v", err)
	}
	checkCompaction(t, a.db, events, end, cfg.Retention.RawPartitions)
	a.stop()

	db, err := store.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.QuickCheck(db); err != nil {
		t.Fatalf("database damaged after the soak: %v", err)
	}
	var open int
	if err := db.QueryRow(`SELECT COUNT(*) FROM events WHERE end_ms IS NULL`).Scan(&open); err != nil || open != 0 {
		t.Fatalf("%d events left open after a clean shutdown (%v)", open, err)
	}
}

func checkEvents(t *testing.T, events []detector.Event, script []window) {
	t.Helper()
	seen := map[int64]bool{}
	var outages []detector.Event
	for _, e := range events {
		if seen[e.ID] {
			t.Errorf("event id %d stored twice", e.ID)
		}
		seen[e.ID] = true
		if e.EndMS != nil && *e.EndMS < e.StartMS {
			t.Errorf("event %d ends before it starts", e.ID)
		}
		if e.Kind == detector.EventKindOutage {
			outages = append(outages, e)
		}
	}

	want := 0
	for _, w := range script {
		var match []detector.Event
		for _, e := range outages {
			if e.EndMS == nil {
				continue
			}
			if w.overlaps(time.UnixMilli(e.StartMS), time.UnixMilli(*e.EndMS)) {
				match = append(match, e)
			}
		}
		if !w.outage {
			if len(match) > 0 {
				t.Errorf("%s: should not be an outage, got %d", w.name, len(match))
			}
			continue
		}
		want++
		if len(match) != 1 {
			t.Errorf("%s: want 1 outage, got %d", w.name, len(match))
			continue
		}
		e := match[0]
		startOff := time.UnixMilli(e.StartMS).Sub(w.start)
		dur := time.Duration(*e.DurationMS) * time.Millisecond
		if startOff < -step || startOff > 3*step {
			t.Errorf("%s: outage starts %v from the script", w.name, startOff)
		}
		if diff := dur - w.end.Sub(w.start); diff < -3*step || diff > 4*step {
			t.Errorf("%s: outage lasts %v, script %v", w.name, dur, w.end.Sub(w.start))
		}
	}
	if len(outages) != want {
		t.Errorf("want %d outages in all, got %d", want, len(outages))
	}
	t.Logf("%d events, %d outages", len(events), len(outages))
}

func checkRollups(t *testing.T, db *sql.DB, expected map[time.Time]int, sleepFrom, sleepTo, lostFrom, lostTo time.Time) {
	t.Helper()
	rows, err := db.Query(`SELECT bucket_ms, sent FROM rollups_1m WHERE target_id = ?`, probe.GatewayTargetID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[time.Time]int{}
	for rows.Next() {
		var b int64
		var sent int
		if err := rows.Scan(&b, &sent); err != nil {
			t.Fatal(err)
		}
		got[time.UnixMilli(b).UTC()] = sent
	}
	var missing, wrong []string
	for m, n := range expected {
		if !m.Before(lostFrom.Truncate(time.Minute)) && m.Before(lostTo.Add(time.Minute)) {
			continue
		}
		g, ok := got[m]
		if !ok {
			missing = append(missing, m.Format(time.RFC3339))
			continue
		}
		if g != n {
			wrong = append(wrong, fmt.Sprintf("%s sent %d want %d", m.Format(time.RFC3339), g, n))
		}
	}
	for m := range got {
		if !m.Before(sleepFrom.Add(time.Minute)) && m.Before(sleepTo.Truncate(time.Minute)) {
			t.Errorf("rollup at %s falls inside the sleep gap", m.Format(time.RFC3339))
		}
	}
	sort.Strings(missing)
	sort.Strings(wrong)
	if len(missing) > 0 {
		t.Errorf("%d minutes have no rollup, first: %v", len(missing), missing[:min(5, len(missing))])
	}
	if len(wrong) > 0 {
		t.Errorf("%d minutes have the wrong probe count, first: %v", len(wrong), wrong[:min(5, len(wrong))])
	}
	t.Logf("%d rollup minutes for the gateway", len(got))
}

func checkCompaction(t *testing.T, db *sql.DB, events []detector.Event, now time.Time, keepDays int) {
	t.Helper()
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name LIKE 'samples_%'`)
	if err != nil {
		t.Fatal(err)
	}
	var parts []string
	for rows.Next() {
		var n string
		_ = rows.Scan(&n)
		parts = append(parts, n)
	}
	rows.Close()
	cutoff := now.AddDate(0, 0, -keepDays).Format("20060102")
	for _, p := range parts {
		if strings.TrimPrefix(p, "samples_") < cutoff {
			t.Errorf("partition %s is older than %d days and was kept", p, keepDays)
		}
	}
	for _, e := range events {
		if e.Kind != detector.EventKindOutage || e.EndMS == nil {
			continue
		}
		if time.UnixMilli(*e.EndMS).UTC().Format("20060102") >= cutoff {
			continue
		}
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM event_samples WHERE ts_ms BETWEEN ? AND ?`, e.StartMS, *e.EndMS).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			t.Errorf("outage %d lost its raw samples in compaction", e.ID)
		}
	}
	t.Logf("%d raw partitions kept", len(parts))
}
