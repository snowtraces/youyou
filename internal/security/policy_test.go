package security

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/snowtraces/youyou/pkg/types"
)

func testService(t *testing.T) (*Service, string) {
	t.Helper()
	root := t.TempDir()
	s, err := NewService(Policy{Workspace: root, AllowedDirectories: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	return s, root
}

func TestScopedWorkspaceResolvesRelativePathsAndDeniesOtherRoots(t *testing.T) {
	s, root := testService(t)
	scopedRaw := t.TempDir()
	scoped, err := filepath.EvalSymlinks(scopedRaw)
	if err != nil {
		t.Fatal(err)
	}
	scoped = filepath.Clean(scoped)
	if err := os.WriteFile(filepath.Join(scoped, "note.txt"), []byte("scoped"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := WithWorkspace(context.Background(), scoped)
	raw, err := json.Marshal(map[string]any{"path": "note.txt"})
	if err != nil {
		t.Fatal(err)
	}
	decision := s.EvaluateFor(ctx, EvaluationInput{Tool: "filesystem.read", BaseRisk: types.RiskL0, Input: raw})
	if decision.Action != ActionAllow || decision.ResolvedPath != filepath.Join(scoped, "note.txt") {
		t.Fatalf("scoped relative read = %+v", decision)
	}
	resolved, err := s.ResolveAllowedPathFor(ctx, "", true)
	if err != nil || resolved != scoped {
		t.Fatalf("scoped empty path = %q err=%v, want %q", resolved, err, scoped)
	}
	outside := t.TempDir()
	outsidePath := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(outsidePath, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	rawOutside, _ := json.Marshal(map[string]any{"path": outsidePath})
	if d := s.EvaluateFor(ctx, EvaluationInput{Tool: "filesystem.read", BaseRisk: types.RiskL0, Input: rawOutside}); d.Action != ActionDeny {
		t.Fatalf("unrelated root read should be denied, got %+v", d)
	}
	if _, err := s.ResolveAllowedPathFor(ctx, outsidePath, true); err == nil {
		t.Fatal("scoped path resolution allowed an unrelated root")
	}
	if s.Workspace() != canonicalForExisting(root) {
		t.Fatalf("scoped evaluation mutated global workspace: %q, want %q", s.Workspace(), canonicalForExisting(root))
	}
}

func TestScopedWorkspaceDoesNotInheritGlobalWorkspaceRoot(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "workspaces")
	first := filepath.Join(root, "conv_first")
	second := filepath.Join(root, "conv_second")
	for _, dir := range []string{first, second} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(first, "secret.txt"), []byte("first secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(second, "note.txt"), []byte("second note"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := NewService(Policy{Workspace: root})
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Policy().AllowedDirectories) != 0 {
		t.Fatalf("fallback workspace was copied into allowed directories: %+v", s.Policy().AllowedDirectories)
	}
	ctx := WithWorkspace(context.Background(), second)

	rawOwn, _ := json.Marshal(map[string]any{"path": "note.txt"})
	if d := s.EvaluateFor(ctx, EvaluationInput{Tool: "filesystem.read", BaseRisk: types.RiskL0, Input: rawOwn}); d.Action != ActionAllow {
		t.Fatalf("own workspace relative read = %+v", d)
	}
	rawSibling, _ := json.Marshal(map[string]any{"path": filepath.Join(first, "secret.txt")})
	if d := s.EvaluateFor(ctx, EvaluationInput{Tool: "filesystem.read", BaseRisk: types.RiskL0, Input: rawSibling}); d.Action != ActionDeny {
		t.Fatalf("sibling conversation file must be denied, got %+v", d)
	}
	if _, err := s.ResolveAllowedPathFor(ctx, filepath.Join(first, "secret.txt"), true); err == nil {
		t.Fatal("scoped path resolution allowed a sibling conversation under the global root")
	}
	// Unscoped callers still use the fallback workspace root.
	if d := s.Evaluate(EvaluationInput{Tool: "filesystem.read", BaseRisk: types.RiskL0, Input: rawSibling}); d.Action != ActionAllow {
		t.Fatalf("unscoped fallback read = %+v", d)
	}
}

func evaluateJSON(t *testing.T, s *Service, tool string, base types.RiskLevel, input any) Decision {
	t.Helper()
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	return s.Evaluate(EvaluationInput{Tool: tool, BaseRisk: base, Input: raw})
}

func TestPathPolicyAllowsOnlyConfiguredRoots(t *testing.T) {
	s, root := testService(t)
	inside := filepath.Join(root, "notes.txt")
	if err := os.WriteFile(inside, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if d := evaluateJSON(t, s, "filesystem.read", types.RiskL0, map[string]any{"path": inside}); d.Action != ActionAllow {
		t.Fatalf("inside read = %+v", d)
	}
	if d := evaluateJSON(t, s, "filesystem.read", types.RiskL0, map[string]any{"path": filepath.Join("..", "outside.txt")}); d.Action != ActionDeny {
		t.Fatalf("traversal read = %+v", d)
	}
	outside := filepath.Join(filepath.Dir(root), "outside.txt")
	if d := evaluateJSON(t, s, "filesystem.read", types.RiskL0, map[string]any{"path": outside}); d.Action != ActionDeny {
		t.Fatalf("outside read = %+v", d)
	}
	nestedNew := filepath.Join(root, "new", "file.txt")
	if d := evaluateJSON(t, s, "filesystem.write", types.RiskL2, map[string]any{"path": nestedNew}); d.Action != ActionRequireApproval || d.ResolvedPath == "" {
		t.Fatalf("nested new write = %+v", d)
	}
}

func TestRiskLevelsDriveApproval(t *testing.T) {
	s, root := testService(t)
	read := evaluateJSON(t, s, "filesystem.list", types.RiskL0, map[string]any{"path": root})
	if read.Action != ActionAllow {
		t.Fatalf("L0 should be allowed, got %+v", read)
	}
	write := evaluateJSON(t, s, "filesystem.write", types.RiskL2, map[string]any{"path": filepath.Join(root, "a.txt")})
	if write.Action != ActionRequireApproval {
		t.Fatalf("L2 default should require approval, got %+v", write)
	}
	_ = s.UpdatePolicy(Policy{Workspace: root, AllowedDirectories: []string{root}, AutoApproveL2: true})
	write = evaluateJSON(t, s, "filesystem.write", types.RiskL2, map[string]any{"path": filepath.Join(root, "a.txt")})
	if write.Action != ActionAllow {
		t.Fatalf("L2 with policy override should be allowed, got %+v", write)
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	deleteDecision := evaluateJSON(t, s, "filesystem.delete", types.RiskL3, map[string]any{"path": filepath.Join(root, "a.txt")})
	if deleteDecision.Action != ActionRequireApproval || deleteDecision.Risk != types.RiskL3 {
		t.Fatalf("L3 should always require approval, got %+v", deleteDecision)
	}
	l4 := evaluateJSON(t, s, "external.send", types.RiskL4, map[string]any{})
	if l4.Action != ActionRequireApproval {
		t.Fatalf("L4 should require approval, got %+v", l4)
	}
}

func TestCommandClassificationElevatesRiskAndDeniesCatastrophicCommands(t *testing.T) {
	s, root := testService(t)
	if err := s.UpdatePolicy(Policy{Workspace: root, AllowedDirectories: []string{root}, AutoApproveL2: true}); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		command string
		action  Action
		risk    types.RiskLevel
	}{
		{"Get-ChildItem", ActionAllow, types.RiskL2},
		{"Remove-Item .\\build -Recurse", ActionRequireApproval, types.RiskL3},
		{"git push origin main", ActionRequireApproval, types.RiskL4},
		{"npm publish", ActionRequireApproval, types.RiskL4},
		{"format C:", ActionDeny, types.RiskL4},
		{"shutdown /s /t 0", ActionDeny, types.RiskL4},
	}
	for _, tc := range cases {
		d := evaluateJSON(t, s, "powershell.run", types.RiskL2, map[string]any{"command": tc.command, "working_dir": root})
		if d.Action != tc.action || d.Risk != tc.risk {
			t.Errorf("command %q: got action=%s risk=%s (%s), want action=%s risk=%s", tc.command, d.Action, d.Risk, d.Reason, tc.action, tc.risk)
		}
	}
}

func TestSensitiveDirectoryIsDeniedEvenWhenRootIsBroad(t *testing.T) {
	// Simulate a broad configured root without needing a real sensitive file.
	if !isSensitivePath(`C:\Windows\System32\config\SAM`) {
		t.Fatal("SAM must be considered sensitive")
	}
	if !isSensitivePath(filepath.Join(os.Getenv("USERPROFILE"), ".ssh", "id_rsa")) {
		t.Fatal("SSH key path must be considered sensitive")
	}
}

func TestAutoApprovedShellStillBlocksCredentialsAndElevatesSystemChanges(t *testing.T) {
	s, root := testService(t)
	if err := s.UpdatePolicy(Policy{Workspace: root, AllowedDirectories: []string{root}, AutoApproveL2: true}); err != nil {
		t.Fatal(err)
	}
	credentialRead := evaluateJSON(t, s, "powershell.run", types.RiskL2, map[string]any{
		"command": `Get-Content "$env:USERPROFILE\.ssh\id_rsa"`, "working_dir": root,
	})
	if credentialRead.Action != ActionDeny {
		t.Fatalf("credential path must be denied even with AutoApproveL2: %+v", credentialRead)
	}
	for _, command := range []string{
		`Register-ScheduledTask -TaskName YOUYOU -Action $a -Trigger $t`,
		`reg add HKCU\Software\Demo /v x /d y /f`,
		`Set-Service -Name Spooler -StartupType Disabled`,
	} {
		d := evaluateJSON(t, s, "powershell.run", types.RiskL2, map[string]any{"command": command, "working_dir": root})
		if d.Action != ActionRequireApproval || d.Risk != types.RiskL3 {
			t.Errorf("system change %q: got %+v, want L3 approval", command, d)
		}
	}
	ordinary := evaluateJSON(t, s, "powershell.run", types.RiskL2, map[string]any{"command": `Get-ChildItem | Select-Object Name`, "working_dir": root})
	if ordinary.Action != ActionAllow {
		t.Fatalf("ordinary L2 command should be allowed when AutoApproveL2=true: %+v", ordinary)
	}
}

func TestMissingFileInsideWorkspaceUsesPathNotFoundRule(t *testing.T) {
	s, root := testService(t)
	missingInside := evaluateJSON(t, s, "filesystem.read", types.RiskL0, map[string]any{"path": "does-not-exist.html"})
	if missingInside.Action != ActionDeny || missingInside.Rule != "path.not_found" {
		t.Fatalf("missing file inside workspace should use path.not_found, got %+v", missingInside)
	}
	missingOutside := evaluateJSON(t, s, "filesystem.read", types.RiskL0, map[string]any{"path": filepath.Join(filepath.Dir(root), "outside-missing.html")})
	if missingOutside.Action != ActionDeny || missingOutside.Rule != "path.scope" {
		t.Fatalf("missing file outside workspace must still use path.scope, got %+v", missingOutside)
	}
}
