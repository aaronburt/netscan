package health

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aaronburt/netscan/internal/store"
)

const (
	StatusOK        = "ok"
	StatusUnhealthy = "unhealthy"
)

type Check struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
	Live   bool   `json:"-"`
}

type Report struct {
	App     string  `json:"app"`
	Status  string  `json:"status"`
	Version string  `json:"version,omitempty"`
	UptimeS int64   `json:"uptime_s"`
	Checks  []Check `json:"checks"`
}

func (r Report) Healthy() bool { return r.Status == StatusOK }

func (r Report) Alive() bool {
	for _, c := range r.Checks {
		if c.Live && !c.OK {
			return false
		}
	}
	return true
}

type Options struct {
	Version     string
	ProbeStale  time.Duration
	RecentError time.Duration
	StartGrace  time.Duration
	Paused      func() bool
	WriterStats func() store.WriterStats
	PingDB      func(ctx context.Context) error
	Extra       []func() Check
	Now         func() time.Time
}

type Monitor struct {
	opts       Options
	started    time.Time
	firstStart time.Time
	lastProbe  atomic.Int64

	mu            sync.Mutex
	seenDropped   int64
	seenErrors    int64
	droppedAt     time.Time
	errorsAt      time.Time
	countersReady bool
}

func New(opts Options) *Monitor {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.ProbeStale <= 0 {
		opts.ProbeStale = 3 * time.Minute
	}
	if opts.RecentError <= 0 {
		opts.RecentError = 5 * time.Minute
	}
	if opts.StartGrace <= 0 {
		opts.StartGrace = opts.ProbeStale
	}
	now := opts.Now()
	return &Monitor{opts: opts, started: now, firstStart: now}
}

func (m *Monitor) restartClock(now time.Time) {
	m.mu.Lock()
	m.started = now
	m.mu.Unlock()
	m.lastProbe.Store(0)
}

func (m *Monitor) NoteProbe(t time.Time) {
	m.lastProbe.Store(t.UnixMilli())
}

func (m *Monitor) Evaluate(ctx context.Context) Report {
	now := m.opts.Now()
	m.mu.Lock()
	started := m.started
	m.mu.Unlock()
	checks := []Check{m.probeCheck(now, started), m.dbCheck(ctx)}
	checks = append(checks, m.writerChecks(now)...)
	for _, fn := range m.opts.Extra {
		checks = append(checks, fn())
	}
	status := StatusOK
	for _, c := range checks {
		if !c.OK {
			status = StatusUnhealthy
			break
		}
	}
	return Report{
		App:     "netscan",
		Status:  status,
		Version: m.opts.Version,
		UptimeS: int64(now.Sub(m.firstStart) / time.Second),
		Checks:  checks,
	}
}

func (m *Monitor) probeCheck(now, started time.Time) Check {
	c := Check{Name: "probes", OK: true, Live: true}
	if m.opts.Paused != nil && m.opts.Paused() {
		c.Detail = "paused"
		return c
	}
	last := m.lastProbe.Load()
	if last == 0 {
		if now.Sub(started) > m.opts.StartGrace {
			c.OK = false
			c.Detail = fmt.Sprintf("no probe results for %s", now.Sub(started).Round(time.Second))
		} else {
			c.Detail = "starting"
		}
		return c
	}
	age := now.Sub(time.UnixMilli(last))
	if age > m.opts.ProbeStale {
		c.OK = false
		c.Detail = fmt.Sprintf("no probe results for %s", age.Round(time.Second))
		return c
	}
	c.Detail = fmt.Sprintf("last result %s ago", age.Round(time.Second))
	return c
}

func (m *Monitor) dbCheck(ctx context.Context) Check {
	c := Check{Name: "database", OK: true, Live: true}
	if m.opts.PingDB == nil {
		return c
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := m.opts.PingDB(ctx); err != nil {
		c.OK = false
		c.Detail = err.Error()
	}
	return c
}

func (m *Monitor) writerChecks(now time.Time) []Check {
	writes := Check{Name: "writes", OK: true}
	dropped := Check{Name: "dropped_samples", OK: true}
	if m.opts.WriterStats == nil {
		return []Check{writes, dropped}
	}
	st := m.opts.WriterStats()

	m.mu.Lock()
	if !m.countersReady {
		m.seenDropped, m.seenErrors = st.DroppedSamples, st.WriteErrors
		m.countersReady = true
	}
	if st.WriteErrors != m.seenErrors {
		m.seenErrors = st.WriteErrors
		m.errorsAt = now
	}
	if st.DroppedSamples != m.seenDropped {
		m.seenDropped = st.DroppedSamples
		m.droppedAt = now
	}
	errorsAt, droppedAt := m.errorsAt, m.droppedAt
	m.mu.Unlock()

	if !errorsAt.IsZero() && now.Sub(errorsAt) < m.opts.RecentError {
		writes.OK = false
		writes.Detail = fmt.Sprintf("%d failed writes, last: %s", st.WriteErrors, st.LastError)
	} else if st.WriteErrors > 0 {
		writes.Detail = fmt.Sprintf("%d failed writes earlier", st.WriteErrors)
	}
	if !droppedAt.IsZero() && now.Sub(droppedAt) < m.opts.RecentError {
		dropped.OK = false
		dropped.Detail = fmt.Sprintf("%d samples dropped, still dropping", st.DroppedSamples)
	} else if st.DroppedSamples > 0 {
		dropped.Detail = fmt.Sprintf("%d samples dropped earlier", st.DroppedSamples)
	}
	return []Check{writes, dropped}
}

func (m *Monitor) Run(ctx context.Context, every time.Duration, onReport func(Report)) error {
	if every <= 0 {
		every = 30 * time.Second
	}
	t := time.NewTicker(every)
	defer t.Stop()
	prev := m.opts.Now()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			now := m.opts.Now()
			if now.Sub(prev) > 3*every {
				m.restartClock(now)
			}
			prev = now
			r := m.Evaluate(ctx)
			if onReport != nil {
				onReport(r)
			}
		}
	}
}
