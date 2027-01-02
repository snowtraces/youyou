package task

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	event "github.com/snowtraces/youyou/internal/bus"
	"github.com/snowtraces/youyou/internal/security"
	"github.com/snowtraces/youyou/internal/storage"
	"github.com/snowtraces/youyou/internal/tool"
	"github.com/snowtraces/youyou/internal/workspace"
	"github.com/snowtraces/youyou/pkg/types"
)

type fakePlanner struct {
	mu                sync.Mutex
	outcomes          []*PlanOutcome
	repairOutcomes    []*PlanOutcome
	repairCalls       int
	repairRequests    []FailureAnalysisRequest
	reconcileOutcomes []*FailureReconcileOutcome
	reconcileCalls    int
	reconcileRequests []FailureReconcileRequest
	repairErr         error
	reconcileErr      error
	planErr           error
	final             string
	finalizeRequests  []FinalizeRequest
}

func (p *fakePlanner) Plan(_ context.Context, _ PlanRequest) (*PlanOutcome, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.planErr != nil {
		return nil, p.planErr
	}
	if len(p.outcomes) == 0 {
		return &PlanOutcome{Plan: &types.Plan{Goal: "empty", Steps: nil}, DirectResponse: "ok"}, nil
	}
	out := p.outcomes[0]
	if len(p.outcomes) > 1 {
		p.outcomes = p.outcomes[1:]
	}
	return out, nil
}

func (p *fakePlanner) Finalize(_ context.Context, req FinalizeRequest) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.finalizeRequests = append(p.finalizeRequests, req)
	return p.final, nil
}

func (p *fakePlanner) Repair(_ context.Context, req FailureAnalysisRequest) (*PlanOutcome, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.repairCalls++
	p.repairRequests = append(p.repairRequests, req)
	if p.repairErr != nil {
		return nil, p.repairErr
	}
	if len(p.repairOutcomes) == 0 {
		return nil, errors.New("no repair plan configured")
	}
	out := p.repairOutcomes[0]
	p.repairOutcomes = p.repairOutcomes[1:]
	return out, nil
}

func (p *fakePlanner) Reconcile(_ context.Context, req FailureReconcileRequest) (*FailureReconcileOutcome, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reconcileCalls++
	p.reconcileRequests = append(p.reconcileRequests, req)
	if p.reconcileErr != nil {
		return nil, p.reconcileErr
	}
	if len(p.reconcileOutcomes) == 0 {
		return &FailureReconcileOutcome{KeepRemaining: true, Reason: "existing steps remain valid"}, nil
	}
	out := p.reconcileOutcomes[0]
	p.reconcileOutcomes = p.reconcileOutcomes[1:]
	return out, nil
}

type funcTool struct {
	name        string
	risk        types.RiskLevel
	idempotent  bool
	inputSchema map[string]any
	run         func(ctx context.Context, in map[string]any) (*types.ToolResult, error)
}

func (f *funcTool) Name() string        { return f.name }
func (f *funcTool) Description() string { return "test tool " + f.name }
func (f *funcTool) InputSchema() map[string]any {
	if f.inputSchema != nil {
		return f.inputSchema
	}
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"text": map[string]any{"type": "string"},
			"n":    map[string]any{"type": "integer"},
		},
		"additionalProperties": false,
	}
}
func (f *funcTool) OutputSchema() map[string]any { return map[string]any{"type": "object"} }
func (f *funcTool) RiskLevel() types.RiskLevel   { return f.risk }
func (f *funcTool) Timeout() time.Duration       { return 5 * time.Second }
func (f *funcTool) Idempotent() bool             { return f.idempotent }
func (f *funcTool) Execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	var in map[string]any
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	return f.run(ctx, in)
}

type harness struct {
	t       *testing.T
	store   *storage.Store
	engine  *Engine
	planner *fakePlanner
	root    string
	sec     *security.Service
	reg     *tool.Registry
}

func newHarness(t *testing.T, autoApproveL2 bool, tools ...tool.Tool) *harness {
	t.Helper()
	root := t.TempDir()
	workspaces, err := workspace.New(filepath.Join(root, "workspaces"))
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(filepath.Join(root, "youyou.db"))
	if err != nil {
		t.Fatal(err)
	}
	sec, err := security.NewService(security.Policy{Workspace: root, AutoApproveL2: autoApproveL2})
	if err != nil {
		t.Fatal(err)
	}
	reg := tool.NewRegistry()
	for _, tl := range tools {
		if err := reg.Register(tl); err != nil {
			t.Fatal(err)
		}
	}
	planner := &fakePlanner{final: "final summary"}
	cfg := DefaultConfig()
	cfg.MaxConcurrentTasks = 2
	cfg.RetryDelay = 15 * time.Millisecond
	cfg.PollInterval = 20 * time.Millisecond
	engine := NewEngine(store, reg, sec, event.NewBus(), planner, nil, cfg, workspaces)
	h := &harness{t: t, store: store, engine: engine, planner: planner, root: root, sec: sec, reg: reg}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = engine.Stop(ctx)
		_ = store.Close()
	})
	return h
}

func (h *harness) start() {
	h.t.Helper()
	if err := h.engine.Start(context.Background()); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) queuePlan(steps ...types.PlanStep) {
	h.t.Helper()
	h.planner.mu.Lock()
	defer h.planner.mu.Unlock()
	h.planner.outcomes = append(h.planner.outcomes, &PlanOutcome{Plan: &types.Plan{Goal: "test goal", Steps: steps}})
}

