package policy

import (
	"context"
	"strings"
	"testing"

	"github.com/snowtraces/youyou/pkg/types"
)

func TestGrantLifecycleAndTaskIsolation(t *testing.T) {
	gate := NewGate(Hooks{})
	notepad := Target{
		ProcessName: "Notepad.exe",
		ProcessPath: `C:\Windows\System32\notepad.exe`,
		WindowTitle: "无标题 - 记事本",
		HWND:        1001,
	}

	// First write requires one-time approval.
	d := gate.Submit(context.Background(), Operation{
		TaskID: "task-1",
		Kind:   OpClick,
		Target: notepad,
	})
	if d.Action != ActionRequireApproval || d.Risk != types.RiskL2 || d.Rule != "cua.grant.required" {
		t.Fatalf("first write decision = %+v, want approve/L2/cua.grant.required", d)
	}

	// Grant app for task-1.
	grant, err := gate.GrantApp("task-1", notepad)
	if err != nil {
		t.Fatalf("GrantApp failed: %v", err)
	}
	if grant.Scope == "" {
		t.Fatal("grant scope should not be empty")
	}

	// Same task and app (even another window title/HWND) is allowed.
	otherWindow := Target{
		ProcessName: "notepad.exe",
		ProcessPath: `c:\windows\system32\notepad.exe`,
		WindowTitle: "保存对话框",
		HWND:        1002,
	}
	d = gate.Prepare(context.Background(), Operation{
		TaskID: "task-1",
		Kind:   OpUIAInvoke,
		Target: otherWindow,
	})
	if d.Action != ActionAllow || d.Rule != "cua.grant.hit" {
		t.Fatalf("granted app decision = %+v, want allow/cua.grant.hit", d)
	}

	// Different task must NOT reuse task-1 grant.
	d = gate.Submit(context.Background(), Operation{
		TaskID: "task-2",
		Kind:   OpClick,
		Target: notepad,
	})
	if d.Action != ActionRequireApproval {
		t.Fatalf("different task reused grant: %+v", d)
	}

	// Different process must NOT reuse notepad grant.
	d = gate.Submit(context.Background(), Operation{
		TaskID: "task-1",
		Kind:   OpClick,
		Target: Target{ProcessName: "calc.exe", ProcessPath: `C:\Windows\System32\calc.exe`},
	})
	if d.Action != ActionRequireApproval {
		t.Fatalf("different process reused grant: %+v", d)
	}

	// RevokeTask clears authorization immediately.
	if removed := gate.RevokeTask("task-1"); removed != 1 {
		t.Fatalf("RevokeTask removed = %d, want 1", removed)
	}
	d = gate.Submit(context.Background(), Operation{
		TaskID: "task-1",
		Kind:   OpClick,
		Target: notepad,
	})
	if d.Action != ActionRequireApproval {
		t.Fatalf("after revoke decision = %+v, want approve", d)
	}
}

func TestSensitiveTargetsAlwaysBlockedEvenWhenGranted(t *testing.T) {
	gate := NewGate(Hooks{})
	app := Target{ProcessName: "notepad.exe", ProcessPath: `C:\Windows\System32\notepad.exe`}
	if _, err := gate.GrantApp("task-1", app); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		op   Operation
		rule string
	}{
		{
			name: "password field",
			op: Operation{
				TaskID: "task-1",
				Kind:   OpTypeText,
				Target: Target{ProcessName: "notepad.exe", ProcessPath: app.ProcessPath, IsPassword: true},
				Text:   "super-secret-password",
			},
			rule: "cua.deny.password_field",
		},
		{
			name: "elevated window",
			op: Operation{
				TaskID: "task-1",
				Kind:   OpClick,
				Target: Target{ProcessName: "notepad.exe", ProcessPath: app.ProcessPath, IsElevated: true},
			},
			rule: "cua.deny.elevated_window",
		},
		{
			name: "secure desktop",
			op: Operation{
				TaskID: "task-1",
				Kind:   OpScreenshot,
				Target: Target{ProcessName: "explorer.exe", IsSecureDesk: true},
			},
			rule: "cua.deny.secure_desk",
		},
		{
			name: "password manager process",
			op: Operation{
				TaskID: "task-1",
				Kind:   OpScreenshot,
				Target: Target{ProcessName: "KeePassXC.exe", WindowTitle: "Vault"},
			},
			rule: "cua.deny.sensitive_process",
		},
		{
			name: "windows security title",
			op: Operation{
				TaskID: "task-1",
				Kind:   OpInspectTree,
				Target: Target{ProcessName: "ApplicationFrameHost.exe", WindowTitle: "Windows 安全中心"},
			},
			rule: "cua.deny.sensitive_window",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := gate.Submit(context.Background(), tc.op)
			if d.Action != ActionDeny || d.Rule != tc.rule {
				t.Fatalf("got %+v, want deny/%s", d, tc.rule)
			}
		})
	}
}

