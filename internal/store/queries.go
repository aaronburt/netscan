package store

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/aaronburt/netscan/internal/detector"
	"github.com/aaronburt/netscan/internal/netenv"
	"github.com/aaronburt/netscan/internal/probe"
)

type EventFilter struct {
	FromMS         int64
	ToMS           int64
	Kind           string
	Classification string
	NetworkID      int64
	Limit          int
	Offset         int
	IncludeNotes   bool
}

type EventDetail struct {
	Event   detector.Event `json:"event"`
	Samples []SampleRecord `json:"samples"`
	Note    string         `json:"note,omitempty"`
}

type SampleRecord struct {
	TimestampMS int64  `json:"ts_ms"`
	LocalTime   string `json:"local_time"`
	TargetID    int    `json:"target_id"`
	TargetLabel string `json:"target_label,omitempty"`
	Layer       string `json:"layer,omitempty"`
	Reached     bool   `json:"reached"`
	OK          bool   `json:"ok"`
	RTTUS       int64  `json:"rtt_us"`
	ErrCode     int    `json:"err"`
	Flags       int    `json:"flags"`
	DNSUS       int64  `json:"dns_us,omitempty"`
	TCPUS       int64  `json:"tcp_us,omitempty"`
	TLSUS       int64  `json:"tls_us,omitempty"`
	TTFBUS      int64  `json:"ttfb_us,omitempty"`
	Status      int    `json:"status,omitempty"`
	ErrText     string `json:"err_text,omitempty"`
	Tier        string `json:"tier"`
}

type RollupRecord struct {
	BucketMS    int64   `json:"bucket_ms"`
	TargetID    int     `json:"target_id"`
	TargetLabel string  `json:"target_label,omitempty"`
	Layer       string  `json:"layer,omitempty"`
	Sent        int     `json:"sent"`
	Reached     int     `json:"reached"`
	OK          int     `json:"ok"`
	Flagged     int     `json:"flagged"`
	LossPct     float64 `json:"loss_pct"`
	MinUS       int64   `json:"min_us"`
	P50US       int64   `json:"p50_us"`
	P95US       int64   `json:"p95_us"`
	MaxUS       int64   `json:"max_us"`
	JitterUS    int64   `json:"jitter_us"`
}

type StoreReader struct {
	db *sql.DB
}

func NewStoreReader(db *sql.DB) *StoreReader {
	return &StoreReader{db: db}
}

const eventMaintenance = `kind = 'outage' AND EXISTS (SELECT 1 FROM maintenance_windows AS m
	WHERE m.end_ms > events.start_ms AND m.start_ms < COALESCE(events.end_ms, ?) AND m.end_ms > m.start_ms)`

