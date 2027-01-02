package api

import (
	"testing"

	cuapolicy "github.com/snowtraces/youyou/internal/cua/policy"
)

func TestCUAStatusGrantEmergencyStopAndRevoke(t *testing.T) {
	svc, _, _ := newAPIHarness(t)

	status, err := svc.GetCUAStatus()
	if err != nil {
		t.Fatalf("GetCUAStatus failed: %v", err)
	}
	if status.Enabled {
		t.Fatal("Computer Use tools must be disabled by default")
	}
	if status.EmergencyStop.Active {
		t.Fatal("emergency stop should be inactive by default")
	}

	grant, err := svc.GrantCUAApp("task-api-1", cuapolicy.Target{
		ProcessName: "notepad.exe",
		ProcessPath: `C:\Windows\System32\notepad.exe`,
		WindowTitle: "Untitled",
	})
	if err != nil {
		t.Fatalf("GrantCUAApp failed: %v", err)
	}
	if grant.Scope == "" {
		t.Fatal("expected non-empty grant scope")
	}

	estop, err := svc.SetCUAEmergencyStop(true, "测试急停")
	if err != nil || !estop.Active {
		t.Fatalf("SetCUAEmergencyStop failed: %+v err=%v", estop, err)
	}

	status, err = svc.GetCUAStatus()
	if err != nil {
		t.Fatal(err)
	}
	if !status.EmergencyStop.Active || len(status.Grants) != 1 {
		t.Fatalf("unexpected CUA status: %+v", status)
	}

	ok, err := svc.RevokeCUAGrant("task-api-1", grant.Scope)
	if err != nil || !ok {
		t.Fatalf("RevokeCUAGrant failed: ok=%v err=%v", ok, err)
	}

	status, err = svc.GetCUAStatus()
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Grants) != 0 {
		t.Fatalf("expected 0 grants after revoke, got %d", len(status.Grants))
	}
}
