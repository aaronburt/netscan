package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	backupPrefix     = "netscan-"
	backupSuffix     = ".db"
	backupTimeLayout = "20060102-150405"
)

type BackupInfo struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	Reason   string `json:"reason"`
	TakenMS  int64  `json:"taken_ms"`
	SizeByte int64  `json:"size_bytes"`
}

type Backups struct {
	db     *sql.DB
	dir    string
	keep   int
	logger *slog.Logger
	now    func() time.Time
	mu     sync.Mutex
}

func NewBackups(db *sql.DB, dir string, keep int, logger *slog.Logger) *Backups {
	if keep < 1 {
		keep = 1
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Backups{db: db, dir: dir, keep: keep, logger: logger, now: time.Now}
}

func (b *Backups) Dir() string { return b.dir }

func (b *Backups) Create(reason string) (BackupInfo, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if err := os.MkdirAll(b.dir, 0755); err != nil {
		return BackupInfo{}, err
	}
	taken := b.now().UTC()
	name := backupName(taken, reason)
	final := filepath.Join(b.dir, name)
	tmp := final + ".tmp"
	_ = os.Remove(tmp)

	if _, err := b.db.Exec("VACUUM INTO ?", tmp); err != nil {
		_ = os.Remove(tmp)
		return BackupInfo{}, fmt.Errorf("writing backup: %w", err)
	}
	if err := CheckFile(tmp); err != nil {
		_ = os.Remove(tmp)
		return BackupInfo{}, fmt.Errorf("new backup failed its check: %w", err)
	}
	if err := os.Rename(tmp, final); err != nil {
		_ = os.Remove(tmp)
		return BackupInfo{}, err
	}

	if err := b.prune(); err != nil {
		b.logger.Warn("could not remove old backups", "error", err)
	}

	info, err := os.Stat(final)
	if err != nil {
		return BackupInfo{}, err
	}
	out := BackupInfo{Name: name, Path: final, Reason: reasonOf(name), TakenMS: taken.UnixMilli(), SizeByte: info.Size()}
	b.logger.Info("database backup written", "path", final, "reason", out.Reason, "size_bytes", out.SizeByte)
	return out, nil
}

func (b *Backups) List() ([]BackupInfo, error) {
	return ListBackups(b.dir)
}

func (b *Backups) prune() error {
	list, err := ListBackups(b.dir)
	if err != nil {
		return err
	}
	var errs []error
	for i := b.keep; i < len(list); i++ {
		if err := os.Remove(list[i].Path); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (b *Backups) Due(interval time.Duration) bool {
	list, err := ListBackups(b.dir)
	if err != nil || len(list) == 0 {
		return true
	}
	return b.now().UTC().Sub(time.UnixMilli(list[0].TakenMS)) >= interval
}

func (b *Backups) Run(ctx context.Context, interval, firstDelay time.Duration) error {
	if interval <= 0 {
		interval = 24 * time.Hour
	}
	check := time.Hour
	if interval < check {
		check = interval
	}
	timer := time.NewTimer(firstDelay)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
			if b.Due(interval) {
				if _, err := b.Create("daily"); err != nil {
					b.logger.Error("scheduled database backup failed", "error", err)
				}
			}
			timer.Reset(check)
		}
	}
}

func backupName(t time.Time, reason string) string {
	name := backupPrefix + t.Format(backupTimeLayout)
	if reason != "" && reason != "daily" {
		name += "-" + sanitizeReason(reason)
	}
	return name + backupSuffix
}

func sanitizeReason(reason string) string {
	var sb strings.Builder
	for _, r := range strings.ToLower(reason) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			sb.WriteRune(r)
		case r == '-' || r == ' ' || r == '_':
			sb.WriteRune('-')
		}
	}
	return strings.Trim(sb.String(), "-")
}

func parseBackupName(name string) (time.Time, bool) {
	if !strings.HasPrefix(name, backupPrefix) || !strings.HasSuffix(name, backupSuffix) {
		return time.Time{}, false
	}
	core := strings.TrimSuffix(strings.TrimPrefix(name, backupPrefix), backupSuffix)
	if len(core) < len(backupTimeLayout) {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation(backupTimeLayout, core[:len(backupTimeLayout)], time.UTC)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

func reasonOf(name string) string {
	core := strings.TrimSuffix(strings.TrimPrefix(name, backupPrefix), backupSuffix)
	if len(core) > len(backupTimeLayout)+1 {
		return core[len(backupTimeLayout)+1:]
	}
	return "daily"
}

func ListBackups(dir string) ([]BackupInfo, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []BackupInfo
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		t, ok := parseBackupName(e.Name())
		if !ok {
			continue
		}
		var size int64
		if info, err := e.Info(); err == nil {
			size = info.Size()
		}
		out = append(out, BackupInfo{
			Name:     e.Name(),
			Path:     filepath.Join(dir, e.Name()),
			Reason:   reasonOf(e.Name()),
			TakenMS:  t.UnixMilli(),
			SizeByte: size,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].TakenMS != out[j].TakenMS {
			return out[i].TakenMS > out[j].TakenMS
		}
		return out[i].Name > out[j].Name
	})
	return out, nil
}

func CheckFile(path string) error {
	dsn := fmt.Sprintf("file:%s?mode=ro&_pragma=busy_timeout(5000)", filepath.ToSlash(path))
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := db.Ping(); err != nil {
		return err
	}
	if err := QuickCheck(db); err != nil {
		return err
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'meta'`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return errors.New("not a NetScan database")
	}
	return nil
}

func RestoreLatestBackup(dbPath, dir string) (BackupInfo, error) {
	list, err := ListBackups(dir)
	if err != nil {
		return BackupInfo{}, err
	}
	if len(list) == 0 {
		return BackupInfo{}, errors.New("no backups found")
	}
	var errs []error
	for _, bk := range list {
		if err := CheckFile(bk.Path); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", bk.Name, err))
			continue
		}
		if err := RestoreBackup(bk.Path, dbPath); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", bk.Name, err))
			continue
		}
		return bk, nil
	}
	return BackupInfo{}, fmt.Errorf("no usable backup: %w", errors.Join(errs...))
}

func RestoreBackup(src, dbPath string) error {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0755); err != nil {
		return err
	}
	tmp := dbPath + ".restore"
	if err := copyFile(src, tmp); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	for _, side := range []string{dbPath + "-wal", dbPath + "-shm", dbPath + "-journal"} {
		if err := os.Remove(side); err != nil && !errors.Is(err, os.ErrNotExist) {
			_ = os.Remove(tmp)
			return err
		}
	}
	if err := os.Rename(tmp, dbPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