func (r *StoreReader) QueryEvents(filter EventFilter) ([]detector.Event, error) {
	where := []string{"1=1"}
	args := []any{filter.IncludeNotes, time.Now().UnixMilli()}

	if filter.FromMS > 0 {
		where = append(where, "start_ms >= ?")
		args = append(args, filter.FromMS)
	}
	if filter.ToMS > 0 {
		where = append(where, "start_ms <= ?")
		args = append(args, filter.ToMS)
	}
	if filter.Kind != "" {
		where = append(where, "kind = ?")
		args = append(args, filter.Kind)
	}
	if filter.Classification != "" {
		where = append(where, "classification = ?")
		args = append(args, filter.Classification)
	}
	if filter.NetworkID > 0 {
		where = append(where, "network_id = ?")
		args = append(args, filter.NetworkID)
	}

	limit := filter.Limit
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	args = append(args, limit, filter.Offset)

	query := fmt.Sprintf(`SELECT
		id, kind, classification, network_id, start_ms, start_uncert_ms, end_ms, end_uncert_ms,
		duration_ms, layers_down, flags, gateway_ok_pct, isp_hop_ok_pct, context, profile_id,
		CASE WHEN ? THEN note ELSE '' END, %s
	FROM events
	WHERE %s
	ORDER BY start_ms DESC
	LIMIT ? OFFSET ?;`, eventMaintenance, strings.Join(where, " AND "))

	rows, err := r.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var events []detector.Event
	for rows.Next() {
		var e detector.Event
		var kindStr, classStr string
		var endMS, endUncert, duration sql.NullInt64
		var gwPct, ispPct sql.NullFloat64
		var ctxStr sql.NullString
		var profileID sql.NullInt64

		if err := rows.Scan(
			&e.ID,
			&kindStr,
			&classStr,
			&e.NetworkID,
			&e.StartMS,
			&e.StartUncertMS,
			&endMS,
			&endUncert,
			&duration,
			&e.LayersDown,
			&e.Flags,
			&gwPct,
			&ispPct,
			&ctxStr,
			&profileID,
			&e.Note,
			&e.Maintenance,
		); err != nil {
			return nil, err
		}

		e.Kind = detector.EventKind(kindStr)
		e.Classification = detector.Classification(classStr)
		if endMS.Valid {
			e.EndMS = &endMS.Int64
		}
		if endUncert.Valid {
			e.EndUncertMS = &endUncert.Int64
		}
		if duration.Valid {
			e.DurationMS = &duration.Int64
		}
		if gwPct.Valid {
			e.GatewayOKPct = gwPct.Float64
		}
		if ispPct.Valid {
			e.ISPHopOKPct = ispPct.Float64
		}
		if ctxStr.Valid {
			e.ContextJSON = ctxStr.String
		}

		if profileID.Valid {
			e.ProfileID = profileID.Int64
		}

		events = append(events, e)
	}

	return events, nil
}

func (r *StoreReader) QueryEventByID(id int64) (*EventDetail, error) {
	query := `SELECT
		id, kind, classification, network_id, start_ms, start_uncert_ms, end_ms, end_uncert_ms,
		duration_ms, layers_down, flags, gateway_ok_pct, isp_hop_ok_pct, context, profile_id, note, ` + eventMaintenance + `
	FROM events WHERE id = ?;`

	row := r.db.QueryRow(query, time.Now().UnixMilli(), id)

	var e detector.Event
	var kindStr, classStr string
	var endMS, endUncert, duration sql.NullInt64
	var gwPct, ispPct sql.NullFloat64
	var ctxStr sql.NullString
	var profileID sql.NullInt64

	if err := row.Scan(
		&e.ID,
		&kindStr,
		&classStr,
		&e.NetworkID,
		&e.StartMS,
		&e.StartUncertMS,
		&endMS,
		&endUncert,
		&duration,
		&e.LayersDown,
		&e.Flags,
		&gwPct,
		&ispPct,
		&ctxStr,
		&profileID,
		&e.Note,
		&e.Maintenance,
	); err != nil {
		return nil, err
	}

	e.Kind = detector.EventKind(kindStr)
	e.Classification = detector.Classification(classStr)
	if endMS.Valid {
		e.EndMS = &endMS.Int64
	}
	if endUncert.Valid {
		e.EndUncertMS = &endUncert.Int64
	}
	if duration.Valid {
		e.DurationMS = &duration.Int64
	}
	if gwPct.Valid {
		e.GatewayOKPct = gwPct.Float64
	}
	if ispPct.Valid {
		e.ISPHopOKPct = ispPct.Float64
	}
	if ctxStr.Valid {
		e.ContextJSON = ctxStr.String
	}

	if profileID.Valid {
		e.ProfileID = profileID.Int64
	}

	margin := int64(30000)
	if e.Kind == detector.EventKindBlip || e.Kind == detector.EventKindLatency {
		margin = 15000
	}
	winStart := e.StartMS - margin
	winEnd := time.Now().UTC().UnixMilli()
	if e.EndMS != nil {
		winEnd = *e.EndMS + margin
	}

	samples, err := r.QuerySamplesRange(winStart, winEnd, 0, false, 5000)
	if err != nil {
		return nil, err
	}

	return &EventDetail{
		Event:   e,
		Samples: samples,
		Note:    e.Note,
	}, nil
}

