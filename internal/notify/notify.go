// Package notify tells the user when an outage has lasted long enough to
// matter. It watches the hub, so the detector stays unaware of it.
package notify

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/aaronburt/netscan/internal/detector"
	"github.com/aaronburt/netscan/internal/hub"
)

// SendFunc shows one desktop notification. Failures are returned only so the
// caller can log them; a missing notifier is never fatal.
type SendFunc func(title, body string) error

// Notifier raises one notification per outage, at the moment the outage has
// lasted at least the threshold.
type Notifier struct {
	threshold time.Duration
	send      SendFunc
	logger    *slog.Logger

	notifiedID int64 // id of the last outage notified; 0 = none (event ids start at 1)
}

func New(threshold time.Duration, send SendFunc, logger *slog.Logger) *Notifier {
	return &Notifier{threshold: threshold, send: send, logger: logger}
}

// Run consumes hub messages until ctx ends.
func (n *Notifier) Run(ctx context.Context, h *hub.Hub) {
	sub := h.Subscribe()
	defer h.Unsubscribe(sub)
	for {
		select {
		case <-ctx.Done():
			return
		case <-sub.Done():
			// Fell behind and was dropped; resubscribe so alerts keep working.
			sub = h.Subscribe()
		case msg := <-sub.Channel():
			n.Handle(msg)
		}
	}
}

// Handle processes one hub message.
func (n *Notifier) Handle(msg hub.HubMessage) {
	switch msg.Kind {
	case hub.MessageSnapshot:
		if s := msg.Snapshot; s != nil && s.OpenEvent != nil {
			n.check(s.OpenEvent, time.Duration(s.TimestampMS-s.OpenEvent.StartMS)*time.Millisecond)
		}
	case hub.MessageEvent:
		// An outage that closes without a snapshot having seen it cross the
		// threshold still gets its one notification. Outages cut short by the
		// app exiting do not.
		if e := msg.Event; e != nil && e.DurationMS != nil && e.Flags&detector.EventFlagInterrupted == 0 {
			n.check(e, time.Duration(*e.DurationMS)*time.Millisecond)
		}
	}
}

func (n *Notifier) check(e *detector.Event, elapsed time.Duration) {
	if e.Kind != detector.EventKindOutage || e.ID == n.notifiedID || elapsed < n.threshold {
		return
	}
	n.notifiedID = e.ID
	since := time.UnixMilli(e.StartMS).Format("15:04")
	title := "NetScan: significant outage"
	body := fmt.Sprintf("Your internet has been down for %s (since %s).", Round(elapsed), since)
	n.logger.Warn("significant outage", "event_id", e.ID, "elapsed", elapsed.Round(time.Second).String(), "classification", e.Classification)
	if err := n.send(title, body); err != nil {
		n.logger.Debug("desktop notification not shown", "error", err)
	}
}

// Round formats a duration as whole minutes, or seconds under a minute.
func Round(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%d seconds", int(d.Seconds()))
	}
	m := int(d.Minutes())
	if m == 1 {
		return "1 minute"
	}
	return fmt.Sprintf("%d minutes", m)
}