func TestKeyComboClassification(t *testing.T) {
	gate := NewGate(Hooks{})
	app := Target{ProcessName: "notepad.exe", ProcessPath: `C:\Windows\System32\notepad.exe`}
	if _, err := gate.GrantApp("task-1", app); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		keys   []string
		action Action
		risk   types.RiskLevel
	}{
		{[]string{"ctrl", "c"}, ActionAllow, types.RiskL2},
		{[]string{"Control", "Alt", "Del"}, ActionDeny, types.RiskL4},
		{[]string{"Win", "L"}, ActionDeny, types.RiskL4},
		{[]string{"Win", "R"}, ActionRequireApproval, types.RiskL4},
		{[]string{"Alt", "F4"}, ActionRequireApproval, types.RiskL4},
	}

	for _, tc := range cases {
		d := gate.Submit(context.Background(), Operation{
			TaskID: "task-1",
			Kind:   OpKeyCombo,
			Target: app,
			Keys:   tc.keys,
		})
		if d.Action != tc.action || d.Risk != tc.risk {
			t.Fatalf("keys=%v got %+v, want %s/%s", tc.keys, d, tc.action, tc.risk)
		}
	}
}

func TestEmergencyStopAndAuditRedaction(t *testing.T) {
	var events []AuditEvent
	gate := NewGate(Hooks{
		OnSubmit:  func(e AuditEvent) { events = append(events, e) },
		OnPrepare: func(e AuditEvent) { events = append(events, e) },
	})
	app := Target{ProcessName: "notepad.exe", ProcessPath: `C:\Windows\System32\notepad.exe`}
	if _, err := gate.GrantApp("task-1", app); err != nil {
		t.Fatal(err)
	}

	// Normal write triggers submit & prepare hooks with redacted text.
	op := Operation{TaskID: "task-1", Kind: OpTypeText, Target: app, Text: "MySecret123!"}
	if d := gate.Submit(context.Background(), op); d.Action != ActionAllow {
		t.Fatalf("expected allow, got %+v", d)
	}
	if d := gate.Prepare(context.Background(), op); d.Action != ActionAllow {
		t.Fatalf("expected allow on prepare, got %+v", d)
	}
	if len(events) != 2 || events[0].Phase != "submit" || events[1].Phase != "prepare" {
		t.Fatalf("unexpected audit events: %+v", events)
	}
	for _, ev := range events {
		if strings.Contains(ev.TextSummary, "MySecret123!") {
			t.Fatalf("audit summary leaked plaintext: %q", ev.TextSummary)
		}
		if ev.TextLength != len([]rune("MySecret123!")) {
			t.Fatalf("unexpected text length: %d", ev.TextLength)
		}
	}

	// Emergency stop blocks writes immediately, allows read-only window listing.
	gate.SetEmergencyStop(true, "用户点击急停")
	if d := gate.Prepare(context.Background(), op); d.Action != ActionDeny || d.Rule != "cua.estop.active" {
		t.Fatalf("estop did not block write: %+v", d)
	}
	if d := gate.Submit(context.Background(), Operation{TaskID: "task-1", Kind: OpListWindows}); d.Action != ActionAllow {
		t.Fatalf("estop should still allow list_windows: %+v", d)
	}

	// Clearing emergency stop resumes normal flow.
	gate.SetEmergencyStop(false, "")
	if d := gate.Prepare(context.Background(), op); d.Action != ActionAllow {
		t.Fatalf("clearing estop should allow granted write: %+v", d)
	}
}

func TestMissingTaskIDDeniedForWrite(t *testing.T) {
	gate := NewGate(Hooks{})
	d := gate.Submit(context.Background(), Operation{
		Kind:   OpClick,
		Target: Target{ProcessName: "notepad.exe"},
	})
	if d.Action != ActionDeny || d.Rule != "cua.task_id.missing" {
		t.Fatalf("expected deny for missing task id, got %+v", d)
	}

	ctx := WithTaskID(context.Background(), "ctx-task-1")
	d = gate.Submit(ctx, Operation{
		Kind:   OpClick,
		Target: Target{ProcessName: "notepad.exe"},
	})
	if d.Action != ActionRequireApproval {
		t.Fatalf("expected task id from context to resolve approval, got %+v", d)
	}
}
