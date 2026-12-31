package storage

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/snowtraces/youyou/pkg/types"
)

// Backup writes a transactionally consistent SQLite snapshot using VACUUM INTO.
// The snapshot includes committed WAL content and is validated before the
// caller-visible destination file is replaced.
func (s *Store) Backup(destination string) error {
	destination = strings.TrimSpace(destination)
	if destination == "" {
		return errors.New("backup destination is required")
	}
	abs, err := filepath.Abs(destination)
	if err != nil {
		return err
	}
	if strings.EqualFold(filepath.Clean(abs), filepath.Clean(s.path)) {
		return errors.New("备份目标不能是当前正在使用的数据库")
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return fmt.Errorf("create backup directory: %w", err)
	}
	tmp := abs + ".tmp-" + types.NewID("bak")
	_ = os.Remove(tmp)
	defer os.Remove(tmp)
	quoted := "'" + strings.ReplaceAll(tmp, "'", "''") + "'"
	if _, err := s.db.Exec("VACUUM INTO " + quoted); err != nil {
		return fmt.Errorf("sqlite vacuum into backup: %w", err)
	}
	check, err := Open(tmp)
	if err != nil {
		return fmt.Errorf("validate backup: %w", err)
	}
	var result string
	err = check.DB().QueryRow("PRAGMA integrity_check").Scan(&result)
	_ = check.Close()
	if err != nil {
		return fmt.Errorf("integrity check backup: %w", err)
	}
	if !strings.EqualFold(result, "ok") {
		return fmt.Errorf("backup integrity check failed: %s", result)
	}
	// Remove a previous destination only after the new snapshot is verified.
	// Windows rename cannot always replace an existing file while scanners hold it.
	if _, err := os.Stat(abs); err == nil {
		_ = os.Chmod(abs, 0o600)
		if err := os.Remove(abs); err != nil {
			return fmt.Errorf("replace previous backup: %w", err)
		}
	}
	if err := os.Rename(tmp, abs); err != nil {
		return fmt.Errorf("install backup snapshot: %w", err)
	}
	return nil
}
