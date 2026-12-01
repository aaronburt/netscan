package notify

import (
	"strings"
	"sync"
	"time"

	"github.com/aaronburt/netscan/internal/health"
)

type HealthAlerts struct {
	n     *Notifier
	after time.Duration

	mu       sync.Mutex
	badSince time.Time
	alerted  bool
}

func NewHealthAlerts(n *Notifier, after time.Duration) *HealthAlerts {
	if after <= 0 {
		after = 5 * time.Minute
	}
	return &HealthAlerts{n: n, after: after}
}

func (h *HealthAlerts) Observe(r health.Report, now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if !h.n.Enabled() {
		h.badSince = time.Time{}
		h.alerted = false
		return
	}

	if r.Healthy() {
		if h.alerted {
			h.n.logger.Info("NetScan is working normally again")
			h.n.deliver("NetScan is working again", "The problem NetScan reported has cleared.")
		}
		h.badSince = time.Time{}
		h.alerted = false
		return
	}

	if h.badSince.IsZero() {
		h.badSince = now
	}
	if h.alerted || now.Sub(h.badSince) < h.after {
		return
	}
	h.alerted = true
	issue := Failing(r)
	h.n.logger.Warn("NetScan needs attention", "problems", issue, "for", now.Sub(h.badSince).Round(time.Second).String())
	h.n.deliver("NetScan needs attention", "NetScan has had a problem for "+Round(now.Sub(h.badSince))+": "+issue+".")
}

func Failing(r health.Report) string {
	var parts []string
	for _, c := range r.Checks {
		if !c.OK {
			if c.Detail != "" {
				parts = append(parts, c.Name+" ("+c.Detail+")")
			} else {
				parts = append(parts, c.Name)
			}
		}
	}
	return strings.Join(parts, ", ")
}
