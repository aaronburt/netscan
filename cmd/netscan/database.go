package main

import (
	"database/sql"
	"fmt"
	"log/slog"

	"github.com/aaronburt/netscan/internal/store"
)

func openDatabase(logger *slog.Logger, dbPath, backupDir string) (*sql.DB, error) {
	db, err := store.OpenDB(dbPath)
	if err == nil {
		if err = store.QuickCheck(db); err == nil {
			return db, nil
		}
		_ = db.Close()
	}
	logger.Error("database is damaged, moving it aside", "error", err)
	if qErr := store.QuarantineCorruptDB(dbPath); qErr != nil {
		return nil, fmt.Errorf("could not move damaged database aside: %w", qErr)
	}

	if bk, rErr := store.RestoreLatestBackup(dbPath, backupDir); rErr != nil {
		logger.Warn("no backup could be restored, starting with an empty database", "error", rErr)
	} else {
		logger.Warn("restored database from backup", "backup", bk.Path, "taken_ms", bk.TakenMS)
		db, err = store.OpenDB(dbPath)
		if err == nil {
			if err = store.QuickCheck(db); err == nil {
				return db, nil
			}
			_ = db.Close()
		}
		logger.Error("restored backup did not open, starting with an empty database", "error", err)
		_ = store.QuarantineCorruptDB(dbPath)
	}

	return store.OpenDB(dbPath)
}
