package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/snowtraces/youyou/internal/storage"
)

// RunDataTool performs one offline SQLite maintenance command (backup, restore
// or integrity). It is invoked from `YOUYOU.exe <command>` before the
// Wails desktop or Agent Core initialises, so restore never races the desktop.
func RunDataTool(dataDir string, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("缺少数据工具子命令；可选 backup、restore、integrity")
	}
	dbPath := filepath.Join(dataDir, "youyou.db")
	switch strings.ToLower(args[0]) {
	case "backup":
		if len(args) != 2 {
			return errors.New("用法: YOUYOU.exe backup <目标.db>")
		}
		if err := os.MkdirAll(dataDir, 0o755); err != nil {
			return err
		}
		store, err := storage.Open(dbPath)
		if err != nil {
			return err
		}
		defer store.Close()
		if err := store.Backup(args[1]); err != nil {
			return err
		}
		fmt.Fprintf(out, "backup written: %s\n", args[1])
		return nil
	case "restore":
		if len(args) != 2 {
			return errors.New("用法: YOUYOU.exe restore <备份.db>（先关闭桌面与 agent 模式）")
		}
		return restoreDatabase(dataDir, args[1], out)
	case "integrity":
		if len(args) != 1 {
			return errors.New("用法: YOUYOU.exe integrity")
		}
		if err := os.MkdirAll(dataDir, 0o755); err != nil {
			return err
		}
		store, err := storage.Open(dbPath)
		if err != nil {
			return err
		}
		defer store.Close()
		var result string
		if err := store.DB().QueryRow("PRAGMA integrity_check").Scan(&result); err != nil {
			return err
		}
		fmt.Fprintf(out, "integrity: %s\ndatabase: %s\n", result, dbPath)
		if !strings.EqualFold(result, "ok") {
			return errors.New("integrity check failed")
		}
		return nil
	default:
		return fmt.Errorf("未知数据工具子命令 %q", args[0])
	}
}

func restoreDatabase(dataDir, source string, out io.Writer) error {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	source, err := filepath.Abs(source)
	if err != nil {
		return err
	}
	if info, statErr := os.Stat(source); statErr != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("backup file does not exist: %s", source)
	}
	// Validate the backup before touching the live database.
	validation, err := storage.Open(source)
	if err != nil {
		return fmt.Errorf("invalid backup: %w", err)
	}
	var check string
	if err := validation.DB().QueryRow("PRAGMA integrity_check").Scan(&check); err != nil {
		_ = validation.Close()
		return err
	}
	_ = validation.Close()
	if !strings.EqualFold(check, "ok") {
		return fmt.Errorf("backup integrity check failed: %s", check)
	}
	dbPath := filepath.Join(dataDir, "youyou.db")
	if _, statErr := os.Stat(dbPath); statErr == nil {
		current, err := storage.Open(dbPath)
		if err != nil {
			return err
		}
		pre := filepath.Join(dataDir, "youyou.db.pre-restore-"+time.Now().Format("20060102-150405")+".bak")
		if err := current.Backup(pre); err != nil {
			_ = current.Close()
			return fmt.Errorf("backup current database before restore: %w", err)
		}
		_ = current.Close()
		fmt.Fprintf(out, "current database backed up: %s\n", pre)
	}
	tmp := filepath.Join(dataDir, ".restore-"+time.Now().Format("20060102150405.000000")+".db")
	if err := copyFile(source, tmp); err != nil {
		return err
	}
	defer os.Remove(tmp)
	if err := os.Remove(dbPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("close desktop and agent mode before restore: %w", err)
	}
	_ = os.Remove(dbPath + "-wal")
	_ = os.Remove(dbPath + "-shm")
	if err := os.Rename(tmp, dbPath); err != nil {
		return fmt.Errorf("install restored database: %w", err)
	}
	fmt.Fprintf(out, "restore complete: %s\n", dbPath)
	return nil
}

func copyFile(source, destination string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