func (r *StoreReader) QuerySamplesRange(fromMS, toMS int64, targetID int, failedOnly bool, limit int) ([]SampleRecord, error) {
	if limit <= 0 || limit > 10000 {
		limit = 1000
	}

	tables, err := r.findMatchingPartitionTables(fromMS, toMS)
	if err != nil {
		return nil, err
	}

	var subQueries []string
	var args []any

	for _, tbl := range tables {
		subQ := fmt.Sprintf(`SELECT ts_ms, target_id, reached, ok, rtt_us, err, flags, dns_us, tcp_us, tls_us, ttfb_us, status, err_text, 'raw' as tier
		FROM %s WHERE ts_ms >= ? AND ts_ms <= ?`, tbl)
		subQueries = append(subQueries, subQ)
		args = append(args, fromMS, toMS)
	}

	eventQ := `SELECT ts_ms, target_id, reached, ok, rtt_us, err, flags, dns_us, tcp_us, tls_us, ttfb_us, status, err_text, 'event_window' as tier
	FROM event_samples WHERE ts_ms >= ? AND ts_ms <= ?`
	subQueries = append(subQueries, eventQ)
	args = append(args, fromMS, toMS)

	unionQuery := strings.Join(subQueries, " UNION ALL ")

	filterClauses := []string{}
	if targetID > 0 {
		filterClauses = append(filterClauses, "u.target_id = ?")
		args = append(args, targetID)
	}
	if failedOnly {
		filterClauses = append(filterClauses, "u.ok = 0")
	}

	whereExtra := ""
	if len(filterClauses) > 0 {
		whereExtra = "WHERE " + strings.Join(filterClauses, " AND ")
	}

	fullQuery := fmt.Sprintf(`SELECT
		u.ts_ms, u.target_id, u.reached, u.ok, u.rtt_us, u.err, u.flags,
		u.dns_us, u.tcp_us, u.tls_us, u.ttfb_us, u.status, u.err_text, u.tier,
		COALESCE(t.label, ''), COALESCE(t.layer, '')
	FROM (%s) u
	LEFT JOIN targets t ON t.id = u.target_id
	%s
	ORDER BY u.ts_ms ASC
	LIMIT ?;`, unionQuery, whereExtra)
	args = append(args, limit)

	rows, err := r.db.Query(fullQuery, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var records []SampleRecord
	for rows.Next() {
		var s SampleRecord
		var reachedInt, okInt int
		var errVal, rtt, dns, tcp, tls, ttfb, status sql.NullInt64
		var errText, tier, label, layer sql.NullString

		if err := rows.Scan(
			&s.TimestampMS,
			&s.TargetID,
			&reachedInt,
			&okInt,
			&rtt,
			&errVal,
			&s.Flags,
			&dns,
			&tcp,
			&tls,
			&ttfb,
			&status,
			&errText,
			&tier,
			&label,
			&layer,
		); err != nil {
			return nil, err
		}

		s.Reached = reachedInt == 1
		s.OK = okInt == 1
		if rtt.Valid {
			s.RTTUS = rtt.Int64
		}
		if errVal.Valid {
			s.ErrCode = int(errVal.Int64)
		}
		if dns.Valid {
			s.DNSUS = dns.Int64
		}
		if tcp.Valid {
			s.TCPUS = tcp.Int64
		}
		if tls.Valid {
			s.TLSUS = tls.Int64
		}
		if ttfb.Valid {
			s.TTFBUS = ttfb.Int64
		}
		if status.Valid {
			s.Status = int(status.Int64)
		}
		if errText.Valid {
			s.ErrText = errText.String
		}
		if tier.Valid {
			s.Tier = tier.String
		}
		if label.Valid {
			s.TargetLabel = label.String
		}
		if layer.Valid {
			s.Layer = layer.String
		}

		tLocal := time.UnixMilli(s.TimestampMS).Local()
		s.LocalTime = tLocal.Format(time.RFC3339)

		records = append(records, s)
	}

	return records, nil
}

func (r *StoreReader) findMatchingPartitionTables(fromMS, toMS int64) ([]string, error) {
	query := `SELECT name FROM sqlite_master WHERE type='table' AND name LIKE 'samples_20%' ORDER BY name ASC;`
	rows, err := r.db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	fromDay := time.UnixMilli(fromMS).UTC().Format("20060102")
	toDay := time.UnixMilli(toMS).UTC().Format("20060102")

	var matched []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err == nil {
			dayStr := strings.TrimPrefix(name, "samples_")
			if dayStr >= fromDay && dayStr <= toDay {
				matched = append(matched, name)
			}
		}
	}
	return matched, nil
}

