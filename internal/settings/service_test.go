package settings

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/snowtraces/youyou/internal/security"
	"github.com/snowtraces/youyou/internal/storage"
	"github.com/snowtraces/youyou/pkg/types"
)

func setup(t *testing.T) (*Service, *security.Service, string) {
	t.Helper()
	root := t.TempDir()
	store, err := storage.Open(filepath.Join(t.TempDir(), "settings.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	sec, err := security.NewService(security.Policy{Workspace: root})
	if err != nil {
		t.Fatal(err)
	}
	return NewService(store, sec, root), sec, root
}

func TestSettingsDefaultsPersistAndApplySecurityPolicy(t *testing.T) {
	svc, sec, root := setup(t)
	defaults, err := svc.Get()
	if err != nil {
		t.Fatal(err)
	}
	if !defaults.AutoApproveL2 || defaults.ASRProvider != "sensevoice" || len(defaults.AllowedDirectories) != 0 {
		t.Fatalf("defaults = %+v", defaults)
	}
	extra := t.TempDir()
	updated, err := svc.Update(types.AppSettings{
		AllowedDirectories: []string{extra}, AutoApproveL2: true, MaxConcurrentTasks: 3,
		MaxTaskSteps: 12, ASRProvider: "disabled", ASRTimeoutSeconds: 30, Theme: "light",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !updated.AutoApproveL2 || len(updated.AllowedDirectories) != 1 {
		t.Fatalf("updated = %+v", updated)
	}
	loaded, err := svc.Get()
	if err != nil || !loaded.AutoApproveL2 || loaded.ASRProvider != "disabled" || loaded.WorkspaceRoot != root {
		t.Fatalf("reloaded = %+v err=%v", loaded, err)
	}
	if !sec.Policy().AutoApproveL2 {
		t.Fatal("security policy was not updated")
	}
	reloadedSvc := NewService(svc.store, sec, root)
	fromStore, _ := reloadedSvc.Get()
	if len(fromStore.AllowedDirectories) != 1 {
		t.Fatalf("allowed dirs were not persisted: %+v", fromStore)
	}
}

func TestSettingsRejectInvalidValues(t *testing.T) {
	svc, sec, _ := setup(t)
	base := svc.Defaults()
	bad := []types.AppSettings{}
	v := base
	v.AllowedDirectories = []string{filepath.Join(t.TempDir(), "missing")}
	bad = append(bad, v)
	v = base
	v.MaxConcurrentTasks = 99
	bad = append(bad, v)
	v = base
	v.MaxTaskSteps = 0
	bad = append(bad, v)
	v = base
	v.ASRProvider = "command"
	bad = append(bad, v)
	v = base
	v.ASRProvider = "unknown"
	bad = append(bad, v)
	v = base
	v.ASRTimeoutSeconds = 1
	bad = append(bad, v)
	v = base
	v.Theme = "neon"
	bad = append(bad, v)
	for i, input := range bad {
		if _, err := svc.Update(input); err == nil {
			t.Errorf("bad settings %d accepted", i)
		}
	}
	if sec.Policy().AutoApproveL2 {
		t.Fatal("failed updates changed security policy")
	}
}

func TestLegacyWorkspaceIsRemovedFromAllowedDirectoriesOnce(t *testing.T) {
	svc, _, root := setup(t)
	extra := t.TempDir()
	legacy := map[string]any{
		"allowed_directories":  []string{root, extra},
		"default_workspace":    root,
		"auto_approve_l2":      true,
		"max_concurrent_tasks": 2,
		"max_task_steps":       20,
		"asr_provider":         "disabled",
		"asr_timeout_seconds":  30,
		"theme":                "dark",
	}
	if err := svc.store.SetSetting(storageKey, legacy); err != nil {
		t.Fatal(err)
	}
	loaded, err := svc.Get()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.WorkspaceRoot != root {
		t.Fatalf("workspace root = %q, want %q", loaded.WorkspaceRoot, root)
	}
	if len(loaded.AllowedDirectories) != 1 || !sameDirectory(loaded.AllowedDirectories[0], extra) {
		t.Fatalf("legacy implicit workspace was not removed: %+v", loaded.AllowedDirectories)
	}
	var persisted storedSettings
	found, err := svc.store.GetSetting(storageKey, &persisted)
	if err != nil || !found {
		t.Fatalf("read migrated settings: found=%v err=%v", found, err)
	}
	if persisted.LegacyDefaultWorkspace != "" {
		t.Fatalf("legacy default_workspace field was persisted again: %q", persisted.LegacyDefaultWorkspace)
	}
	if len(persisted.AllowedDirectories) != 1 || !sameDirectory(persisted.AllowedDirectories[0], extra) {
		t.Fatalf("migrated allowed directories = %+v", persisted.AllowedDirectories)
	}
	// An explicitly restored extra directory must survive a later save/read.
	if err := os.MkdirAll(extra, 0o755); err != nil {
		t.Fatal(err)
	}
	loaded.Theme = "light"
	if _, err := svc.Update(loaded); err != nil {
		t.Fatal(err)
	}
	reloaded, err := svc.Get()
	if err != nil || len(reloaded.AllowedDirectories) != 1 {
		t.Fatalf("reloaded = %+v err=%v", reloaded, err)
	}
}

func TestProxySettingsValidation(t *testing.T) {
	svc, _, _ := setup(t)
	cfg := svc.Defaults()
	cfg.HTTPProxy = " http://127.0.0.1:7890 "
	cfg.NoProxy = " localhost, .example.com "
	updated, err := svc.Update(cfg)
	if err != nil {
		t.Fatalf("expected valid proxy settings, got %v", err)
	}
	if updated.HTTPProxy != "http://127.0.0.1:7890" || updated.NoProxy != "localhost, .example.com" {
		t.Fatalf("unexpected normalized proxy settings: %+v", updated)
	}
	cfg.HTTPProxy = "socks5://127.0.0.1:1080"
	if _, err := svc.Update(cfg); err != nil {
		t.Fatalf("expected socks5 proxy to be accepted, got %v", err)
	}
	for _, badProxy := range []string{"ftp://127.0.0.1:21", "not-a-url", "http://"} {
		cfg.HTTPProxy = badProxy
		if _, err := svc.Update(cfg); err == nil {
			t.Errorf("expected invalid proxy %q to be rejected", badProxy)
		}
	}
}
