package notify

import (
	"strings"
	"testing"
	"time"

	"github.com/aaronburt/netscan/internal/health"
)

func bad(detail string) health.Report {
	return health.Report{App: "netscan", Status: health.StatusUnhealthy, Checks: []health.Check{
		{Name: "probes", OK: true},
		{Name: "disk", OK: false, Detail: detail},
	}}
}

func good() health.Report {
	return health.Report{App: "netscan", Status: health.StatusOK, Checks: []health.Check{{Name: "disk", OK: true}}}
}

func TestHealthAlertsAfterDelayOnceThenRecovers(t *testing.T) {
	n, got := newTest(t)
	h := NewHealthAlerts(n, 5*time.Minute)
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	h.Observe(bad("only 100 MB free"), t0)
	h.Observe(bad("only 100 MB free"), t0.Add(4*time.Minute))
	if len(*got) != 0 {
		t.Fatalf("alerted too early: %v", *got)
	}
	h.Observe(bad("only 90 MB free"), t0.Add(5*time.Minute))
	h.Observe(bad("only 80 MB free"), t0.Add(10*time.Minute))
	if len(*got) != 1 || !strings.Contains((*got)[0], "disk (only 90 MB free)") || !strings.Contains((*got)[0], "5 minutes") {
		t.Fatalf("want one alert naming the problem, got %v", *got)
	}
	h.Observe(good(), t0.Add(11*time.Minute))
	if len(*got) != 2 || !strings.Contains((*got)[1], "cleared") {
		t.Fatalf("want a recovery message, got %v", *got)
	}
	h.Observe(good(), t0.Add(12*time.Minute))
	if len(*got) != 2 {
		t.Fatalf("recovery should be sent once, got %v", *got)
	}
}

func TestHealthAlertsBlipDoesNotAlert(t *testing.T) {
	n, got := newTest(t)
	h := NewHealthAlerts(n, 5*time.Minute)
	t0 := time.Now()
	h.Observe(bad("x"), t0)
	h.Observe(good(), t0.Add(4*time.Minute))
	h.Observe(bad("x"), t0.Add(6*time.Minute))
	h.Observe(bad("x"), t0.Add(10*time.Minute))
	if len(*got) != 0 {
		t.Fatalf("the problem restarted at 6 min, no alert yet, got %v", *got)
	}
}

func TestHealthAlertsRespectOffSwitch(t *testing.T) {
	n, got := newTest(t)
	n.SetEnabled(false)
	h := NewHealthAlerts(n, time.Minute)
	t0 := time.Now()
	h.Observe(bad("x"), t0)
	h.Observe(bad("x"), t0.Add(10*time.Minute))
	if len(*got) != 0 {
		t.Fatalf("alerts are off, got %v", *got)
	}
	n.SetEnabled(true)
	h.Observe(bad("x"), t0.Add(11*time.Minute))
	h.Observe(bad("x"), t0.Add(13*time.Minute))
	if len(*got) != 1 {
		t.Fatalf("want an alert timed from when alerts came back on, got %v", *got)
	}
}