func (r *StoreReader) QueryRollups(fromMS, toMS int64, targetID int, layer string) ([]RollupRecord, error) {
	var records []RollupRecord
	err := r.rollupRows(fromMS, toMS, targetID, layer, func(row RollupRow) {
		records = append(records, row.RollupRecord)
	})
	if err != nil {
		return nil, err
	}
	return records, nil
}

// RollupRow is a one-minute summary with the address of the target it belongs
// to, which the report prints beside each check.
type RollupRow struct {
	RollupRecord
	Address string
}

// ForEachRollup calls fn for every one-minute summary in [fromMS, toMS], oldest
// first, without holding them all in memory. A month of summaries is hundreds
// of thousands of rows, which the report folds into totals as they arrive.
func (r *StoreReader) ForEachRollup(fromMS, toMS int64, fn func(RollupRow)) error {
	return r.rollupRows(fromMS, toMS, 0, "", fn)
}

func (r *StoreReader) rollupRows(fromMS, toMS int64, targetID int, layer string, fn func(RollupRow)) error {
	where := []string{"r.bucket_ms >= ?", "r.bucket_ms <= ?"}
	args := []any{fromMS, toMS}

	if targetID > 0 {
		where = append(where, "r.target_id = ?")
		args = append(args, targetID)
	}
	if layer != "" {
		where = append(where, "t.layer = ?")
		args = append(args, layer)
	}

	query := fmt.Sprintf(`SELECT
		r.bucket_ms, r.target_id, r.sent, r.reached, r.ok, r.flagged,
		r.min_us, r.p50_us, r.p95_us, r.max_us, r.jitter_us,
		COALESCE(t.label, ''), COALESCE(t.layer, ''), COALESCE(t.address, '')
	FROM rollups_1m r
	LEFT JOIN targets t ON t.id = r.target_id
	WHERE %s
	ORDER BY r.bucket_ms ASC, r.target_id ASC;`, strings.Join(where, " AND "))

	rows, err := r.db.Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var rr RollupRow
		var min, p50, p95, max, jitter sql.NullInt64
		var label, layerStr, address sql.NullString

		if err := rows.Scan(
			&rr.BucketMS,
			&rr.TargetID,
			&rr.Sent,
			&rr.Reached,
			&rr.OK,
			&rr.Flagged,
			&min,
			&p50,
			&p95,
			&max,
			&jitter,
			&label,
			&layerStr,
			&address,
		); err != nil {
			return err
		}

		if min.Valid {
			rr.MinUS = min.Int64
		}
		if p50.Valid {
			rr.P50US = p50.Int64
		}
		if p95.Valid {
			rr.P95US = p95.Int64
		}
		if max.Valid {
			rr.MaxUS = max.Int64
		}
		if jitter.Valid {
			rr.JitterUS = jitter.Int64
		}
		if label.Valid {
			rr.TargetLabel = label.String
		}
		if layerStr.Valid {
			rr.Layer = layerStr.String
		}
		if address.Valid {
			rr.Address = address.String
		}

		if rr.Sent > 0 {
			failed := rr.Sent - rr.OK
			rr.LossPct = (float64(failed) / float64(rr.Sent)) * 100.0
		}

		fn(rr)
	}

	return rows.Err()
}