func (h *harness) create() *types.Task {
	h.t.Helper()
	task, err := h.engine.CreateTask(CreateTaskInput{Title: "test task", Description: "run test task", Source: "test"})
	if err != nil {
		h.t.Fatal(err)
	}
	return task
}

func (h *harness) waitStatus(taskID string, status types.TaskStatus, timeout time.Duration) *types.Task {
	h.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		task, err := h.store.GetTask(taskID)
		if err != nil {
			h.t.Fatal(err)
		}
		if task.Status == status {
			return task
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("task %s status = %s, want %s", taskID, task.Status, status)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func (h *harness) waitTerminal(taskID string) *types.Task {
	h.t.Helper()
	task, err := h.engine.WaitForTerminal(context.Background(), taskID, 4*time.Second)
	if err != nil {
		h.t.Fatal(err)
	}
	return task
}

func textStep(id, toolName, text string) types.PlanStep {
	return types.PlanStep{ID: id, Title: id, Type: "tool", Tool: toolName, Input: map[string]any{"text": text}}
}

func successEcho(output string) func(context.Context, map[string]any) (*types.ToolResult, error) {
	return func(_ context.Context, in map[string]any) (*types.ToolResult, error) {
		text, _ := in["text"].(string)
		if text == "" {
			text = output
		}
		return &types.ToolResult{Success: true, Output: text, Data: map[string]any{"echo": text}}, nil
	}
}

func TestStateMachineRejectsInvalidTransitions(t *testing.T) {
	if !CanTransition(types.TaskPending, types.TaskPlanning) ||
		!CanTransition(types.TaskRunning, types.TaskWaitingApproval) ||
		!CanTransition(types.TaskWaitingApproval, types.TaskRunning) {
		t.Fatal("expected valid transitions were rejected")
	}
	if CanTransition(types.TaskPending, types.TaskCompleted) ||
		CanTransition(types.TaskCompleted, types.TaskRunning) ||
		CanTransition(types.TaskFailed, types.TaskRetrying) {
		t.Fatal("invalid transitions were accepted")
	}
}

func TestMultiStepTaskPersistsPlanEventsAndCheckpoint(t *testing.T) {
	read := &funcTool{name: "fake.read", risk: types.RiskL0, idempotent: true, run: successEcho("")}
	write := &funcTool{name: "fake.write", risk: types.RiskL2, run: successEcho("")}
	h := newHarness(t, true, read, write)
	var stepMu sync.Mutex
	order := []string{}
	read.run = func(_ context.Context, in map[string]any) (*types.ToolResult, error) {
		stepMu.Lock()
		order = append(order, "read")
		stepMu.Unlock()
		return &types.ToolResult{Success: true, Output: "read-result", Data: map[string]any{"echo": in["text"]}}, nil
	}
	write.run = func(_ context.Context, in map[string]any) (*types.ToolResult, error) {
		stepMu.Lock()
		order = append(order, "write")
		stepMu.Unlock()
		return &types.ToolResult{Success: true, Output: "write-result", Data: map[string]any{"echo": in["text"]}}, nil
	}
	h.start()
	h.queuePlan(textStep("step-a", "fake.read", "one"), textStep("step-b", "fake.write", "two"))
	task := h.create()
	final := h.waitTerminal(task.ID)
	if final.Status != types.TaskCompleted {
		t.Fatalf("final status = %s, error=%s", final.Status, final.ErrorMessage)
	}
	if final.Result == nil || final.Result.Content != "final summary" {
		t.Fatalf("result = %+v", final.Result)
	}
	if final.Plan == nil || len(final.Plan.Steps) != 2 {
		t.Fatalf("plan not persisted: %+v", final.Plan)
	}
	if final.StartedAt == 0 || final.CompletedAt == 0 {
		t.Fatalf("timestamps not set: %+v", final)
	}
	if strings.Join(order, ",") != "read,write" {
		t.Fatalf("step order = %v", order)
	}
	detail, err := h.engine.GetTaskDetail(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Steps) != 2 || detail.Steps[0].Status != types.StepCompleted || detail.Steps[1].Status != types.StepCompleted {
		t.Fatalf("steps = %+v", detail.Steps)
	}
	if len(detail.Executions) != 2 || detail.Executions[0].Status != "succeeded" {
		t.Fatalf("executions = %+v", detail.Executions)
	}
	if len(detail.Events) == 0 {
		t.Fatal("events not persisted")
	}
	typesSeen := map[string]bool{}
	for _, ev := range detail.Events {
		typesSeen[ev.Type] = true
	}
	for _, want := range []string{"task.created", "task.started", "task.planned", "task.step.started", "tool.started", "tool.completed", "task.step.completed", "task.checkpoint", "task.completed"} {
		if !typesSeen[want] {
			t.Errorf("missing event type %s (seen: %v)", want, typesSeen)
		}
	}
	checkpoints, _ := h.store.ListCheckpoints(task.ID)
	if len(checkpoints) == 0 {
		t.Fatal("no checkpoint rows persisted")
	}
}

func TestTaskFailsBeforeToolExecutionWhenBoundWorkspaceIsMissing(t *testing.T) {
	var ran atomic.Int32
	tool := &funcTool{
		name: "fake.read", risk: types.RiskL0, idempotent: true,
		run: func(context.Context, map[string]any) (*types.ToolResult, error) {
			ran.Add(1)
			return successEcho("should not run")(context.Background(), map[string]any{})
		},
	}
	h := newHarness(t, true, tool)
	h.queuePlan(textStep("step-a", "fake.read", "x"))
	task := h.create()
	missing, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(missing); err != nil {
		t.Fatal(err)
	}
	if err := h.store.SetTaskWorkspace(task.ID, missing); err != nil {
		t.Fatal(err)
	}
	h.start()
	final := h.waitTerminal(task.ID)
	if final.Status != types.TaskFailed || !strings.Contains(final.ErrorMessage, "工作区不可用") {
		t.Fatalf("final = %+v, want workspace failure", final)
	}
	if ran.Load() != 0 {
		t.Fatalf("tool executed %d time(s) despite invalid workspace", ran.Load())
	}
}

func TestFailedStepCanBeAIRepairedWithoutRepeatingCompletedSteps(t *testing.T) {
	var firstCalls, repairCalls, oldTailCalls, newTailCalls atomic.Int32
	first := &funcTool{name: "fake.first", risk: types.RiskL0, idempotent: true, run: func(context.Context, map[string]any) (*types.ToolResult, error) {
		firstCalls.Add(1)
		return &types.ToolResult{Success: true, Output: "first complete"}, nil
	}}
	repairable := &funcTool{name: "fake.repair", risk: types.RiskL0, run: func(_ context.Context, in map[string]any) (*types.ToolResult, error) {
		repairCalls.Add(1)
		if in["text"] == "fixed" {
			return &types.ToolResult{Success: true, Output: "repaired"}, nil
		}
		return &types.ToolResult{Success: false, Error: "invalid input"}, nil
	}}
	tail := &funcTool{name: "fake.tail", risk: types.RiskL0, idempotent: true, run: func(_ context.Context, in map[string]any) (*types.ToolResult, error) {
		if in["text"] == "updated" {
			newTailCalls.Add(1)
			return &types.ToolResult{Success: true, Output: "updated tail"}, nil
		}
		oldTailCalls.Add(1)
		return &types.ToolResult{Success: true, Output: "old tail"}, nil
	}}
	h := newHarness(t, false, first, repairable, tail)
	h.queuePlan(textStep("first", first.Name(), "ok"), textStep("broken", repairable.Name(), "bad"), textStep("old-tail", tail.Name(), "old"))
	h.planner.repairOutcomes = []*PlanOutcome{{Plan: &types.Plan{Goal: "repaired goal", Steps: []types.PlanStep{textStep("replacement", repairable.Name(), "fixed")}}}}
	h.planner.reconcileOutcomes = []*FailureReconcileOutcome{{
		KeepRemaining: false,
		Reason:        "repair output changes the next input",
		Plan:          &types.Plan{Goal: "updated goal", Steps: []types.PlanStep{textStep("updated-tail", tail.Name(), "updated")}},
	}}
	h.start()
	task := h.create()
	final := h.waitTerminal(task.ID)
	if final.Status != types.TaskCompleted {
		t.Fatalf("task status=%s error=%q", final.Status, final.ErrorMessage)
	}
	if firstCalls.Load() != 1 || repairCalls.Load() != 2 || oldTailCalls.Load() != 0 || newTailCalls.Load() != 1 {
		t.Fatalf("first=%d repair=%d old-tail=%d updated-tail=%d", firstCalls.Load(), repairCalls.Load(), oldTailCalls.Load(), newTailCalls.Load())
	}
	detail, err := h.engine.GetTaskDetail(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Steps) != 3 || detail.Steps[0].Status != types.StepCompleted || detail.Steps[1].Status != types.StepCompleted || detail.Steps[1].Input["text"] != "fixed" || detail.Steps[2].Input["text"] != "updated" {
		t.Fatalf("repaired steps = %+v", detail.Steps)
	}
	if len(h.planner.repairRequests) != 1 || len(h.planner.repairRequests[0].CompletedSteps) != 1 {
		t.Fatalf("repair context did not include completed prefix: %+v", h.planner.repairRequests)
	}
	if len(h.planner.reconcileRequests) != 1 || len(h.planner.reconcileRequests[0].CompletedSteps) != 2 || len(h.planner.reconcileRequests[0].RemainingSteps) != 1 {
		t.Fatalf("reconcile context = %+v", h.planner.reconcileRequests)
	}
}

func TestMissingWorkspaceFileTriggersAIRepairInsteadOfDirectFail(t *testing.T) {
	var readCalls atomic.Int32
	readTool := &funcTool{
		name:       "filesystem.read",
		risk:       types.RiskL0,
		idempotent: true,
		inputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{"type": "string"},
			},
			"required":             []any{"path"},
			"additionalProperties": false,
		},
		run: func(_ context.Context, in map[string]any) (*types.ToolResult, error) {
			readCalls.Add(1)
			if in["path"] == "actual.html" {
				return &types.ToolResult{Success: true, Output: "<html>ok</html>"}, nil
			}
			return &types.ToolResult{Success: false, Error: "unexpected path"}, nil
		}}
	h := newHarness(t, false, readTool)
	h.queuePlan(types.PlanStep{ID: "read-wrong", Title: "读错路径", Type: "tool", Tool: "filesystem.read", Input: map[string]any{"path": "index.html"}})
	h.planner.repairOutcomes = []*PlanOutcome{{
		Plan: &types.Plan{Goal: "读取实际文件", Steps: []types.PlanStep{
			{ID: "read-right", Title: "读取真实文件", Type: "tool", Tool: "filesystem.read", Input: map[string]any{"path": "actual.html"}},
		}},
	}}
	h.planner.reconcileOutcomes = []*FailureReconcileOutcome{{KeepRemaining: true, Reason: "no remaining steps"}}
	task := h.create()
	if err := os.WriteFile(filepath.Join(task.Workspace, "actual.html"), []byte("<html>ok</html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.start()
	final := h.waitTerminal(task.ID)
	if final.Status != types.TaskCompleted {
		t.Fatalf("expected missing workspace file to be repaired and complete, got status=%s error=%q", final.Status, final.ErrorMessage)
	}
	if h.planner.repairCalls != 1 || readCalls.Load() != 1 {
		t.Fatalf("expected 1 repair call and 1 successful read, got repair=%d read=%d", h.planner.repairCalls, readCalls.Load())
	}
}

func TestAIRepairKeepsStillValidRemainingSteps(t *testing.T) {
	var oldTailCalls atomic.Int32
	failing := &funcTool{name: "fake.repair-then-keep", risk: types.RiskL0, run: func(_ context.Context, in map[string]any) (*types.ToolResult, error) {
		if in["text"] == "fixed" {
			return &types.ToolResult{Success: true, Output: "recovered"}, nil
		}
		return &types.ToolResult{Success: false, Error: "transient failure"}, nil
	}}
	tail := &funcTool{name: "fake.valid-tail", risk: types.RiskL0, idempotent: true, run: func(context.Context, map[string]any) (*types.ToolResult, error) {
		oldTailCalls.Add(1)
		return &types.ToolResult{Success: true, Output: "tail still valid"}, nil
	}}
	h := newHarness(t, false, failing, tail)
	h.queuePlan(textStep("failed", failing.Name(), "bad"), textStep("still-valid", tail.Name(), "keep"))
	h.planner.repairOutcomes = []*PlanOutcome{{Plan: &types.Plan{Goal: "fixed", Steps: []types.PlanStep{textStep("fix", failing.Name(), "fixed")}}}}
	h.start()
	task := h.create()
	final := h.waitTerminal(task.ID)
	if final.Status != types.TaskCompleted || oldTailCalls.Load() != 1 || h.planner.reconcileCalls != 1 {
		t.Fatalf("status=%s tail calls=%d reconcile calls=%d", final.Status, oldTailCalls.Load(), h.planner.reconcileCalls)
	}
}

func TestAIRepairStopsAtConfiguredRoundLimit(t *testing.T) {
	var calls atomic.Int32
	failing := &funcTool{name: "fake.always-fails", risk: types.RiskL0, run: func(context.Context, map[string]any) (*types.ToolResult, error) {
		calls.Add(1)
		return &types.ToolResult{Success: false, Error: "still failing"}, nil
	}}
	h := newHarness(t, false, failing)
	h.engine.cfg.MaxRetries = 0
	h.queuePlan(textStep("initial", failing.Name(), "bad"))
	h.planner.repairOutcomes = []*PlanOutcome{
		{Plan: &types.Plan{Goal: "repair 1", Steps: []types.PlanStep{textStep("repair-1", failing.Name(), "try-1")}}},
		{Plan: &types.Plan{Goal: "repair 2", Steps: []types.PlanStep{textStep("repair-2", failing.Name(), "try-2")}}},
		{Plan: &types.Plan{Goal: "repair 3", Steps: []types.PlanStep{textStep("repair-3", failing.Name(), "try-3")}}},
	}
	h.start()
	task := h.create()
	final := h.waitTerminal(task.ID)
	if final.Status != types.TaskFailed {
		t.Fatalf("task status = %s, want failed", final.Status)
	}
	if h.planner.repairCalls != h.engine.cfg.MaxAIRepairRounds {
		t.Fatalf("repair calls=%d, max=%d", h.planner.repairCalls, h.engine.cfg.MaxAIRepairRounds)
	}
	if calls.Load() != int32(h.engine.cfg.MaxAIRepairRounds+1) {
		t.Fatalf("tool calls=%d, want initial run plus bounded repairs", calls.Load())
	}
}

func TestL2ApprovalBlocksUntilApproved(t *testing.T) {
	var calls atomic.Int32
	write := &funcTool{name: "fake.write", risk: types.RiskL2, run: func(_ context.Context, _ map[string]any) (*types.ToolResult, error) {
		calls.Add(1)
		return &types.ToolResult{Success: true, Output: "written"}, nil
	}}
	h := newHarness(t, false, write)
	h.start()
	h.queuePlan(textStep("write-1", "fake.write", "content"))
	task := h.create()
	waiting := h.waitStatus(task.ID, types.TaskWaitingApproval, 2*time.Second)
	if waiting.ErrorMessage != "" {
		t.Fatalf("waiting approval is not an execution error: %q", waiting.ErrorMessage)
	}
	if calls.Load() != 0 {
		t.Fatal("side-effecting tool executed before approval")
	}
	approvals, err := h.engine.ListApprovals(string(types.ApprovalPending), 10)
	if err != nil || len(approvals) != 1 {
		t.Fatalf("pending approvals = %+v, err=%v", approvals, err)
	}
	if approvals[0].RiskLevel != types.RiskL2 || approvals[0].Input["text"] != "content" {
		t.Fatalf("approval details incomplete: %+v", approvals[0])
	}
	if _, err := h.engine.ApproveApproval(types.ApprovalDecision{ApprovalID: approvals[0].ID, Approved: true, Reason: "确认写入"}); err != nil {
		t.Fatal(err)
	}
	final := h.waitTerminal(task.ID)
	if final.Status != types.TaskCompleted || calls.Load() != 1 {
		t.Fatalf("after approval: status=%s calls=%d error=%s", final.Status, calls.Load(), final.ErrorMessage)
	}
	approved, err := h.engine.GetApproval(approvals[0].ID)
	if err != nil || approved.Status != types.ApprovalApproved || approved.DecisionReason != "确认写入" || approved.DecidedAt == 0 {
		t.Fatalf("approval decision not durable: %+v err=%v", approved, err)
	}
}

func TestL4RequiresApprovalForEveryExecution(t *testing.T) {
	var calls atomic.Int32
	send := &funcTool{name: "fake.send", risk: types.RiskL4, run: func(_ context.Context, _ map[string]any) (*types.ToolResult, error) {
		calls.Add(1)
		return &types.ToolResult{Success: true, Output: "sent"}, nil
	}}
	h := newHarness(t, true, send)
	h.start()
	h.queuePlan(textStep("send-1", "fake.send", "first"), textStep("send-2", "fake.send", "second"))
	task := h.create()
	h.waitStatus(task.ID, types.TaskWaitingApproval, 2*time.Second)
	pending, _ := h.engine.ListApprovals(string(types.ApprovalPending), 10)
	if len(pending) != 1 || pending[0].RiskLevel != types.RiskL4 {
		t.Fatalf("first approval = %+v", pending)
	}
	firstApprovalID := pending[0].ID
	if _, err := h.engine.ApproveApproval(types.ApprovalDecision{ApprovalID: pending[0].ID, Approved: true}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	var second *types.Approval
	for time.Now().Before(deadline) {
		pending, _ = h.engine.ListApprovals(string(types.ApprovalPending), 10)
		if len(pending) == 1 && pending[0].ID != firstApprovalID {
			second = &pending[0]
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if second == nil {
		t.Fatal("second L4 execution did not request a fresh approval")
	}
	if calls.Load() != 1 {
		t.Fatalf("expected exactly one send before second approval, got %d", calls.Load())
	}
	if _, err := h.engine.ApproveApproval(types.ApprovalDecision{ApprovalID: second.ID, Approved: true}); err != nil {
		t.Fatal(err)
	}
	final := h.waitTerminal(task.ID)
	if final.Status != types.TaskCompleted || calls.Load() != 2 {
		t.Fatalf("final=%s calls=%d", final.Status, calls.Load())
	}
}

func TestRejectedApprovalFailsTask(t *testing.T) {
	write := &funcTool{name: "fake.write", risk: types.RiskL3, run: successEcho("should not run")}
	h := newHarness(t, false, write)
	h.start()
	h.queuePlan(textStep("delete-1", "fake.write", "x"))
	task := h.create()
	h.waitStatus(task.ID, types.TaskWaitingApproval, 2*time.Second)
	pending, _ := h.engine.ListApprovals(string(types.ApprovalPending), 10)
	if len(pending) != 1 {
		t.Fatalf("pending approvals = %+v", pending)
	}
	if _, err := h.engine.ApproveApproval(types.ApprovalDecision{ApprovalID: pending[0].ID, Approved: false, Reason: "不允许"}); err != nil {
		t.Fatal(err)
	}
	final := h.waitTerminal(task.ID)
	if final.Status != types.TaskFailed || !strings.Contains(final.ErrorMessage, "审批被拒绝") {
		t.Fatalf("expected failed task, got %+v", final)
	}
	approval, _ := h.engine.GetApproval(pending[0].ID)
	if approval.Status != types.ApprovalRejected || approval.DecisionReason != "不允许" {
		t.Fatalf("approval = %+v", approval)
	}
	detail, _ := h.engine.GetTaskDetail(task.ID)
	if detail.Steps[0].Status != types.StepFailed {
		t.Fatalf("step status = %s", detail.Steps[0].Status)
	}
}

func TestCancelRunningTaskStopsToolAndIsTerminal(t *testing.T) {
	started := make(chan struct{})
	var calls atomic.Int32
	block := &funcTool{name: "fake.block", risk: types.RiskL0, idempotent: true, run: func(ctx context.Context, _ map[string]any) (*types.ToolResult, error) {
		calls.Add(1)
		close(started)
		<-ctx.Done()
		return &types.ToolResult{Success: false, Error: "cancelled"}, nil
	}}
	h := newHarness(t, true, block)
	h.start()
	h.queuePlan(textStep("block-1", "fake.block", "wait"))
	task := h.create()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("tool never started")
	}
	if _, err := h.engine.CancelTask(task.ID); err != nil {
		t.Fatal(err)
	}
	final := h.waitTerminal(task.ID)
	if final.Status != types.TaskCancelled || final.Result == nil || final.Result.Status != types.TaskCancelled {
		t.Fatalf("final = %+v", final)
	}
	time.Sleep(60 * time.Millisecond)
	after, _ := h.store.GetTask(task.ID)
	if after.Status != types.TaskCancelled {
		t.Fatalf("cancel was overwritten: %s", after.Status)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls=%d", calls.Load())
	}
	detail, _ := h.engine.GetTaskDetail(task.ID)
	for _, step := range detail.Steps {
		if step.Status == types.StepCompleted {
			t.Fatalf("cancelled task has completed step: %+v", step)
		}
	}
}

func TestPauseThenResumeReexecutesInterruptedStep(t *testing.T) {
	started := make(chan struct{}, 1)
	var calls atomic.Int32
	block := &funcTool{name: "fake.block", risk: types.RiskL2, run: func(ctx context.Context, _ map[string]any) (*types.ToolResult, error) {
		n := calls.Add(1)
		if n == 1 {
			started <- struct{}{}
			<-ctx.Done()
			return &types.ToolResult{Success: false, Error: "paused"}, nil
		}
		return &types.ToolResult{Success: true, Output: "resumed-ok"}, nil
	}}
	h := newHarness(t, true, block)
	h.start()
	h.queuePlan(textStep("block-1", "fake.block", "wait"))
	task := h.create()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("tool never started")
	}
	if _, err := h.engine.PauseTask(task.ID); err != nil {
		t.Fatal(err)
	}
	h.waitStatus(task.ID, types.TaskPaused, 2*time.Second)
	// Wait until the cancelled worker has released the active slot.
	deadline := time.Now().Add(2 * time.Second)
	for h.engine.ActiveCount() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if h.engine.ActiveCount() != 0 {
		t.Fatal("paused task worker did not exit")
	}
	if _, err := h.engine.ResumeTask(task.ID); err != nil {
		t.Fatal(err)
	}
	final := h.waitTerminal(task.ID)
	if final.Status != types.TaskCompleted || calls.Load() != 2 {
		t.Fatalf("after resume status=%s calls=%d error=%s", final.Status, calls.Load(), final.ErrorMessage)
	}
}

func TestRecoveryNeverAutoRepeatsSideEffect(t *testing.T) {
	var calls atomic.Int32
	write := &funcTool{name: "fake.write", risk: types.RiskL2, run: func(_ context.Context, _ map[string]any) (*types.ToolResult, error) {
		calls.Add(1)
		return &types.ToolResult{Success: true, Output: "written"}, nil
	}}
	h := newHarness(t, true, write)
	seedRunningTask(t, h.store, write, types.StepRunning, "exec-interrupted")
	h.start()
	waiting := h.waitStatus("task-seeded", types.TaskWaitingInput, 2*time.Second)
	if waiting.ErrorMessage == "" || !strings.Contains(waiting.ErrorMessage, "副作用") {
		t.Fatalf("recovery reason missing: %q", waiting.ErrorMessage)
	}
	if calls.Load() != 0 {
		t.Fatal("side-effecting tool was automatically repeated during recovery")
	}
	exec, err := h.store.GetToolExecution("exec-interrupted")
	if err != nil || exec.Status != "interrupted" {
		t.Fatalf("execution = %+v err=%v", exec, err)
	}
	if _, err := h.engine.ResumeTask("task-seeded"); err != nil {
		t.Fatal(err)
	}
	final := h.waitTerminal("task-seeded")
	if final.Status != types.TaskCompleted || calls.Load() != 1 {
		t.Fatalf("manual resume status=%s calls=%d", final.Status, calls.Load())
	}
}

func TestRecoveryAutomaticallyResumesIdempotentRead(t *testing.T) {
	read := &funcTool{name: "fake.read", risk: types.RiskL0, idempotent: true, run: successEcho("recovered-read")}
	h := newHarness(t, true, read)
	read.run = func(_ context.Context, _ map[string]any) (*types.ToolResult, error) {
		return &types.ToolResult{Success: true, Output: "recovered-read"}, nil
	}
	seedRunningTask(t, h.store, read, types.StepRunning, "exec-read")
	h.start()
	final := h.waitTerminal("task-seeded")
	if final.Status != types.TaskCompleted || final.Result == nil || len(final.Result.Outputs) != 1 || !strings.Contains(final.Result.Outputs[0].Output, "recovered-read") {
		t.Fatalf("recovered task = %+v", final)
	}
}

func TestRecoveryResumesAlreadyApprovedDecision(t *testing.T) {
	var calls atomic.Int32
	write := &funcTool{name: "fake.write", risk: types.RiskL2, run: func(_ context.Context, _ map[string]any) (*types.ToolResult, error) {
		calls.Add(1)
		return &types.ToolResult{Success: true, Output: "approved after restart"}, nil
	}}
	h := newHarness(t, true, write)
	seedWaitingApprovalTask(t, h.store, write, types.ApprovalApproved, types.StepPending)
	h.start()
	final := h.waitTerminal("task-approval-seed")
	if final.Status != types.TaskCompleted || calls.Load() != 1 {
		t.Fatalf("recovered approved task status=%s calls=%d error=%s", final.Status, calls.Load(), final.ErrorMessage)
	}
}

func TestRecoveryFinalizesAlreadyRejectedDecision(t *testing.T) {
	var calls atomic.Int32
	write := &funcTool{name: "fake.write", risk: types.RiskL2, run: func(_ context.Context, _ map[string]any) (*types.ToolResult, error) {
		calls.Add(1)
		return &types.ToolResult{Success: true, Output: "must not run"}, nil
	}}
	h := newHarness(t, true, write)
	seedWaitingApprovalTask(t, h.store, write, types.ApprovalRejected, types.StepWaitingApproval)
	h.start()
	final := h.waitTerminal("task-approval-seed")
	if final.Status != types.TaskFailed || calls.Load() != 0 || !strings.Contains(final.ErrorMessage, "审批被拒绝") {
		t.Fatalf("recovered rejected task status=%s calls=%d error=%s", final.Status, calls.Load(), final.ErrorMessage)
	}
}

func TestReadOnlyFailureRetriesOnceThenSucceeds(t *testing.T) {
	var calls atomic.Int32
	flaky := &funcTool{name: "fake.flaky", risk: types.RiskL0, idempotent: true, run: func(_ context.Context, _ map[string]any) (*types.ToolResult, error) {
		if calls.Add(1) == 1 {
			return &types.ToolResult{Success: false, Error: "temporary read failure"}, nil
		}
		return &types.ToolResult{Success: true, Output: "second attempt"}, nil
	}}
	h := newHarness(t, true, flaky)
	h.start()
	h.queuePlan(textStep("flaky-1", "fake.flaky", "x"))
	task := h.create()
	final := h.waitTerminal(task.ID)
	if final.Status != types.TaskCompleted || calls.Load() != 2 {
		t.Fatalf("status=%s calls=%d error=%s", final.Status, calls.Load(), final.ErrorMessage)
	}
	detail, _ := h.engine.GetTaskDetail(task.ID)
	if detail.Steps[0].Attempt != 2 {
		t.Fatalf("attempt = %d", detail.Steps[0].Attempt)
	}
	sawRetry := false
	for _, ev := range detail.Events {
		if ev.Type == "task.retrying" {
			sawRetry = true
		}
	}
	if !sawRetry {
		t.Fatal("task.retrying event missing")
	}
}

func TestPlannerRejectsUnknownToolAndDirectAnswerCompletes(t *testing.T) {
	h := newHarness(t, true)
	h.start()
	h.queuePlan(textStep("bad-1", "not.registered", "x"))
	task := h.create()
	final := h.waitTerminal(task.ID)
	if final.Status != types.TaskFailed || !strings.Contains(final.ErrorMessage, "未注册工具") {
		t.Fatalf("unknown tool task = %+v", final)
	}
	h.planner.mu.Lock()
	h.planner.outcomes = []*PlanOutcome{{DirectResponse: "你好，我是 YOUYOU。"}}
	h.planner.mu.Unlock()
	task2 := h.create()
	final2 := h.waitTerminal(task2.ID)
	if final2.Status != types.TaskCompleted || final2.Result == nil || final2.Result.Content != "你好，我是 YOUYOU。" {
		t.Fatalf("direct answer task = %+v result=%+v", final2, final2.Result)
	}
}

func seedRunningTask(t *testing.T, store *storage.Store, tl tool.Tool, stepStatus types.StepStatus, execID string) {
	t.Helper()
	now := types.NowMS()
	task := &types.Task{ID: "task-seeded", Title: "seeded", Description: "seeded crashed task", Status: types.TaskRunning, Source: "test", TaskType: "general", CreatedAt: now, UpdatedAt: now, StartedAt: now}
	if err := store.CreateTask(task); err != nil {
		t.Fatal(err)
	}
	plan := &types.Plan{Goal: "seeded goal", Steps: []types.PlanStep{{ID: "step-seed", Title: "seeded step", Type: "tool", Tool: tl.Name(), Input: map[string]any{"text": "x"}}}}
	step := types.TaskStep{
		ID: "step-seed", TaskID: task.ID, Sequence: 1, Title: "seeded step", StepType: "tool", ToolName: tl.Name(),
		Status: stepStatus, Input: map[string]any{"text": "x"}, RiskLevel: tl.RiskLevel(), Attempt: 1,
		ExecutionID: execID, StartedAt: now,
	}
	if err := store.ReplacePlan(task.ID, plan, []types.TaskStep{step}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetTaskCurrentStep(task.ID, step.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateToolExecution(&types.ToolExecution{ID: execID, TaskID: task.ID, StepID: step.ID, ToolName: tl.Name(), Status: "running", Input: step.Input, RiskLevel: tl.RiskLevel(), Attempt: 1, StartedAt: now}); err != nil {
		t.Fatal(err)
	}
}

func seedWaitingApprovalTask(t *testing.T, store *storage.Store, tl tool.Tool, approvalStatus types.ApprovalStatus, stepStatus types.StepStatus) {
	t.Helper()
	now := types.NowMS()
	task := &types.Task{ID: "task-approval-seed", Title: "approval seed", Description: "approval crash window", Status: types.TaskWaitingApproval, Source: "test", TaskType: "general", CurrentStepID: "step-approval", CreatedAt: now, UpdatedAt: now, StartedAt: now}
	if err := store.CreateTask(task); err != nil {
		t.Fatal(err)
	}
	plan := &types.Plan{Goal: "approval recovery", Steps: []types.PlanStep{{ID: "step-approval", Title: "write", Type: "tool", Tool: tl.Name(), Input: map[string]any{"text": "x"}}}}
	step := types.TaskStep{
		ID: "step-approval", TaskID: task.ID, Sequence: 1, Title: "write", StepType: "tool", ToolName: tl.Name(),
		Status: stepStatus, Input: map[string]any{"text": "x"}, RiskLevel: tl.RiskLevel(), Attempt: 1,
		ExecutionID: "exec-approval", StartedAt: now,
	}
	if err := store.ReplacePlan(task.ID, plan, []types.TaskStep{step}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetTaskCurrentStep(task.ID, step.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateToolExecution(&types.ToolExecution{ID: "exec-approval", TaskID: task.ID, StepID: step.ID, ToolName: tl.Name(), Status: "waiting_approval", Input: step.Input, RiskLevel: tl.RiskLevel(), Attempt: 1, StartedAt: now}); err != nil {
		t.Fatal(err)
	}
	reason := "用户批准"
	if approvalStatus == types.ApprovalRejected {
		reason = "不允许"
	}
	if err := store.CreateApproval(&types.Approval{
		ID: "appr-seed", TaskID: task.ID, StepID: step.ID, ExecutionID: "exec-approval", ToolName: tl.Name(),
		RiskLevel: tl.RiskLevel(), Reason: "needs approval", Summary: "x", Input: step.Input,
		Status: approvalStatus, DecisionReason: reason, RequestedAt: now, DecidedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestNotifyTerminalReceivesTerminalTaskSnapshot(t *testing.T) {
	h := newHarness(t, true)
	var mu sync.Mutex
	seen := map[string]types.TaskStatus{}
	h.engine.SetNotifier(func(task *types.Task, result *types.TaskResult) {
		mu.Lock()
		defer mu.Unlock()
		if task.Status != result.Status {
			t.Errorf("task.Status = %s, want result.Status %s", task.Status, result.Status)
		}
		if task.Result == nil || task.Result.Status != result.Status {
			t.Errorf("task.Result = %+v, want status %s", task.Result, result.Status)
		}
		if task.CompletedAt == 0 {
			t.Errorf("task.CompletedAt = 0, want non-zero")
		}
		seen[task.ID] = task.Status
	})

	createRunning := func(id string) {
		t.Helper()
		now := types.NowMS()
		if err := h.store.CreateTask(&types.Task{
			ID: id, Title: id, Description: id, Status: types.TaskRunning,
			Source: "chat", TaskType: "chat", CreatedAt: now, UpdatedAt: now, StartedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
	}

	createRunning("task-notify-complete")
	h.engine.completeTask("task-notify-complete", "done", nil)

	createRunning("task-notify-fail")
	h.engine.failTask("task-notify-fail", "boom")

	createRunning("task-notify-cancel")
	if _, err := h.engine.CancelTask("task-notify-cancel"); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	for id, want := range map[string]types.TaskStatus{
		"task-notify-complete": types.TaskCompleted,
		"task-notify-fail":     types.TaskFailed,
		"task-notify-cancel":   types.TaskCancelled,
	} {
		if got := seen[id]; got != want {
			t.Fatalf("seen[%s] = %s, want %s", id, got, want)
		}
	}
}

func TestUnavailableToolBypassesConsecutiveRepairLimitAndDisablesTool(t *testing.T) {
	var fallbackCalls atomic.Int32
	fetchFail := &funcTool{name: "fake.fetch", risk: types.RiskL0, run: func(context.Context, map[string]any) (*types.ToolResult, error) {
		return &types.ToolResult{Success: false, Error: "页面没有可提取的正文"}, nil
	}}
	missingDSH := &funcTool{name: "dsh.delegate", risk: types.RiskL0, run: func(context.Context, map[string]any) (*types.ToolResult, error) {
		return &types.ToolResult{Success: false, Error: `未找到可执行命令 "dsh": exec: "dsh": executable file not found in %PATH%`}, nil
	}}
	fallbackWrite := &funcTool{name: "fake.write", risk: types.RiskL0, run: func(context.Context, map[string]any) (*types.ToolResult, error) {
		fallbackCalls.Add(1)
		return &types.ToolResult{Success: true, Output: "written"}, nil
	}}
	h := newHarness(t, false, fetchFail, missingDSH, fallbackWrite)
	h.engine.cfg.MaxRetries = 0
	h.engine.cfg.MaxAIRepairRounds = 2
	h.queuePlan(textStep("fetch-1", fetchFail.Name(), "u1"))
	h.planner.repairOutcomes = []*PlanOutcome{
		// Repair 1: still hits fetch failure (round 1/2)
		{Plan: &types.Plan{Goal: "retry fetch", Steps: []types.PlanStep{textStep("fetch-2", fetchFail.Name(), "u2")}}},
		// Repair 2: mistakenly delegates to missing dsh (round 2/2)
		{Plan: &types.Plan{Goal: "delegate dsh", Steps: []types.PlanStep{textStep("dsh", missingDSH.Name(), "build html")}}},
		// Repair 3: triggered because dsh is deterministically unavailable; disables dsh.delegate and switches to fake.write
		{Plan: &types.Plan{Goal: "direct write", Steps: []types.PlanStep{textStep("write", fallbackWrite.Name(), "html")}}},
	}
	h.start()
	task := h.create()
	final := h.waitTerminal(task.ID)
	if final.Status != types.TaskCompleted {
		t.Fatalf("status = %s, err = %q, want completed via fallback replan", final.Status, final.ErrorMessage)
	}
	if fallbackCalls.Load() != 1 {
		t.Fatalf("fallbackCalls = %d, want 1", fallbackCalls.Load())
	}
	if !containsString(final.Plan.DisabledTools, "dsh.delegate") {
		t.Fatalf("expected dsh.delegate in DisabledTools, got %v", final.Plan.DisabledTools)
	}
	if final.Plan.TotalRepairRounds != 3 {
		t.Fatalf("expected TotalRepairRounds=3, got %d", final.Plan.TotalRepairRounds)
	}
}
