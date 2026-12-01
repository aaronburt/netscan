package notify

import (
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/aaronburt/netscan/internal/detector"
	"github.com/aaronburt/netscan/internal/hub"
)

func newTest(t *testing.T) (*Notifier, *[]string) {
	var got []string
	n := New(5*time.Minute, true, func(title, body string) error { got = append(got, body); return nil },
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	return n, &got
}

func snap(ev *detector.Event, at time.Duration) hub.HubMessage {
	s := detector.Snapshot{TimestampMS: ev.StartMS + at.Milliseconds(), OpenEvent: ev}
	return hub.HubMessage{Kind: hub.MessageSnapshot, Snapshot: &s}
}

func TestNotifiesOnceWhenOutageCrossesThreshold(t *testing.T) {
	n, got := newTest(t)
	ev := &detector.Event{ID: 7, Kind: detector.EventKindOutage, StartMS: 1_000_000}
	n.Handle(snap(ev, 4*time.Minute+59*time.Second))
	if len(*got) != 0 {
		t.Fatalf("notified before threshold: %v", *got)
	}
	n.Handle(snap(ev, 5*time.Minute))
	n.Handle(snap(ev, 6*time.Minute))
	d := int64(400_000)
	closed := *ev
	closed.DurationMS = &d
	n.Handle(hub.HubMessage{Kind: hub.MessageEvent, Event: &closed})
	if len(*got) != 1 {
		t.Fatalf("want exactly 1 notification, got %d: %v", len(*got), *got)
	}
	ev2 := &detector.Event{ID: 8, Kind: detector.EventKindOutage, StartMS: 9_000_000}
	n.Handle(snap(ev2, 5*time.Minute))
	if len(*got) != 2 {
		t.Fatalf("second outage not notified: %d", len(*got))
	}
}

func TestIgnoresShortOutagesAndOtherKinds(t *testing.T) {
	n, got := newTest(t)
	d := int64(120_000)
	n.Handle(hub.HubMessage{Kind: hub.MessageEvent, Event: &detector.Event{ID: 1, Kind: detector.EventKindOutage, DurationMS: &d}})
	long := int64(900_000)
	n.Handle(hub.HubMessage{Kind: hub.MessageEvent, Event: &detector.Event{ID: 2, Kind: detector.EventKindLatency, DurationMS: &long}})
	n.Handle(hub.HubMessage{Kind: hub.MessageEvent, Event: &detector.Event{ID: 3, Kind: detector.EventKindOutage, DurationMS: &long, Flags: detector.EventFlagInterrupted}})
	if len(*got) != 0 {
		t.Fatalf("unexpected notifications: %v", *got)
	}
}

func TestClosedOutageMissedBySnapshotsStillNotifies(t *testing.T) {
	n, got := newTest(t)
	d := int64(600_000)
	n.Handle(hub.HubMessage{Kind: hub.MessageEvent, Event: &detector.Event{ID: 4, Kind: detector.EventKindOutage, DurationMS: &d}})
	if len(*got) != 1 {
		t.Fatalf("want 1, got %d", len(*got))
	}
}

func TestRound(t *testing.T) {
	for in, want := range map[time.Duration]string{30 * time.Second: "30 seconds", time.Minute: "1 minute", 5*time.Minute + 20*time.Second: "5 minutes"} {
		if got := Round(in); got != want {
			t.Errorf("%v: got %q want %q", in, got, want)
		}
	}
}

func TestDisabledSendsNothingAndResumes(t *testing.T) {
	n, got := newTest(t)
	n.SetEnabled(false)
	ev := &detector.Event{ID: 1, Kind: detector.EventKindOutage, StartMS: 1_000_000}
	n.Handle(snap(ev, 10*time.Minute))
	if len(*got) != 0 {
		t.Fatalf("notified while disabled: %v", *got)
	}
	n.SetEnabled(true)
	n.Handle(snap(ev, 10*time.Minute))
	if len(*got) != 1 {
		t.Fatalf("not notified after re-enable: %d", len(*got))
	}
}

func TestMaintenanceSuppressesCompletedOutageAndAllowsOngoingOutageAfterMute(t *testing.T) {
	n, got := newTest(t)
	start := int64(1_000_000)
	muteEnd := start + (10 * time.Minute).Milliseconds()
	n.SetMaintenanceCheck(func(atMS int64) (bool, error) {
		return atMS >= start && atMS < muteEnd, nil
	})
	duration := (6 * time.Minute).Milliseconds()
	closed := &detector.Event{ID: 1, Kind: detector.EventKindOutage, StartMS: start, DurationMS: &duration}
	n.Handle(snap(closed, 5*time.Minute))
	n.Handle(hub.HubMessage{Kind: hub.MessageEvent, Event: closed})
	if len(*got) != 0 {
		t.Fatalf("maintenance sent an alert: %v", *got)
	}
	ongoing := &detector.Event{ID: 2, Kind: detector.EventKindOutage, StartMS: start}
	n.Handle(snap(ongoing, 9*time.Minute))
	n.Handle(snap(ongoing, 10*time.Minute))
	n.Handle(snap(ongoing, 11*time.Minute))
	if len(*got) != 1 {
		t.Fatalf("want one alert for the outage still open after maintenance, got %v", *got)
	}
}
