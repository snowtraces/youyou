package task

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/snowtraces/youyou/internal/tool"
	"github.com/snowtraces/youyou/pkg/types"
)

type continuingPlanner struct {
	*fakePlanner
	continueOutcomes []*PlanOutcome
	continueRequests []ContinueRequest
	continueCalls    int
}

func (p *continuingPlanner) Continue(_ context.Context, req ContinueRequest) (*PlanOutcome, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.continueCalls++
	p.continueRequests = append(p.continueRequests, req)
	if len(p.continueOutcomes) == 0 {
		return &PlanOutcome{DirectResponse: "没有更多需要追加的步骤"}, nil
	}
	out := p.continueOutcomes[0]
	p.continueOutcomes = p.continueOutcomes[1:]
	return out, nil
}

func TestContinuationInspectsRealDeliverableAndAddsFollowUpSteps(t *testing.T) {
	echo := &funcTool{name: "fake.echo", risk: types.RiskL0, idempotent: true, run: successEcho("")}
	h := newHarness(t, true, echo)
	continuing := &continuingPlanner{fakePlanner: h.planner}
	h.engine.planner = continuing
	h.planner.outcomes = append(h.planner.outcomes, &PlanOutcome{Plan: &types.Plan{
		Goal: "撰写带真实数据的报告",
		Deliverable: &types.Deliverable{
			Path: "report.md", Requirements: []string{"包含已核实的真实数据", "不得残留占位符"},
		},
		Steps: []types.PlanStep{{
			Title: "写入初稿", Type: "tool", Tool: "fake.echo", Input: map[string]any{"text": "draft"},
		}},
	}})
	continuing.continueOutcomes = []*PlanOutcome{
		{
			Plan: &types.Plan{Steps: []types.PlanStep{{
				Title: "根据真实来源补数", Type: "tool", Tool: "fake.echo", Input: map[string]any{"text": "fetch evidence"},
			}}},
			DirectResponse: "报告仍是占位模板，需要先读来源再重写",
		},
		{
			Plan:           &types.Plan{Steps: nil},
			DirectResponse: "已追加步骤执行完，但实际文件仍有 {{填}}，未完成",
		},
	}
	task := h.create()
	if err := os.WriteFile(filepath.Join(task.Workspace, "report.md"), []byte("# 报告\n{{填}}\n写入规则：请补全后删除本行\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.start()
	final := h.waitTerminal(task.ID)
	if final.Status != types.TaskCompleted {
		t.Fatalf("task status = %s, want completed run with honest final message", final.Status)
	}
	if final.Result == nil || !strings.Contains(final.Result.Content, "自动交付物检查") ||
		!strings.Contains(final.Result.Content, "占位符或写作说明标记") {
		t.Fatalf("final reply must deterministically call out the placeholder deliverable: %+v", final.Result)
	}

	continuing.mu.Lock()
	defer continuing.mu.Unlock()
	if continuing.continueCalls != 2 {
		t.Fatalf("continue calls = %d, want 2", continuing.continueCalls)
	}
	first := continuing.continueRequests[0]
	if first.Round != 1 || first.MaxRounds != h.engine.cfg.MaxContinuationRounds {
		t.Fatalf("first round metadata = %d/%d", first.Round, first.MaxRounds)
	}
	if first.DeliverableState == nil || !first.DeliverableState.Exists ||
		!strings.Contains(first.DeliverableState.Content, "{{填}}") ||
		len(first.DeliverableState.Placeholders) == 0 {
		t.Fatalf("continuation did not receive the real deliverable content: %+v", first.DeliverableState)
	}
	if len(first.Steps) != 1 || first.Steps[0].Status != types.StepCompleted {
		t.Fatalf("first continuation should see one completed original step: %+v", first.Steps)
	}
	second := continuing.continueRequests[1]
	if second.Round != 2 || len(second.Steps) != 2 || second.Steps[1].ToolName != "fake.echo" {
		t.Fatalf("second continuation did not see original+appended steps: round=%d steps=%+v", second.Round, second.Steps)
	}
	if len(final.Plan.Steps) != 2 || final.Plan.Deliverable == nil || final.Plan.Deliverable.Path != "report.md" {
		t.Fatalf("final plan lost delivered contract or appended step: %+v", final.Plan)
	}
	// Only the round that actually appended steps is recorded; a final
	// "done" answer does not consume another continuation round.
	if final.Plan.Continuation == nil || final.Plan.Continuation.Round != 1 {
		t.Fatalf("continuation round was not persisted: %+v", final.Plan.Continuation)
	}
	storedSteps, err := h.store.ListTaskSteps(task.ID)
	if err != nil || len(storedSteps) != 2 || storedSteps[1].Sequence != 2 || storedSteps[1].ID == "" {
		t.Fatalf("appended step sequence/ID was not persisted: steps=%+v err=%v", storedSteps, err)
	}
	executions, err := h.store.ListToolExecutionsByTask(task.ID)
	if err != nil || len(executions) != 2 {
		t.Fatalf("continuation must preserve original tool_executions history, got %d err=%v", len(executions), err)
	}
	if len(continuing.finalizeRequests) != 1 {
		t.Fatalf("finalize requests = %d, want 1", len(continuing.finalizeRequests))
	}
	finalize := continuing.finalizeRequests[0]
	if !strings.Contains(finalize.ContinuationReason, "未完成") {
		t.Fatalf("finalizer did not receive the continuation verdict: %q", finalize.ContinuationReason)
	}
	if finalize.DeliverableState == nil || len(finalize.DeliverableState.Placeholders) == 0 {
		t.Fatalf("finalizer did not receive the real deliverable state: %+v", finalize.DeliverableState)
	}
}

func TestContinuationRoundsAreBounded(t *testing.T) {
	echo := &funcTool{name: "fake.echo", risk: types.RiskL0, idempotent: true, run: successEcho("")}
	h := newHarness(t, true, echo)
	h.engine.cfg.MaxContinuationRounds = 1
	continuing := &continuingPlanner{fakePlanner: h.planner}
	h.engine.planner = continuing
	h.planner.outcomes = append(h.planner.outcomes, &PlanOutcome{Plan: &types.Plan{
		Goal: "测试续规划上限",
		Steps: []types.PlanStep{{
			Title: "第一步", Type: "tool", Tool: "fake.echo", Input: map[string]any{"text": "one"},
		}},
	}})
	continuing.continueOutcomes = []*PlanOutcome{{Plan: &types.Plan{Steps: []types.PlanStep{{
		Title: "追加步骤", Type: "tool", Tool: "fake.echo", Input: map[string]any{"text": "two"},
	}}}}}
	h.start()
	task := h.create()
	final := h.waitTerminal(task.ID)
	if final.Status != types.TaskCompleted {
		t.Fatalf("task status = %s, want completed", final.Status)
	}
	continuing.mu.Lock()
	defer continuing.mu.Unlock()
	if continuing.continueCalls != 1 {
		t.Fatalf("continue calls = %d, want bounded to 1 round", continuing.continueCalls)
	}
	if len(continuing.finalizeRequests) != 1 ||
		!strings.Contains(continuing.finalizeRequests[0].ContinuationReason, "达到上限") {
		t.Fatalf("finalizer should be told the continuation budget was exhausted: %+v", continuing.finalizeRequests)
	}
	if len(final.Plan.Steps) != 2 {
		t.Fatalf("expected original + one appended step, got %d", len(final.Plan.Steps))
	}
}

func TestDeliverableStateRejectsPathsOutsideWorkspace(t *testing.T) {
	root := t.TempDir()
	task := &types.Task{Workspace: root, Plan: &types.Plan{Deliverable: &types.Deliverable{Path: "../outside.md"}}}
	state := deliverableState(task)
	if state == nil || state.Exists || !strings.Contains(state.Error, "工作区") {
		t.Fatalf("outside deliverable path should not be read: %+v", state)
	}
}

func TestDeliverableWarningsCoverPlaceholdersEmptyMissingAndScanLimit(t *testing.T) {
	report := &types.Task{Description: "整理数据并写出最终报告"}
	placeholder := &DeliverableState{Path: "report.md", Exists: true, Bytes: 20, Placeholders: []string{"{{"}}
	if warnings := deliverableWarnings(report, placeholder); len(warnings) == 0 || !strings.Contains(warnings[0], "占位符") {
		t.Fatalf("placeholder markers must be called out: %v", warnings)
	}
	empty := deliverableWarnings(report, &DeliverableState{Path: "report.md", Exists: true})
	if len(empty) != 1 || !strings.Contains(empty[0], "为空") {
		t.Fatalf("empty deliverable must be called out: %v", empty)
	}
	missing := deliverableWarnings(report, &DeliverableState{Path: "report.md"})
	if len(missing) != 1 || !strings.Contains(missing[0], "不存在") {
		t.Fatalf("missing deliverable must be called out: %v", missing)
	}
	unscanned := deliverableWarnings(report, &DeliverableState{
		Path: "report.md", Exists: true, Bytes: int64(maxDeliverableScanBytes + 1), ScanTruncated: true,
	})
	if len(unscanned) != 0 {
		t.Fatalf("oversize scan truncation should not emit noisy warnings when direction is valid: %v", unscanned)
	}
}

func TestDeliverableStateScansBeyondPreviewForPlaceholders(t *testing.T) {
	root := t.TempDir()
	// Place the placeholder strictly in the middle (outside both head and tail
	// preview windows) to verify full-file scanning still catches it.
	content := strings.Repeat("已核实的正文内容。\n", 2000) + "\n{{填}}\n" + strings.Repeat("末尾正常内容。\n", 2000)
	if err := os.WriteFile(filepath.Join(root, "report.md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	state := deliverableState(&types.Task{Workspace: root, Plan: &types.Plan{Deliverable: &types.Deliverable{Path: "report.md"}}})
	if state == nil || !state.Exists || !state.Truncated {
		t.Fatalf("expected an existing truncated preview: %+v", state)
	}
	if len(state.Placeholders) == 0 {
		t.Fatalf("placeholder beyond the preview window must still be detected: %+v", state)
	}
	if strings.Contains(state.Content, "{{填}}") {
		t.Fatal("preview should still omit the middle portion")
	}

	if err := os.WriteFile(filepath.Join(root, "report.md"), []byte(strings.Repeat("正常正文\n", 40000)), 0o644); err != nil {
		t.Fatal(err)
	}
	large := deliverableState(&types.Task{Workspace: root, Plan: &types.Plan{Deliverable: &types.Deliverable{Path: "report.md"}}})
	if large == nil || !large.ScanTruncated {
		t.Fatalf("oversize deliverable must still record ScanTruncated metadata: %+v", large)
	}
	if warnings := deliverableWarnings(&types.Task{Description: "写报告"}, large); len(warnings) != 0 {
		t.Fatalf("oversize scan truncation should not emit noisy warnings: %v", warnings)
	}
}

func TestDeliverablePlaceholderIgnoresCSSBracesInHTML(t *testing.T) {
	root := t.TempDir()
	html := `<!doctype html><html><head><style>@media (max-width:980px){.grid{display:block}}</style></head><body><h1>2027年放假安排</h1><p>来源：中国政府网</p></body></html>`
	if err := os.WriteFile(filepath.Join(root, "calendar.html"), []byte(html), 0o644); err != nil {
		t.Fatal(err)
	}
	state := deliverableState(&types.Task{Workspace: root, Plan: &types.Plan{Deliverable: &types.Deliverable{Path: "calendar.html"}}})
	if state == nil || !state.Exists {
		t.Fatalf("expected html deliverable to exist: %+v", state)
	}
	if len(state.Placeholders) != 0 {
		t.Fatalf("valid CSS braces must not trigger placeholder warning, got %v", state.Placeholders)
	}

	htmlWithPlaceholder := `<!doctype html><html><head><style>@media print{body{margin:0}}</style></head><body><p>{{待填写假期}}</p></body></html>`
	if err := os.WriteFile(filepath.Join(root, "draft.html"), []byte(htmlWithPlaceholder), 0o644); err != nil {
		t.Fatal(err)
	}
	draftState := deliverableState(&types.Task{Workspace: root, Plan: &types.Plan{Deliverable: &types.Deliverable{Path: "draft.html"}}})
	if draftState == nil || len(draftState.Placeholders) != 1 || draftState.Placeholders[0] != "{{待填写假期}}" {
		t.Fatalf("real paired placeholder in HTML body must be detected, got %+v", draftState)
	}
}

func TestFilterDuplicateFollowUpsSkipsRedundantWebFetch(t *testing.T) {
	existing := []types.TaskStep{
		{ID: "s1", ToolName: "web.fetch", Input: map[string]any{"url": "https://www.gov.cn/notice.htm", "max_chars": 50000}, Status: types.StepCompleted},
		{ID: "s2", ToolName: "powershell.run", Input: map[string]any{"command": "echo build"}, Status: types.StepCompleted},
	}
	sameFetch := types.TaskStep{ToolName: "web.fetch", Input: map[string]any{"url": "https://www.gov.cn/notice.htm", "max_chars": 20000}}
	if got := filterDuplicateFollowUps(existing, []types.TaskStep{sameFetch}); len(got) != 0 {
		t.Fatalf("re-fetching an already read URL with smaller/equal max_chars should be skipped, got %+v", got)
	}
	otherFetch := types.TaskStep{ToolName: "web.fetch", Input: map[string]any{"url": "https://www.gov.cn/other.htm"}}
	if got := filterDuplicateFollowUps(existing, []types.TaskStep{otherFetch}); len(got) != 1 {
		t.Fatalf("fetching a different URL must be kept, got %+v", got)
	}
}

func TestToolProgressEventsAreEmittedInRealTime(t *testing.T) {
	progressTool := &funcTool{
		name: "fake.progress", risk: types.RiskL0, idempotent: true,
		run: func(ctx context.Context, _ map[string]any) (*types.ToolResult, error) {
			tool.ReportProgress(ctx, tool.ProgressUpdate{
				Stage:   "web.search",
				Message: "bing 请求失败，准备尝试下一引擎",
				Detail:  "timeout",
			})
			tool.ReportProgress(ctx, tool.ProgressUpdate{
				Stage:       "web.search",
				Message:     "正在重试（第 2/3 次）",
				Attempt:     2,
				MaxAttempts: 3,
			})
			return &types.ToolResult{Success: true, Output: "done"}, nil
		},
	}
	h := newHarness(t, true, progressTool)
	h.planner.outcomes = append(h.planner.outcomes, &PlanOutcome{Plan: &types.Plan{
		Goal: "测试实时进度事件",
		Steps: []types.PlanStep{{
			Title: "执行进度工具", Type: "tool", Tool: "fake.progress", Input: map[string]any{},
		}},
	}})
	h.start()
	task := h.create()
	final := h.waitTerminal(task.ID)
	if final.Status != types.TaskCompleted {
		t.Fatalf("task status = %s, want completed", final.Status)
	}
	evts, err := h.store.ListTaskEvents(task.ID, 100)
	if err != nil {
		t.Fatal(err)
	}
	var progressMsgs []string
	var sawContinuing, sawFinalizing bool
	for _, ev := range evts {
		switch ev.Type {
		case "task.progress":
			if msg, ok := ev.Payload["message"].(string); ok {
				progressMsgs = append(progressMsgs, msg)
			}
			if _, ok := ev.Payload["step_id"].(string); !ok {
				t.Fatalf("tool progress event missing step_id: %+v", ev)
			}
		case "task.continuing":
			sawContinuing = true
		case "task.finalizing":
			sawFinalizing = true
		}
	}
	if len(progressMsgs) != 2 {
		t.Fatalf("expected 2 task.progress events, got %d: %v", len(progressMsgs), progressMsgs)
	}
	if !strings.Contains(progressMsgs[0], "bing") || !strings.Contains(progressMsgs[1], "重试") {
		t.Fatalf("unexpected progress messages: %v", progressMsgs)
	}
	if !sawFinalizing {
		t.Fatal("expected task.finalizing event")
	}
	_ = sawContinuing
}

func TestFilterDuplicateFollowUpsAllowsReReadAfterWrite(t *testing.T) {
	existing := []types.TaskStep{
		{ID: "s1", ToolName: "filesystem.read", Input: map[string]any{"path": "report.md"}, Status: types.StepCompleted},
		{ID: "s2", ToolName: "filesystem.write", Input: map[string]any{"path": "report.md", "content": "real"}, Status: types.StepCompleted},
	}
	readAgain := types.TaskStep{ToolName: "filesystem.read", Input: map[string]any{"path": "report.md"}}
	if got := filterDuplicateFollowUps(existing, []types.TaskStep{readAgain}); len(got) != 1 {
		t.Fatalf("re-reading after a write must be allowed, got %+v", got)
	}
	readOnly := []types.TaskStep{
		{ID: "s1", ToolName: "filesystem.read", Input: map[string]any{"path": "report.md"}, Status: types.StepCompleted},
	}
	if got := filterDuplicateFollowUps(readOnly, []types.TaskStep{readAgain}); len(got) != 0 {
		t.Fatalf("repeating a read with no intervening state change should be skipped, got %+v", got)
	}
	writeAgain := types.TaskStep{ToolName: "filesystem.write", Input: map[string]any{"path": "report.md", "content": "real"}}
	if got := filterDuplicateFollowUps(existing, []types.TaskStep{writeAgain}); len(got) != 1 {
		t.Fatalf("state-changing invocations must not be silently deduplicated, got %+v", got)
	}
	newWrite := types.TaskStep{ToolName: "filesystem.write", Input: map[string]any{"path": "report.md", "content": "updated real content"}}
	if got := filterDuplicateFollowUps(existing, []types.TaskStep{newWrite}); len(got) != 1 {
		t.Fatalf("a different write must be kept, got %+v", got)
	}
}

func TestFilterDuplicateFollowUpsNormalizesFilesystemListDefaults(t *testing.T) {
	existing := []types.TaskStep{
		{
			ID: "s1", ToolName: "filesystem.list",
			Input:  map[string]any{"path": ".", "recursive": false, "max_entries": float64(100)},
			Status: types.StepCompleted,
		},
	}
	candidate := types.TaskStep{
		ToolName: "filesystem.list",
		Input:    map[string]any{"path": ".", "recursive": false},
	}
	if got := filterDuplicateFollowUps(existing, []types.TaskStep{candidate}); len(got) != 0 {
		t.Fatalf("filesystem.list with omitted default max_entries=100 should be deduplicated, got %+v", got)
	}
}

func TestContinuationForcesOneRetryWhenDeliverableMissing(t *testing.T) {
	echo := &funcTool{name: "fake.echo", risk: types.RiskL0, idempotent: true, run: successEcho("")}
	h := newHarness(t, true, echo)
	continuing := &continuingPlanner{fakePlanner: h.planner}
	h.engine.planner = continuing
	h.planner.outcomes = append(h.planner.outcomes, &PlanOutcome{Plan: &types.Plan{
		Goal:        "生成缺失的交付物",
		Deliverable: &types.Deliverable{Path: "missing.html"},
		Steps:       []types.PlanStep{{Title: "准备", Type: "tool", Tool: "fake.echo", Input: map[string]any{"text": "prep"}}},
	}})
	continuing.continueOutcomes = []*PlanOutcome{
		{Plan: &types.Plan{Steps: nil}, DirectResponse: "误以为完成"},
		{Plan: &types.Plan{Steps: []types.PlanStep{{Title: "补生成", Type: "tool", Tool: "fake.echo", Input: map[string]any{"text": "write"}}}}},
		{Plan: &types.Plan{Steps: nil}, DirectResponse: "仍未写入"},
		{Plan: &types.Plan{Steps: nil}, DirectResponse: "明确放弃"},
	}
	task := h.create()
	h.start()
	final := h.waitTerminal(task.ID)
	if final.Status != types.TaskCompleted {
		t.Fatalf("status = %s, want completed", final.Status)
	}
	continuing.mu.Lock()
	defer continuing.mu.Unlock()
	if continuing.continueCalls < 2 {
		t.Fatalf("expected forced retry on missing deliverable, got %d calls", continuing.continueCalls)
	}
	if continuing.continueRequests[0].ForceDeliverable {
		t.Fatal("first continuation call should not have ForceDeliverable=true")
	}
	if !continuing.continueRequests[1].ForceDeliverable {
		t.Fatal("retry call when deliverable missing must set ForceDeliverable=true")
	}
	if len(final.Plan.Steps) != 2 {
		t.Fatalf("expected appended step from forced retry, got %d steps", len(final.Plan.Steps))
	}
}
