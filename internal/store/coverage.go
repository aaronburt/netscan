package store

import (
	"context"
	"database/sql"
	"sync"
	"time"
)

const (
	CoverageEndShutdown = "shutdown"
	CoverageEndPaused   = "paused"
	CoverageEndGap      = "gap"
	CoverageEndUnclean  = "unclean_exit"
)

type CoverageTracker struct {
	writer  *StoreWriter
	every   time.Duration
	mu      sync.Mutex
	current *CoverageRecord
	nextID  int64
	closed  bool
}

func NewCoverageTracker(db *sql.DB, w *StoreWriter, every time.Duration) (*CoverageTracker, error) {
	if every <= 0 {
		every = time.Minute
	}
	if _, err := db.Exec(`UPDATE coverage SET end_ms = heartbeat_ms, end_reason = ? WHERE end_ms IS NULL;`, CoverageEndUnclean); err != nil {
		return nil, err
	}
	var maxID sql.NullInt64
	if err := db.QueryRow(`SELECT MAX(id) FROM coverage;`).Scan(&maxID); err != nil {
		return nil, err
	}
	return &CoverageTracker{writer: w, every: every, nextID: maxID.Int64 + 1}, nil
}

func (c *CoverageTracker) Beat(at time.Time, paused bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	ms := at.UTC().UnixMilli()
	if paused {
		c.endLocked(ms, CoverageEndPaused)
		return
	}
	if c.current != nil && time.Duration(ms-c.current.HeartbeatMS)*time.Millisecond > 3*c.every {
		c.endLocked(c.current.HeartbeatMS, CoverageEndGap)
	}
	if c.current == nil {
		c.current = &CoverageRecord{ID: c.nextID, StartMS: ms, HeartbeatMS: ms}
		c.nextID++
	} else if ms > c.current.HeartbeatMS {
		c.current.HeartbeatMS = ms
	}
	c.writer.QueueCoverage(*c.current)
}

func (c *CoverageTracker) Close(at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.endLocked(at.UTC().UnixMilli(), CoverageEndShutdown)
	c.closed = true
}

func (c *CoverageTracker) endLocked(ms int64, reason string) {
	if c.current == nil {
		return
	}
	if ms < c.current.StartMS {
		ms = c.current.StartMS
	}
	end := ms
	c.current.HeartbeatMS = max(c.current.HeartbeatMS, ms)
	c.current.EndMS = &end
	c.current.EndReason = reason
	c.writer.QueueCoverage(*c.current)
	c.current = nil
}

func (c *CoverageTracker) Run(ctx context.Context, paused func() bool) error {
	isPaused := func() bool { return paused != nil && paused() }
	c.Beat(time.Now(), isPaused())
	t := time.NewTicker(c.every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case now := <-t.C:
			c.Beat(now, isPaused())
		}
	}
}

type Coverage struct {
	Have      bool  `json:"have"`
	FirstMS   int64 `json:"first_ms"`
	FromMS    int64 `json:"from_ms"`
	ToMS      int64 `json:"to_ms"`
	CoveredMS int64 `json:"covered_ms"`
}

func (c Coverage) Pct() float64 {
	span := c.ToMS - c.FromMS
	if !c.Have || span <= 0 {
		return 0
	}
	return max(0, min(100, float64(c.CoveredMS)/float64(span)*100))
}

func (r *StoreReader) QueryCoverage(fromMS, toMS int64) (Coverage, error) {
	out := Coverage{FromMS: fromMS, ToMS: toMS}
	var first sql.NullInt64
	if err := r.db.QueryRow(`SELECT MIN(start_ms) FROM coverage;`).Scan(&first); err != nil {
		return out, err
	}
	if !first.Valid || first.Int64 > toMS {
		return out, nil
	}
	out.Have = true
	out.FirstMS = first.Int64
	if first.Int64 > fromMS {
		out.FromMS = first.Int64
	}
	err := r.db.QueryRow(`SELECT COALESCE(SUM(MAX(0, MIN(?, COALESCE(end_ms, ?)) - MAX(?, start_ms))), 0)
		FROM coverage
		WHERE start_ms <= ? AND COALESCE(end_ms, ?) >= ?;`, out.ToMS, out.ToMS, out.FromMS, out.ToMS, out.ToMS, out.FromMS).Scan(&out.CoveredMS)
	return out, err
}