// QuerySystemEvents returns the system events (sleep gaps, gateway and ISP hop
// changes) with a timestamp in [fromMS, toMS], oldest first. The writer has
// always recorded them; the report is the first thing to read them back.
func (r *StoreReader) QuerySystemEvents(fromMS, toMS int64) ([]netenv.SystemEvent, error) {
	rows, err := r.db.Query(`SELECT id, ts_ms, kind, COALESCE(detail, '')
		FROM system_events
		WHERE ts_ms >= ? AND ts_ms <= ?
		ORDER BY ts_ms ASC, id ASC;`, fromMS, toMS)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	events := []netenv.SystemEvent{}
	for rows.Next() {
		var e netenv.SystemEvent
		var kind string
		if err := rows.Scan(&e.ID, &e.Timestamp, &kind, &e.Detail); err != nil {
			return nil, err
		}
		e.Kind = netenv.SystemEventKind(kind)
		events = append(events, e)
	}
	return events, rows.Err()
}

type StatsSummary struct {
	Outages24H   int     `json:"outages_24h"`
	Outages7D    int     `json:"outages_7d"`
	Blips24H     int     `json:"blips_24h"`
	Blips7D      int     `json:"blips_7d"`
	CoveragePct  float64 `json:"coverage_pct"`
	CoverageHave bool    `json:"coverage_have"`
	CoverageFrom int64   `json:"coverage_from_ms"`
	TotalLossPct float64 `json:"total_loss_pct"`
}

func (r *StoreReader) QueryStats(now time.Time) (StatsSummary, error) {
	var stats StatsSummary

	dayAgo := now.AddDate(0, 0, -1).UnixMilli()
	weekAgo := now.AddDate(0, 0, -7).UnixMilli()

	row24h := r.db.QueryRow(`SELECT
		COUNT(CASE WHEN kind = 'outage' THEN 1 END),
		COUNT(CASE WHEN kind = 'blip' THEN 1 END)
	FROM events WHERE start_ms >= ?;`, dayAgo)
	_ = row24h.Scan(&stats.Outages24H, &stats.Blips24H)

	row7d := r.db.QueryRow(`SELECT
		COUNT(CASE WHEN kind = 'outage' THEN 1 END),
		COUNT(CASE WHEN kind = 'blip' THEN 1 END)
	FROM events WHERE start_ms >= ?;`, weekAgo)
	_ = row7d.Scan(&stats.Outages7D, &stats.Blips7D)

	stats.TotalLossPct, _ = r.MinuteLossPct(weekAgo, now.UnixMilli())

	if cov, err := r.QueryCoverage(weekAgo, now.UnixMilli()); err == nil && cov.Have {
		stats.CoverageHave = true
		stats.CoveragePct = cov.Pct()
		stats.CoverageFrom = cov.FromMS
	}

	return stats, nil
}

func (r *StoreReader) MinuteLossPct(fromMS, toMS int64) (float64, error) {
	var sum float64
	var n int64
	err := r.db.QueryRow(`SELECT
		COALESCE(SUM(CAST(r.sent - r.ok AS REAL) / r.sent), 0),
		COUNT(*)
	FROM rollups_1m r
	LEFT JOIN targets t ON t.id = r.target_id
	WHERE r.bucket_ms >= ? AND r.bucket_ms <= ? AND r.sent > 0
		AND COALESCE(t.layer, '') != 'isp_hop';`, fromMS, toMS).Scan(&sum, &n)
	if err != nil || n == 0 {
		return 0, err
	}
	return sum / float64(n) * 100, nil
}

// MaxEventID returns the highest event id stored, or 0 when there are none.
// KnownTargets returns every (layer, address, id) the database has recorded,
// so the registry can keep giving each host the id its history is stored under.
func (r *StoreReader) KnownTargets() ([]probe.KnownTarget, error) {
	rows, err := r.db.Query(`SELECT id, layer, address FROM targets ORDER BY id;`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []probe.KnownTarget
	for rows.Next() {
		var k probe.KnownTarget
		var layer string
		if err := rows.Scan(&k.ID, &layer, &k.Address); err != nil {
			return nil, err
		}
		k.Layer = probe.Layer(layer)
		out = append(out, k)
	}
	return out, rows.Err()
}

func (r *StoreReader) MaxEventID() (int64, error) {
	var id int64
	err := r.db.QueryRow(`SELECT COALESCE(MAX(id), 0) FROM events;`).Scan(&id)
	return id, err
}
