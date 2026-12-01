package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type MaintenanceWindow struct {
	ID      int64  `json:"id"`
	StartMS int64  `json:"start_ms"`
	EndMS   int64  `json:"end_ms"`
	Label   string `json:"label"`
}

func (r *StoreReader) MaintenanceWindows(ctx context.Context, nowMS int64) ([]MaintenanceWindow, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, start_ms, end_ms, label FROM maintenance_windows
		WHERE end_ms > ? ORDER BY start_ms, id;`, nowMS)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	windows := []MaintenanceWindow{}
	for rows.Next() {
		var window MaintenanceWindow
		if err := rows.Scan(&window.ID, &window.StartMS, &window.EndMS, &window.Label); err != nil {
			return nil, err
		}
		windows = append(windows, window)
	}
	return windows, rows.Err()
}

func (r *StoreReader) OutageMuted(atMS int64) (bool, error) {
	nowMS := time.Now().UnixMilli()
	var muted bool
	err := r.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM maintenance_windows
		WHERE (start_ms <= ? AND end_ms > ?) OR (start_ms <= ? AND end_ms > ?));`, atMS, atMS, nowMS, nowMS).Scan(&muted)
	return muted, err
}

func (r *StoreReader) OverlapsMaintenance(ctx context.Context, startMS, endMS int64) (bool, error) {
	var overlaps bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM maintenance_windows
		WHERE end_ms > ? AND start_ms < ? AND end_ms > start_ms);`, startMS, endMS).Scan(&overlaps)
	return overlaps, err
}

func (w *StoreWriter) CreateMaintenance(ctx context.Context, window MaintenanceWindow) error {
	_, err := w.db.ExecContext(ctx, `INSERT INTO maintenance_windows (start_ms, end_ms, label) VALUES (?, ?, ?);`,
		window.StartMS, window.EndMS, window.Label)
	return err
}

func (w *StoreWriter) UpdateMaintenance(ctx context.Context, window MaintenanceWindow, nowMS int64) error {
	var id int64
	return w.db.QueryRowContext(ctx, `UPDATE maintenance_windows SET start_ms = ?, end_ms = ?, label = ?
		WHERE id = ? AND start_ms > ? RETURNING id;`, window.StartMS, window.EndMS, window.Label, window.ID, nowMS).Scan(&id)
}

func (w *StoreWriter) CancelMaintenance(ctx context.Context, id, nowMS int64) error {
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var changed int64
	err = tx.QueryRowContext(ctx, `DELETE FROM maintenance_windows WHERE id = ? AND start_ms >= ? RETURNING id;`, id, nowMS).Scan(&changed)
	if errors.Is(err, sql.ErrNoRows) {
		err = tx.QueryRowContext(ctx, `UPDATE maintenance_windows SET end_ms = ?
			WHERE id = ? AND end_ms > ? RETURNING id;`, nowMS, id, nowMS).Scan(&changed)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}
