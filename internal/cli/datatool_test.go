package cli

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/snowtraces/youyou/internal/storage"
	"github.com/snowtraces/youyou/pkg/types"
)

func TestBackupAndRestoreRoundTrip(t *testing.T) {
	dataDir := t.TempDir()
	store, err := storage.Open(filepath.Join(dataDir, "youyou.db"))
	if err != nil {
		t.Fatal(err)
	}
	now := types.NowMS()
	if err := store.CreateTask(&types.Task{ID: "roundtrip-1", Title: "before backup", Status: types.TaskPending, Source: "test", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "backup.db")
	var out bytes.Buffer
	if err := RunDataTool(dataDir, []string{"backup", backup}, &out); err != nil {
		t.Fatalf("backup: %v", err)
	}
	// Mutate the live database after the snapshot.
	store, err = storage.Open(filepath.Join(dataDir, "youyou.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec("DELETE FROM tasks WHERE id='roundtrip-1'"); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := RunDataTool(dataDir, []string{"restore", backup}, &out); err != nil {
		t.Fatalf("restore: %v", err)
	}
	store, err = storage.Open(filepath.Join(dataDir, "youyou.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	task, err := store.GetTask("roundtrip-1")
	if err != nil || task.Title != "before backup" {
		t.Fatalf("restored task = %+v err=%v", task, err)
	}
	if !strings.Contains(out.String(), "restore complete") {
		t.Fatalf("restore output = %q", out.String())
	}
}

func TestIntegrityAndErrors(t *testing.T) {
	dataDir := t.TempDir()
	var out bytes.Buffer
	if err := RunDataTool(dataDir, []string{"integrity"}, &out); err != nil {
		t.Fatalf("integrity: %v", err)
	}
	if !strings.Contains(out.String(), "integrity: ok") {
		t.Fatalf("integrity output = %q", out.String())
	}
	invalid := filepath.Join(t.TempDir(), "invalid.db")
	if err := RunDataTool(dataDir, []string{"restore", invalid}, &bytes.Buffer{}); err == nil {
		t.Fatal("missing backup should fail")
	}
	if err := RunDataTool(dataDir, []string{"unknown"}, &bytes.Buffer{}); err == nil {
		t.Fatal("unknown command should fail")
	}
	if err := RunDataTool(dataDir, []string{"backup"}, &bytes.Buffer{}); err == nil {
		t.Fatal("backup without destination should fail")
	}
	if err := RunDataTool(dataDir, []string{"integrity", "extra"}, &bytes.Buffer{}); err == nil {
		t.Fatal("integrity with extra arg should fail")
	}
}
