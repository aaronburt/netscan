package health

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aaronburt/netscan/internal/store"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time      { return c.t }
func (c *clock) add(d time.Duration) { c.t = c.t.Add(d) }
func find(r Report, name string) Check {
	for _, c := range r.Checks {
		if c.Name == name {
			return c
		}
	}
	return Check{}
}

func TestProbesGoStale(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}
	m := New(Options{Now: c.now, ProbeStale: time.Minute})
	if r := m.Evaluate(context.Background()); !r.Healthy() {
		t.Fatalf("want healthy while starting, got %+v", r)
	}
	c.add(2 * time.Minute)
	if r := m.Evaluate(context.Background()); r.Healthy() {
		t.Fatal("want unhealthy when no probe ever arrived")
	}
	m.NoteProbe(c.t)
	c.add(30 * time.Second)
	if r := m.Evaluate(context.Background()); !r.Healthy() {
		t.Fatalf("want healthy with a recent probe, got %+v", r)
	}
	c.add(time.Minute)
	r := m.Evaluate(context.Background())
	if r.Healthy() || find(r, "probes").OK {
		t.Fatal("want probes check failing after a stale minute")
	}
	m.restartClock(c.t)
	if r := m.Evaluate(context.Background()); !r.Healthy() {
		t.Fatal("want healthy right after a clock restart")
	}
}

func TestPausedProbesAreHealthy(t *testing.T) {
	c := &clock{t: time.Now()}
	m := New(Options{Now: c.now, ProbeStale: time.Minute, Paused: func() bool { return true }})
	c.add(time.Hour)
	r := m.Evaluate(context.Background())
	if !r.Healthy() || find(r, "probes").Detail != "paused" {
		t.Fatalf("want healthy and paused, got %+v", r)
	}
}

func TestWriterErrorsAreRecentThenClear(t *testing.T) {
	c := &clock{t: time.Now()}
	st := store.WriterStats{WriteErrors: 4, DroppedSamples: 10}
	m := New(Options{Now: c.now, Paused: func() bool { return true }, RecentError: 5 * time.Minute, WriterStats: func() store.WriterStats { return st }})
	if r := m.Evaluate(context.Background()); !r.Healthy() {
		t.Fatalf("errors from before the first check should not fail it: %+v", r)
	}
	st.WriteErrors = 5
	st.LastError = "disk I/O error"
	r := m.Evaluate(context.Background())
	if find(r, "writes").OK {
		t.Fatal("want writes failing after a new error")
	}
	if !find(r, "dropped_samples").OK {
		t.Fatal("dropped samples did not change, want ok")
	}
	st.DroppedSamples = 11
	if r := m.Evaluate(context.Background()); find(r, "dropped_samples").OK {
		t.Fatal("want dropped_samples failing after new drops")
	}
	c.add(6 * time.Minute)
	if r := m.Evaluate(context.Background()); !r.Healthy() {
		t.Fatalf("want healthy once errors stop, got %+v", r)
	}
}

func TestDatabaseFailure(t *testing.T) {
	m := New(Options{Paused: func() bool { return true }, PingDB: func(context.Context) error { return errors.New("database is locked") }})
	r := m.Evaluate(context.Background())
	if r.Healthy() || find(r, "database").Detail != "database is locked" {
		t.Fatalf("want database failure, got %+v", r)
	}
}

func TestExtraChecks(t *testing.T) {
	m := New(Options{Paused: func() bool { return true }, Extra: []func() Check{func() Check { return Check{Name: "disk", OK: false, Detail: "full"} }}})
	if m.Evaluate(context.Background()).Healthy() {
		t.Fatal("want an extra failing check to fail the report")
	}
}

func TestRunReportsAndStops(t *testing.T) {
	m := New(Options{Paused: func() bool { return true }})
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan Report, 1)
	done := make(chan struct{})
	go func() {
		_ = m.Run(ctx, 10*time.Millisecond, func(r Report) {
			select {
			case got <- r:
			default:
			}
		})
		close(done)
	}()
	select {
	case r := <-got:
		if r.App != "netscan" || !r.Healthy() {
			t.Fatalf("unexpected report %+v", r)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no report")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop")
	}
}
