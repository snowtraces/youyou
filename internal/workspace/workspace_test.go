package workspace

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func canonical(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Clean(resolved)
}

func TestDefaultRootUsesHomeDotYouyouWorkspace(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("YOUYOU_WORKSPACE", "")
	root, err := DefaultRoot()
	if err != nil {
		t.Fatal(err)
	}
	if root != filepath.Join(home, ".youyou", "workspace") {
		t.Fatalf("DefaultRoot() = %q, want ~/.youyou/workspace under %q", root, home)
	}
	override := filepath.Join(t.TempDir(), "custom-root")
	t.Setenv("YOUYOU_WORKSPACE", override)
	root, err = DefaultRoot()
	if err != nil || root != override {
		t.Fatalf("DefaultRoot() with override = %q err=%v, want %q", root, err, override)
	}
}

func TestDefaultWorkspaceIsRootSlashOwnerID(t *testing.T) {
	root := filepath.Join(t.TempDir(), "workspaces")
	manager, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(manager.Root(), "conv_abc123")
	got, err := manager.Default("conv_abc123")
	if err != nil || got != want {
		t.Fatalf("Default = %q err=%v, want %q", got, err, want)
	}
	created, err := manager.EnsureDefault("conv_abc123")
	if err != nil {
		t.Fatal(err)
	}
	if created != canonical(t, want) {
		t.Fatalf("EnsureDefault = %q, want %q", created, want)
	}
	if info, err := os.Stat(created); err != nil || !info.IsDir() {
		t.Fatalf("default workspace not created: %v", err)
	}
	for _, invalid := range []string{"", ".", "..", "../escape", `a\b`, "a/b", "CON", "nul.txt"} {
		if _, err := manager.Default(invalid); err == nil {
			t.Fatalf("unsafe owner id %q accepted", invalid)
		}
	}
}

func TestValidateSelectionAcceptsIndependentFoldersAndRejectsManagedRoot(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "app", "workspaces")
	manager, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(base, "project")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := manager.ValidateSelection(project)
	if err != nil {
		t.Fatal(err)
	}
	if got != canonical(t, project) {
		t.Fatalf("selected = %q, want %q", got, canonical(t, project))
	}

	inside := filepath.Join(manager.Root(), "conv_other")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(base, "not-a-folder.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{
		"", "relative", filepath.Join(base, "missing"),
		file, manager.Root(), inside, base, filepath.Dir(manager.Root()),
	} {
		if _, err := manager.ValidateSelection(invalid); err == nil {
			t.Fatalf("invalid workspace selection %q was accepted", invalid)
		}
	}
}

func TestValidateBoundRecreatesManagedFoldersAndRejectsInvalidBindings(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "workspaces")
	manager, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	managed := filepath.Join(manager.Root(), "conv_default")
	got, err := manager.ValidateBound(managed)
	if err != nil {
		t.Fatal(err)
	}
	if got != canonical(t, managed) {
		t.Fatalf("managed bound workspace = %q, want %q", got, canonical(t, managed))
	}
	if info, err := os.Stat(managed); err != nil || !info.IsDir() {
		t.Fatalf("managed default folder was not recreated: %v", err)
	}
	nested := filepath.Join(managed, "nested")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"", "relative", manager.Root(), nested, filepath.Join(base, "missing")} {
		if _, err := manager.ValidateBound(invalid); err == nil {
			t.Fatalf("invalid bound workspace %q was accepted", invalid)
		}
	}
	external := filepath.Join(base, "project")
	if err := os.MkdirAll(external, 0o755); err != nil {
		t.Fatal(err)
	}
	external = canonical(t, external)
	if got, err := manager.ValidateBound(external); err != nil || got != canonical(t, external) {
		t.Fatalf("external bound workspace = %q err=%v", got, err)
	}
}

func TestValidateBoundRejectsRetargetedSymlink(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "workspaces")
	manager, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	safe := filepath.Join(base, "safe-project")
	if err := os.MkdirAll(safe, 0o755); err != nil {
		t.Fatal(err)
	}
	stored, err := manager.ValidateSelection(safe)
	if err != nil {
		t.Fatal(err)
	}
	previous := safe + "-previous"
	if err := os.Rename(safe, previous); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(base, "other-project")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, safe); err != nil {
		if runtime.GOOS != "windows" {
			t.Skipf("directory symlink is unavailable in this environment: %v", err)
		}
		// Directory symlinks need Developer Mode/admin on Windows, while NTFS
		// junctions can be created by ordinary users and are resolved the same
		// way by filepath.EvalSymlinks.
		output, junctionErr := exec.Command("cmd.exe", "/C", "mklink", "/J", safe, other).CombinedOutput()
		if junctionErr != nil {
			t.Skipf("directory symlink/junction is unavailable in this environment: %v (%s)", junctionErr, string(output))
		}
	}
	t.Cleanup(func() { _ = os.Remove(safe) })
	if got, err := manager.ValidateBound(stored); err == nil {
		t.Fatalf("retargeted symlink binding was accepted: stored=%q other=%q got=%q", stored, other, got)
	}
}
