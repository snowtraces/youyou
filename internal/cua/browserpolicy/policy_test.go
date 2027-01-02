package browserpolicy

import (
	"context"
	"strings"
	"testing"

	"github.com/snowtraces/youyou/internal/cua/cdp"
	"github.com/snowtraces/youyou/internal/cua/policy"
	"github.com/snowtraces/youyou/pkg/types"
)

func TestEmergencyStopAndTaskIDRequired(t *testing.T) {
	desktop := policy.NewGate(policy.Hooks{})
	gate := NewGate(desktop, Hooks{})

	// Missing TaskID blocks write operations.
	dec := gate.Submit(context.Background(), Operation{
		Kind:   OpClick,
		Target: Target{Endpoint: "http://127.0.0.1:9222", IsLoopback: true, URL: "https://example.com"},
	})
	if dec.Action != policy.ActionDeny || dec.Rule != "browser.task_id.missing" {
		t.Fatalf("expected deny for missing task id, got %+v", dec)
	}

	// Emergency stop blocks writes immediately.
	desktop.SetEmergencyStop(true, "user halt")
	dec = gate.Submit(context.Background(), Operation{
		TaskID: "t1",
		Kind:   OpNavigate,
		Target: Target{URL: "https://example.com"},
	})
	if dec.Action != policy.ActionDeny || dec.Rule != "browser.estop.active" {
		t.Fatalf("expected deny under estop, got %+v", dec)
	}
}

func TestEvaluateFollowsConversationGrantAndFullMode(t *testing.T) {
	desktop := policy.NewGate(policy.Hooks{})
	gate := NewGate(desktop, Hooks{})
	target := Target{Endpoint: "http://127.0.0.1:9222", IsLoopback: true, URL: "https://example.com", TargetKind: cdp.TargetBrowser}

	// Before grant, benign expression requires L3 approval and high-risk upgrades to L4.
	evalDec := gate.Submit(context.Background(), Operation{TaskID: "conv-1", Kind: OpEvaluate, Target: target, Expression: "document.title"})
	if evalDec.Action != policy.ActionRequireApproval || evalDec.Risk != types.RiskL3 {
		t.Fatalf("expected L3 approval for ungranted evaluate, got %+v", evalDec)
	}
	hrDec := gate.Submit(context.Background(), Operation{TaskID: "conv-1", Kind: OpEvaluate, Target: target, Expression: "document.cookie"})
	if hrDec.Action != policy.ActionRequireApproval || hrDec.Risk != types.RiskL4 {
		t.Fatalf("expected L4 approval for ungranted cookie expression, got %+v", hrDec)
	}

	// After conversation grant, ordinary clicks and evaluate are allowed within that conversation.
	gate.GrantTarget("conv-1", target)
	clickDec := gate.Submit(context.Background(), Operation{TaskID: "conv-1", Kind: OpClick, Target: target})
	if clickDec.Action != policy.ActionAllow {
		t.Fatalf("expected click allow via conversation grant, got %+v", clickDec)
	}
	evalAfter := gate.Submit(context.Background(), Operation{TaskID: "conv-1", Kind: OpEvaluate, Target: target, Expression: "document.title"})
	if evalAfter.Action != policy.ActionAllow {
		t.Fatalf("expected evaluate allow via conversation grant, got %+v", evalAfter)
	}

	// Another conversation still needs its own approval.
	otherConv := gate.Submit(context.Background(), Operation{TaskID: "conv-2", Kind: OpEvaluate, Target: target, Expression: "document.title"})
	if otherConv.Action != policy.ActionRequireApproval {
		t.Fatalf("expected approval required for different conversation, got %+v", otherConv)
	}

	// Full CUA permission mode skips evaluate approval across conversations.
	desktop.SetMode(types.CUAPermissionFull)
	fullDec := gate.Submit(context.Background(), Operation{TaskID: "conv-2", Kind: OpEvaluate, Target: target, Expression: "document.title"})
	if fullDec.Action != policy.ActionAllow || fullDec.Rule != "browser.mode.full" {
		t.Fatalf("expected evaluate allow in CUA full mode, got %+v", fullDec)
	}
}

func TestSensitiveAndRemoteAndDailyProfile(t *testing.T) {
	var lastAudit AuditEvent
	gate := NewGate(nil, Hooks{
		OnSubmit: func(ev AuditEvent) { lastAudit = ev },
	})

	// Password input is hard-denied and redacted.
	dec := gate.Submit(context.Background(), Operation{
		TaskID: "t1",
		Kind:   OpTypeText,
		Target: Target{URL: "https://login.example.com", IsPassword: true},
		Text:   "super-secret",
	})
	if dec.Action != policy.ActionDeny || dec.Rule != "browser.sensitive.password" {
		t.Fatalf("expected password deny, got %+v", dec)
	}
	if strings.Contains(lastAudit.TextSummary, "super-secret") {
		t.Fatalf("audit leaked password text: %+v", lastAudit)
	}

	// Credential manager page is hard-denied.
	dec = gate.Submit(context.Background(), Operation{
		TaskID: "t1",
		Kind:   OpSnapshot,
		Target: Target{URL: "chrome://settings/passwords"},
	})
	if dec.Action != policy.ActionDeny || dec.Rule != "browser.sensitive.page" {
		t.Fatalf("expected sensitive page deny, got %+v", dec)
	}

	// Remote endpoint is NOT blocked; prompts approval with remote note.
	dec = gate.Submit(context.Background(), Operation{
		TaskID: "t1",
		Kind:   OpClick,
		Target: Target{Endpoint: "http://192.168.1.100:9222", IsLoopback: false, URL: "https://example.com"},
	})
	if dec.Action != policy.ActionRequireApproval || !strings.Contains(dec.Reason, "远程") {
		t.Fatalf("expected remote approval prompt, got %+v", dec)
	}

	// Daily profile attach requires L3 approval until granted.
	dp := Target{Endpoint: "http://127.0.0.1:9222", IsLoopback: true, DailyProf: true}
	dec = gate.Submit(context.Background(), Operation{TaskID: "t1", Kind: OpLaunch, Target: dp})
	if dec.Action != policy.ActionRequireApproval || dec.Risk != types.RiskL3 {
		t.Fatalf("expected L3 daily profile approval, got %+v", dec)
	}
	gate.GrantTarget("t1", dp)
	dec = gate.Submit(context.Background(), Operation{TaskID: "t1", Kind: OpLaunch, Target: dp})
	if dec.Action != policy.ActionAllow {
		t.Fatalf("expected allow after daily profile grant, got %+v", dec)
	}
	if removed := gate.RevokeTask("t1"); removed != 1 {
		t.Fatalf("expected 1 revoked grant, got %d", removed)
	}
}
