package notify

import (
	"context"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/aaronburt/netscan/internal/detector"
	"github.com/aaronburt/netscan/internal/hub"
)

type SendFunc func(title, body string) error

type Notifier struct {
	threshold        time.Duration
	send             SendFunc
	logger           *slog.Logger
	enabled          atomic.Bool
	maintenanceCheck func(int64) (bool, error)

	notifiedID int64
}

func New(threshold time.Duration, enabled bool, send SendFunc, logger *slog.Logger) *Notifier {
	n := &Notifier{threshold: threshold, send: send, logger: logger}
	n.enabled.Store(enabled)
	return n
}

func (n *Notifier) SetEnabled(on bool) { n.enabled.Store(on) }

func (n *Notifier) Enabled() bool { return n.enabled.Load() }
func (n *Notifier) SetMaintenanceCheck(check func(int64) (bool, error)) {
	n.maintenanceCheck = check
}
func (n *Notifier) Run(ctx context.Context, h *hub.Hub) {
	sub := h.Subscribe()
	defer h.Unsubscribe(sub)
	for {
		select {
		case <-ctx.Done():
			return
		case <-sub.Done():
			sub = h.Subscribe()
		case msg := <-sub.Channel():
			n.Handle(msg)
		}
	}
}
func (n *Notifier) Handle(msg hub.HubMessage) {
	if !n.enabled.Load() {
		return
	}
	switch msg.Kind {
	case hub.MessageSnapshot:
		if s := msg.Snapshot; s != nil && s.OpenEvent != nil {
			n.check(s.OpenEvent, time.Duration(s.TimestampMS-s.OpenEvent.StartMS)*time.Millisecond, s.TimestampMS)
		}
	case hub.MessageEvent:
		if e := msg.Event; e != nil && e.DurationMS != nil && e.Flags&detector.EventFlagInterrupted == 0 {
			endedAt := e.StartMS + *e.DurationMS
			if e.EndMS != nil {
				endedAt = *e.EndMS
			}
			n.check(e, time.Duration(*e.DurationMS)*time.Millisecond, endedAt)
		}
	}
}

func (n *Notifier) check(e *detector.Event, elapsed time.Duration, atMS int64) {
	if e.Kind != detector.EventKindOutage || e.ID == n.notifiedID || elapsed < n.threshold {
		return
	}
	if n.maintenanceCheck != nil {
		muted, err := n.maintenanceCheck(atMS)
		if err != nil {
			n.logger.Warn("could not check planned maintenance", "error", err)
		}
		if muted {
			return
		}
	}
	n.notifiedID = e.ID
	since := time.UnixMilli(e.StartMS).Format("15:04")
	title := "NetScan: significant outage"
	body := fmt.Sprintf("Your internet has been down for %s (since %s).", Round(elapsed), since)
	n.logger.Warn("significant outage", "event_id", e.ID, "elapsed", elapsed.Round(time.Second).String(), "classification", e.Classification)
	n.deliver(title, body)
}

func (n *Notifier) deliver(title, body string) {
	if !n.enabled.Load() || n.send == nil {
		return
	}
	if err := n.send(title, body); err != nil {
		n.logger.Debug("desktop notification not shown", "error", err)
	}
}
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
