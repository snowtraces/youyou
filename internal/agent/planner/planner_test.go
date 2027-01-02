package planner

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	event "github.com/snowtraces/youyou/internal/bus"
	"github.com/snowtraces/youyou/internal/credential"
	"github.com/snowtraces/youyou/internal/memory"
	"github.com/snowtraces/youyou/internal/modelconfig"
	"github.com/snowtraces/youyou/internal/security"
	"github.com/snowtraces/youyou/internal/storage"
	"github.com/snowtraces/youyou/internal/task"
	"github.com/snowtraces/youyou/internal/tool"
	"github.com/snowtraces/youyou/internal/tool/filesystem"
	"github.com/snowtraces/youyou/internal/tool/websearch"
	"github.com/snowtraces/youyou/pkg/types"
)

type plannerFixture struct {
	store  *storage.Store
	mem    *memory.Service
	models *modelconfig.Service
	reg    *tool.Registry
}

func newFixture(t *testing.T) *plannerFixture {
	t.Helper()
	root := t.TempDir()
	store, err := storage.Open(filepath.Join(t.TempDir(), "planner.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	sec, err := security.NewService(security.Policy{Workspace: root})
	if err != nil {
		t.Fatal(err)
	}
	reg := tool.NewRegistry()
	for _, adapter := range filesystem.NewAll(sec) {
		if err := reg.Register(adapter); err != nil {
			t.Fatal(err)
		}
	}
	for _, adapter := range []tool.Tool{websearch.New(), websearch.NewFetcher()} {
		if err := reg.Register(adapter); err != nil {
			t.Fatal(err)
		}
	}
	mem := memory.NewService(store, event.NewBus())
	models := modelconfig.NewService(store, credential.NewMemoryStore())
	return &plannerFixture{store: store, mem: mem, models: models, reg: reg}
}

func TestOfflineDeterministicPlansAndMemory(t *testing.T) {
	f := newFixture(t)
	p := New(f.models, f.mem, f.reg, "Hi", filepath.Join(t.TempDir(), "workspaces"))
	ctx := context.Background()

	out, err := p.Plan(ctx, task.PlanRequest{Task: &types.Task{ID: "t1", Title: "read", Description: `/tool filesystem.read {"path":"README.md"}`}})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Plan.Steps) != 1 || out.Plan.Steps[0].Tool != "filesystem.read" || out.Plan.Steps[0].Input["path"] != "README.md" {
		t.Fatalf("/tool plan = %+v", out.Plan)
	}
	if _, err := p.Plan(ctx, task.PlanRequest{Task: &types.Task{Description: `/tool filesystem.read {bad json}`}}); err == nil {
		t.Fatal("invalid /tool JSON should fail")
	}
	cases := []struct {
		input string
		tool  string
		key   string
		value string
	}{
		{"读取文件 README.md", "filesystem.read", "path", "README.md"},
		{"查看目录 .", "filesystem.list", "path", "."},
		{"在 src 中搜索 TODO", "filesystem.search", "query", "TODO"},
		{"在网上搜索 Go 1.26 新特性", "web.search", "query", "Go 1.26 新特性"},
		{"web search Go modules", "web.search", "query", "Go modules"},
		{"执行命令 Get-ChildItem -Force", "powershell.run", "command", "Get-ChildItem -Force"},
	}
	for _, tc := range cases {
		out, err := p.Plan(ctx, task.PlanRequest{Task: &types.Task{Description: tc.input}})
		if err != nil || out.Plan == nil || len(out.Plan.Steps) != 1 {
			t.Fatalf("%q -> %+v err=%v", tc.input, out, err)
		}
		step := out.Plan.Steps[0]
		if step.Tool != tc.tool || step.Input[tc.key] != tc.value {
			t.Fatalf("%q -> step=%+v", tc.input, step)
		}
	}
	remembered, err := p.Plan(ctx, task.PlanRequest{Task: &types.Task{ID: "t2", ConversationID: "conv-1", Description: "记住：我的后端主要使用 Java 和 Go"}})
	if err != nil {
		t.Fatal(err)
	}
	if remembered.DirectResponse != "已记住：我的后端主要使用 Java 和 Go" {
		t.Fatalf("remember response = %q", remembered.DirectResponse)
	}
	memList, _ := f.mem.Search(types.MemoryFilter{Query: "Java"})
	if len(memList) != 1 || memList[0].SourceType != "conversation" || memList[0].SourceID != "conv-1" {
		t.Fatalf("remembered memory = %+v", memList)
	}
	help, err := p.Plan(ctx, task.PlanRequest{Task: &types.Task{Description: "你好，帮我随便聊聊"}})
	if err != nil || !strings.Contains(help.DirectResponse, "还没有配置模型") {
		t.Fatalf("offline help = %+v err=%v", help, err)
	}
}

func TestModelPlannerInjectsToolsMemoryAndFinalizes(t *testing.T) {
	f := newFixture(t)
	if _, err := f.mem.Create(types.MemoryInput{
		MemoryType: types.MemoryUser, Title: "回答偏好", Content: "我的偏好是用中文并给出简洁结论",
		SourceType: "manual", Importance: 5,
	}); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	requests := make([]map[string]any, 0)
	authHeaders := make([]string, 0)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		requests = append(requests, body)
		authHeaders = append(authHeaders, r.Header.Get("Authorization"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		messages, _ := body["messages"].([]any)
		system := ""
		if len(messages) > 0 {
			if first, ok := messages[0].(map[string]any); ok {
				system, _ = first["content"].(string)
			}
		}
		content := `{"goal":"分析项目","steps":[{"title":"读取说明","type":"tool","tool":"filesystem.read","input":{"path":"README.md"}}]}`
		if strings.Contains(system, "结果整理器") {
			content = "根据读取结果，项目说明已完成。"
		} else if strings.Contains(system, "坏输出") {
			content = `{"not valid`
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "cmpl-1", "object": "chat.completion", "model": "test-model",
			"choices": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": content}, "finish_reason": "stop"}},
		})
	}))
	defer server.Close()
	cfg, err := f.models.Save(types.ModelConfigInput{
		Name: "test", Provider: "openai-compatible", BaseURL: server.URL + "/v1", Model: "test-model",
		APIKey: "sk-planner-test", IsDefault: true, Temperature: 0.1, MaxTokens: 512,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = cfg
	p := New(f.models, f.mem, f.reg, "Hi", filepath.Join(t.TempDir(), "workspaces"))
	taskObj := &types.Task{ID: "task-model", Title: "分析项目", Description: "请阅读 README 并告诉我项目是做什么的", Workspace: `D:\Workbench\Hi`}
	out, err := p.Plan(context.Background(), task.PlanRequest{Task: taskObj})
	if err != nil {
		t.Fatal(err)
	}
	if out.Plan == nil || len(out.Plan.Steps) != 1 || out.Plan.Steps[0].Tool != "filesystem.read" {
		t.Fatalf("model plan = %+v", out)
	}
	final, err := p.Finalize(context.Background(), task.FinalizeRequest{
		Task: taskObj,
		Steps: []types.TaskStep{
			{Title: "读取说明", ToolName: "filesystem.read", Status: types.StepCompleted, Output: map[string]any{"output": "这是一个本地 Agent 项目"}},
			{Title: "联网搜索", ToolName: "web.search", Status: types.StepCompleted, Output: map[string]any{"output": "搜索成功：1 条结果（bing）。\n\n1. 标题：国务院通知\n链接：https://example.com/official-notice"}},
		},
	})
	if err != nil || !strings.Contains(final, "项目说明") {
		t.Fatalf("finalize = %q err=%v", final, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 2 || authHeaders[0] != "Bearer sk-planner-test" || authHeaders[1] != "Bearer sk-planner-test" {
		t.Fatalf("requests=%d auth=%v", len(requests), authHeaders)
	}
	raw, _ := json.Marshal(requests[0])
	if !strings.Contains(string(raw), "filesystem.read") || !strings.Contains(string(raw), "简洁结论") ||
		!strings.Contains(string(raw), "当前工作区") || !strings.Contains(string(raw), `D:\\Workbench\\Hi`) ||
		!strings.Contains(string(raw), "工作区相对路径") || !strings.Contains(string(raw), "不要擅自追加") {
		t.Fatalf("planner prompt missing tools or memory: %s", raw)
	}
	if strings.Contains(string(raw), "教育考试院") {
		t.Fatalf("planner prompt should not contain non-generic example: %s", raw)
	}
	rawFinal, _ := json.Marshal(requests[1])
	if !strings.Contains(string(rawFinal), "不可信") || !strings.Contains(string(rawFinal), "本地 Agent 项目") ||
		!strings.Contains(string(rawFinal), "已找到线索") || !strings.Contains(string(rawFinal), "读取失败") ||
		!strings.Contains(string(rawFinal), "国务院通知") || !strings.Contains(string(rawFinal), "https://example.com/official-notice") ||
		!strings.Contains(string(rawFinal), "无关结果") {
		t.Fatalf("finalize prompt missing safety or outputs: %s", rawFinal)
	}
}

func TestModelPlannerRetriesInvalidJSON(t *testing.T) {
	f := newFixture(t)
	var mu sync.Mutex
	requestCount := 0
	var retryMessages []any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		mu.Lock()
		requestCount++
		attempt := requestCount
		if attempt == 2 {
			retryMessages, _ = body["messages"].([]any)
		}
		mu.Unlock()

		content := `{"goal":,}`
		if attempt == 2 {
			content = `{"goal":"读取说明","steps":[{"title":"读取 README","type":"tool","tool":"filesystem.read","input":{"path":"README.md"}}]}`
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "cmpl-retry", "object": "chat.completion", "model": "test-model",
			"choices": []any{map[string]any{
				"index": 0, "message": map[string]any{"role": "assistant", "content": content},
				"finish_reason": "stop",
			}},
		})
	}))
	defer server.Close()
	if _, err := f.models.Save(types.ModelConfigInput{
		Name: "retry-test", Provider: "openai-compatible", BaseURL: server.URL + "/v1", Model: "test-model",
		APIKey: "sk-retry-test", IsDefault: true, Temperature: 0.1, MaxTokens: 512,
	}); err != nil {
		t.Fatal(err)
	}

	p := New(f.models, f.mem, f.reg, "Hi", filepath.Join(t.TempDir(), "workspaces"))
	out, err := p.Plan(context.Background(), task.PlanRequest{Task: &types.Task{
		ID: "retry-task", Title: "读取说明", Description: "读取 README 并总结",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if out.Plan == nil || len(out.Plan.Steps) != 1 || out.Plan.Steps[0].Tool != "filesystem.read" {
		t.Fatalf("retried plan = %+v", out)
	}
	mu.Lock()
	defer mu.Unlock()
	if requestCount != 2 {
		t.Fatalf("model request count = %d, want 2", requestCount)
	}
	if len(retryMessages) != 4 {
		t.Fatalf("retry messages = %d, want original messages plus correction", len(retryMessages))
	}
	retryPrompt, _ := retryMessages[3].(map[string]any)["content"].(string)
	if !strings.Contains(retryPrompt, "不是合法 JSON") || !strings.Contains(retryPrompt, "完整且合法") {
		t.Fatalf("retry prompt does not explain the invalid JSON: %q", retryPrompt)
	}
}

func TestProjectScopeFallsBackForManagedDefaultWorkspaces(t *testing.T) {
	root := filepath.Join(t.TempDir(), "workspaces")
	p := New(nil, nil, nil, "Hi", root)
	managed := filepath.Join(root, "conv_abc")
	if got := p.projectScope(&types.Task{Workspace: managed}); got != "Hi" {
		t.Fatalf("managed default workspace project scope = %q, want fallback Hi", got)
	}
	if got := p.projectScope(&types.Task{Workspace: filepath.Join(t.TempDir(), "notes")}); got != "notes" {
		t.Fatalf("selected workspace project scope = %q, want notes", got)
	}
	if got := p.projectScope(&types.Task{}); got != "Hi" {
		t.Fatalf("empty workspace project scope = %q, want fallback Hi", got)
	}
}

func TestModelPlannerIncludesConversationHistoryAndSkipsCurrentTask(t *testing.T) {
	f := newFixture(t)
	var mu sync.Mutex
	var capturedBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		capturedBody = body
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "cmpl-ctx", "object": "chat.completion", "model": "test-model",
			"choices": []any{map[string]any{
				"index":         0,
				"message":       map[string]any{"role": "assistant", "content": `{"goal":"解释失败原因","steps":[],"direct_response":"因为模型不可用。"}`},
				"finish_reason": "stop",
			}},
		})
	}))
	defer server.Close()
	if _, err := f.models.Save(types.ModelConfigInput{
		Name: "ctx-test", Provider: "openai-compatible", BaseURL: server.URL + "/v1", Model: "test-model",
		APIKey: "sk-ctx-test", IsDefault: true, Temperature: 0.1, MaxTokens: 512,
	}); err != nil {
		t.Fatal(err)
	}
	p := New(f.models, f.mem, f.reg, "Hi", filepath.Join(t.TempDir(), "workspaces"))
	taskObj := &types.Task{ID: "task-2", ConversationID: "conv-1", Title: "为什么", Description: "为什么", Workspace: `D:\Workbench\Hi`}
	history := []types.Message{
		{ID: "m1", ConversationID: "conv-1", Role: "user", Content: "调用codex，做当前项目审查", TaskID: "task-1"},
		{ID: "m2", ConversationID: "conv-1", Role: "assistant", Content: "任务执行失败：gpt-6-luna model_not_found", TaskID: "task-1"},
		{ID: "m3", ConversationID: "conv-1", Role: "user", Content: "为什么", TaskID: "task-2"},
	}
	out, err := p.Plan(context.Background(), task.PlanRequest{Task: taskObj, Messages: history})
	if err != nil {
		t.Fatal(err)
	}
	if out.DirectResponse != "因为模型不可用。" {
		t.Fatalf("direct response = %q", out.DirectResponse)
	}
	mu.Lock()
	defer mu.Unlock()
	msgs, _ := capturedBody["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("messages len = %d", len(msgs))
	}
	userMsg, _ := msgs[1].(map[string]any)["content"].(string)
	if !strings.Contains(userMsg, "当前对话历史") {
		t.Fatalf("user prompt missing history header: %s", userMsg)
	}
	if !strings.Contains(userMsg, "调用codex，做当前项目审查") || !strings.Contains(userMsg, "gpt-6-luna model_not_found") {
		t.Fatalf("user prompt missing prior turns: %s", userMsg)
	}
	// Current task message should not be duplicated inside history section.
	parts := strings.SplitN(userMsg, "当前对话历史", 2)
	if len(parts) == 2 && strings.Contains(parts[1], "[用户] 为什么") {
		t.Fatalf("history section should skip current task message: %s", parts[1])
	}
}

func TestFormatConversationHistoryRespectsLimitsAndOrder(t *testing.T) {
	msgs := []types.Message{
		{Role: "user", Content: "第一条", TaskID: "t1"},
		{Role: "assistant", Content: "第二条", TaskID: "t1"},
		{Role: "user", Content: "第三条", TaskID: "t2"},
		{Role: "assistant", Content: "第四条", TaskID: "t2"},
		{Role: "user", Content: "当前消息", TaskID: "t3"},
	}
	got := formatConversationHistory(msgs, "t3", 2, 1000)
	want := "[用户] 第三条\n[助手] 第四条"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestModelPlannerCarriesDeliverableTimeAndContinuesFromRealEvidence(t *testing.T) {
	f := newFixture(t)
	var mu sync.Mutex
	requests := make([][]byte, 0)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		raw, _ := json.Marshal(body)
		messages, _ := body["messages"].([]any)
		system := ""
		if len(messages) > 0 {
			if first, ok := messages[0].(map[string]any); ok {
				system, _ = first["content"].(string)
			}
		}
		mu.Lock()
		requests = append(requests, raw)
		mu.Unlock()
		content := `{"goal":"完成2016—2025人口变动分析报告","deliverable":{"path":"报告.md","requirements":["覆盖2016—2025年","每个数值给出来源","不得残留占位符"]},"steps":[{"title":"检索统计公报","type":"tool","tool":"web.search","input":{"query":"统计公报 人口"}}]}`
		if strings.Contains(system, "续规划器") {
			content = `{"done":false,"reason":"报告仍是占位模板，需要读取原文后重写","steps":[{"title":"用 web.fetch 读取公报原文","type":"tool","tool":"web.fetch","input":{"url":"https://www.stats.gov.cn/example.html"}},{"title":"回读报告并核验","type":"tool","tool":"filesystem.read","input":{"path":"报告.md"}}]}`
		} else if strings.Contains(system, "结果整理器") {
			content = "最终回复正文"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "cmpl-deliverable", "object": "chat.completion", "model": "test-model",
			"choices": []any{map[string]any{
				"index": 0, "message": map[string]any{"role": "assistant", "content": content}, "finish_reason": "stop",
			}},
		})
	}))
	defer server.Close()
	if _, err := f.models.Save(types.ModelConfigInput{
		Name: "test", Provider: "openai-compatible", BaseURL: server.URL + "/v1", Model: "test-model",
		APIKey: "sk-planner-test", IsDefault: true, Temperature: 0.1, MaxTokens: 512,
	}); err != nil {
		t.Fatal(err)
	}
	p := New(f.models, f.mem, f.reg, "Hi", filepath.Join(t.TempDir(), "workspaces"))
	fixed := time.Date(2026, 12, 31, 17, 0, 0, 0, time.FixedZone("CST", 8*60*60))
	p.now = func() time.Time { return fixed }
	taskObj := &types.Task{
		ID: "task-deliverable", Title: "整理近10年人口变动情况", Description: "整理近10年人口变动情况，给出分析报告",
		Workspace: `D:\Workbench\Hi`,
	}

	planned, err := p.Plan(context.Background(), task.PlanRequest{Task: taskObj})
	if err != nil {
		t.Fatal(err)
	}
	if planned.Plan == nil || planned.Plan.Deliverable == nil ||
		planned.Plan.Deliverable.Path != "报告.md" || len(planned.Plan.Deliverable.Requirements) != 3 {
		t.Fatalf("plan did not preserve the deliverable contract: %+v", planned.Plan)
	}
	mu.Lock()
	planRequest := string(requests[0])
	mu.Unlock()
	for _, want := range []string{
		`\"deliverable\"`, "requirements", "当前时间", "2026-12-31", "web.fetch", "filesystem.read",
	} {
		if !strings.Contains(planRequest, want) {
			t.Fatalf("planning prompt missing %q: %s", want, planRequest)
		}
	}
	for _, forbid := range []string{
		"教育考试院", "example.com/placeholder", "只排 web.search 步骤", "只排 computer.list_windows", "无头浏览器",
	} {
		if strings.Contains(planRequest, forbid) {
			t.Fatalf("planning prompt still contains forbidden/non-generic text %q", forbid)
		}
	}

	taskObj.Plan = planned.Plan
	state := &task.DeliverableState{
		Path: "报告.md", Exists: true, Bytes: 64,
		Content: "# 近10年人口变动分析报告\n{{填}}\n写入规则：请根据检索结果补全。", Placeholders: []string{"{{", "}}", "写入规则："},
	}
	continued, err := p.Continue(context.Background(), task.ContinueRequest{
		Task: taskObj,
		Steps: []types.TaskStep{{
			Title: "检索统计公报", ToolName: "web.search", Status: types.StepCompleted,
			Output: map[string]any{"output": "搜索成功：1 条结果。\n链接：https://www.stats.gov.cn/example.html"},
		}},
		DeliverableState: state, Round: 1, MaxRounds: 6,
	})
	if err != nil {
		t.Fatal(err)
	}
	if continued.Plan == nil || len(continued.Plan.Steps) != 2 ||
		continued.Plan.Steps[0].Tool != "web.fetch" || continued.Plan.Steps[1].Tool != "filesystem.read" ||
		!strings.Contains(continued.DirectResponse, "占位模板") {
		t.Fatalf("continuation outcome unexpected: %+v", continued)
	}
	mu.Lock()
	continueRequest := string(requests[1])
	mu.Unlock()
	for _, want := range []string{
		"续规划器", "交付物实际内容", "{{填}}", "placeholder_markers",
		"https://www.stats.gov.cn/example.html", "web.fetch", "当前时间", "2026-12-31",
	} {
		if !strings.Contains(continueRequest, want) {
			t.Fatalf("continuation prompt missing %q: %s", want, continueRequest)
		}
	}
	for _, forbid := range []string{
		"补齐后要回读核验", "官方索引", "无头浏览器",
	} {
		if strings.Contains(continueRequest, forbid) {
			t.Fatalf("continuation prompt still contains conflicting/non-generic text %q", forbid)
		}
	}

	final, err := p.Finalize(context.Background(), task.FinalizeRequest{
		Task: taskObj, Steps: []types.TaskStep{{
			Title: "检索统计公报", ToolName: "web.search", Status: types.StepCompleted,
			Output: map[string]any{"output": "搜索成功：1 条结果。"},
		}},
		DeliverableState: state, ContinuationReason: "实际文件仍有 {{填}}，未完成",
	})
	if err != nil || final == "" {
		t.Fatalf("finalize = %q err=%v", final, err)
	}
	mu.Lock()
	finalizeRequest := string(requests[2])
	mu.Unlock()
	for _, want := range []string{
		"结果整理器", "交付物契约", "交付物状态摘要", "{{填}}", "实际文件仍有", "任务尚未完成",
		"不得凭", "2026-12-31",
	} {
		if !strings.Contains(finalizeRequest, want) {
			t.Fatalf("finalize prompt missing %q: %s", want, finalizeRequest)
		}
	}
}

func TestContinueRejectsAmbiguousCompletionResponses(t *testing.T) {
	f := newFixture(t)
	var mu sync.Mutex
	call := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		call++
		attempt := call
		mu.Unlock()
		content := `{}`
		if attempt == 2 {
			// "Not done" without any next action is also not a usable
			// continuation verdict (it used to silently finalize).
			content = `{"done":false,"reason":"还没写完","steps":[]}`
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "cmpl-invalid-continuation", "object": "chat.completion", "model": "test-model",
			"choices": []any{map[string]any{
				"index": 0, "message": map[string]any{"role": "assistant", "content": content}, "finish_reason": "stop",
			}},
		})
	}))
	defer server.Close()
	if _, err := f.models.Save(types.ModelConfigInput{
		Name: "test", Provider: "openai-compatible", BaseURL: server.URL + "/v1", Model: "test-model",
		APIKey: "sk-planner-test", IsDefault: true, Temperature: 0.1, MaxTokens: 512,
	}); err != nil {
		t.Fatal(err)
	}
	p := New(f.models, f.mem, f.reg, "Hi", filepath.Join(t.TempDir(), "workspaces"))
	taskObj := &types.Task{
		ID: "task-invalid-continuation", Title: "写报告", Description: "写报告",
		Plan: &types.Plan{Goal: "写报告", Deliverable: &types.Deliverable{Path: "report.md", Requirements: []string{"完整"}}},
	}
	_, err := p.Continue(context.Background(), task.ContinueRequest{
		Task: taskObj, Round: 1, MaxRounds: 6,
		DeliverableState: &task.DeliverableState{Path: "report.md", Exists: false},
	})
	if err == nil || !strings.Contains(err.Error(), "续规划输出无效") {
		t.Fatalf("ambiguous continuation responses must be rejected, got %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if call != 2 {
		t.Fatalf("expected one retry after invalid continuation output, got %d calls", call)
	}
}

func TestRepairRetriesTransientFailureWithCompactContextAndLocalFallback(t *testing.T) {
	f := newFixture(t)
	var mu sync.Mutex
	calls := 0
	requests := make([][]byte, 0)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		raw, _ := json.Marshal(body)
		mu.Lock()
		calls++
		attempt := calls
		requests = append(requests, raw)
		mu.Unlock()
		if attempt == 1 {
			http.Error(w, "temporary upstream timeout", http.StatusGatewayTimeout)
			return
		}
		content := `{"goal":"改用本地计算","steps":[{"title":"用本地脚本计算派生指标","type":"tool","tool":"powershell.run","input":{"command":"1+1"}}]}`
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "cmpl-repair-retry", "object": "chat.completion", "model": "test-model",
			"choices": []any{map[string]any{
				"index": 0, "message": map[string]any{"role": "assistant", "content": content}, "finish_reason": "stop",
			}},
		})
	}))
	defer server.Close()
	if _, err := f.models.Save(types.ModelConfigInput{
		Name: "test", Provider: "openai-compatible", BaseURL: server.URL + "/v1", Model: "test-model",
		APIKey: "sk-planner-test", IsDefault: true, Temperature: 0.1, MaxTokens: 512,
	}); err != nil {
		t.Fatal(err)
	}
	p := New(f.models, f.mem, f.reg, "Hi", filepath.Join(t.TempDir(), "workspaces"))
	completed := make([]types.TaskStep, 0, 12)
	for i := 0; i < 12; i++ {
		completed = append(completed, types.TaskStep{
			ID: "step-" + string(rune('a'+i)), Title: "已完成步骤", ToolName: "web.fetch",
			Status: types.StepCompleted, Output: map[string]any{"output": strings.Repeat("很长的已读网页内容", 300)},
		})
	}
	failed := types.TaskStep{
		ID: "failed-codex-step", Title: "计算派生指标", ToolName: "codex.delegate", Status: types.StepFailed,
		Input: map[string]any{"prompt": "只做算术校验"}, ErrorMessage: "The 'gpt-6-luna' model is not supported",
	}
	out, err := p.Repair(context.Background(), task.FailureAnalysisRequest{
		Task: &types.Task{
			ID: "task-repair", Title: "汇总人口变化", Description: "汇总最近5年人口变化", Workspace: `D:\Workbench\Hi`,
			Plan: &types.Plan{Goal: "生成信息图", Deliverable: &types.Deliverable{Path: "report.html", Requirements: []string{"真实数据"}}},
		},
		FailedStep: failed, Error: failed.ErrorMessage, CompletedSteps: completed,
		RemainingSteps: []types.TaskStep{failed}, SupersededSteps: []types.PlanStep{{Title: "写报告", Tool: "filesystem.write"}},
		RepairRound: 2, MaxRepairRounds: 2,
	})
	if err != nil {
		t.Fatalf("Repair should retry the transient 504 and succeed: %v", err)
	}
	if out.Plan == nil || len(out.Plan.Steps) != 1 || out.Plan.Steps[0].Tool != "powershell.run" {
		t.Fatalf("repair did not propose a local fallback: %+v", out)
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 2 {
		t.Fatalf("repair model calls = %d, want 2 (initial + one retry)", calls)
	}
	rawRequest := string(requests[1])
	if len(rawRequest) >= 25000 {
		t.Fatalf("repair request is still too large (%d bytes) and likely to time out", len(rawRequest))
	}
	if strings.Contains(rawRequest, strings.Repeat("很长的已读网页内容", 100)) {
		t.Fatalf("completed step output was not compacted for repair planning")
	}
	for _, want := range []string{"codex.delegate", "不原样重试", "本地工具", "原交付物契约"} {
		if !strings.Contains(rawRequest, want) {
			t.Fatalf("repair prompt missing %q", want)
		}
	}
	if strings.Contains(rawRequest, "算术核对") {
		t.Fatalf("repair prompt still contains non-generic example")
	}
}

func TestFinalizeContextCompactionSkipsRedundantStepsAndTrimsDeliverable(t *testing.T) {
	steps := []types.TaskStep{
		{
			Title: "列出目录", ToolName: "filesystem.list", Status: types.StepCompleted,
			Output: &types.ToolResult{Success: true, Output: "a.html\nb.txt"},
		},
		{
			Title: "抓取官方通知", ToolName: "web.fetch", Status: types.StepCompleted,
			Output: &types.ToolResult{Success: true, Output: "2027年放假安排：元旦1月1日至3日"},
		},
		{
			Title: "回读交付物", ToolName: "filesystem.read", Status: types.StepCompleted,
			Input:  map[string]any{"path": "report.html"},
			Output: &types.ToolResult{Success: true, Output: "<html>重复全文内容</html>"},
		},
		{
			Title: "空输出步骤", ToolName: "powershell.run", Status: types.StepCompleted,
			Output: &types.ToolResult{Success: true, Output: "   "},
		},
		{
			Title: "脚本摘要", ToolName: "powershell.run", Status: types.StepCompleted,
			Output: &types.ToolResult{Success: true, Output: "OK generated report.html"},
		},
	}
	outputs := selectFinalizeStepOutputs(steps, "report.html")
	if len(outputs) != 2 {
		t.Fatalf("expected only web.fetch and powershell summary, got %d: %+v", len(outputs), outputs)
	}
	if outputs[0]["tool"] != "web.fetch" || outputs[1]["tool"] != "powershell.run" {
		t.Fatalf("unexpected step order or filtering: %+v", outputs)
	}

	state := compactDeliverableStateForFinalize(&task.DeliverableState{
		Path:    "report.html",
		Exists:  true,
		Bytes:   20480,
		Content: strings.Repeat("正文摘要", 400),
	})
	if state == nil || !state.Truncated {
		t.Fatalf("expected finalize deliverable preview to be trimmed: %+v", state)
	}
	if gotLen := len([]rune(state.Content)); gotLen > maxFinalizePreviewRunes+2 {
		t.Fatalf("finalize deliverable preview too long: %d runes", gotLen)
	}
}

func TestPlanWithModelHandlesEmptyContentWithoutEchoingEmptyAssistant(t *testing.T) {
	f := newFixture(t)
	var mu sync.Mutex
	var requests []string
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		requests = append(requests, string(body))
		calls++
		attempt := calls
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if attempt == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"finish_reason": "stop",
					"message":       map[string]any{"role": "assistant", "content": ""},
				}},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": `{"goal":"回复","steps":[],"direct_response":"当前没有图片生成工具"}`},
			}},
		})
	}))
	defer server.Close()
	if _, err := f.models.Save(types.ModelConfigInput{
		Name: "test", Provider: "openai-compatible", BaseURL: server.URL + "/v1",
		Model: "test-model", IsDefault: true, Temperature: 0.1, MaxTokens: 512,
	}); err != nil {
		t.Fatal(err)
	}
	p := New(f.models, f.mem, f.reg, "proj", t.TempDir())
	out, err := p.Plan(context.Background(), task.PlanRequest{
		Task: &types.Task{ID: "t-empty", Title: "生成一个图片", Description: "生成一个图片", Workspace: t.TempDir()},
	})
	if err != nil {
		t.Fatalf("expected second attempt to recover, got error: %v", err)
	}
	if out.DirectResponse != "当前没有图片生成工具" {
		t.Fatalf("unexpected direct response: %+v", out)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(requests))
	}
	var payload struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal([]byte(requests[1]), &payload); err != nil {
		t.Fatal(err)
	}
	for _, msg := range payload.Messages {
		if msg["role"] == "assistant" && strings.TrimSpace(fmt.Sprint(msg["content"])) == "" {
			t.Fatalf("must not echo an empty assistant message on retry: %+v", payload.Messages)
		}
	}
}

func TestTryRepairPlanJSON(t *testing.T) {
	missingDeliverableBrace := `{"goal":"g","deliverable":{"path":"a.html","requirements":["r1"],"steps":[{"title":"s","type":"tool","tool":"web.search","input":{"query":"q"}}],"direct_response":""}`
	fixed, note, ok := tryRepairPlanJSON(missingDeliverableBrace)
	if !ok || !json.Valid([]byte(fixed)) {
		t.Fatalf("expected deliverable missing } repair to succeed, got ok=%v note=%q fixed=%s", ok, note, fixed)
	}

	missingTrailing := `{"goal":"g","steps":[{"title":"s","type":"tool","tool":"web.search","input":{"query":"q"}}],"direct_response":""`
	fixed2, note2, ok2 := tryRepairPlanJSON(missingTrailing)
	if !ok2 || !json.Valid([]byte(fixed2)) {
		t.Fatalf("expected trailing } repair to succeed, got ok=%v note=%q fixed=%s", ok2, note2, fixed2)
	}

	broken := `{"goal":"unterminated`
	if _, _, ok3 := tryRepairPlanJSON(broken); ok3 {
		t.Fatal("must not repair unterminated string JSON")
	}
}

func TestMaxStepsInjectedIntoPrompts(t *testing.T) {
	f := newFixture(t)
	var mu sync.Mutex
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(raw))
		call := len(bodies)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if call == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"finish_reason": "stop",
					"message":       map[string]any{"role": "assistant", "content": `{"goal":"回复","steps":[],"direct_response":"ok"}`},
				}},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": `{"done":true,"reason":"ok","steps":[]}`},
			}},
		})
	}))
	defer server.Close()
	if _, err := f.models.Save(types.ModelConfigInput{
		Name: "test", Provider: "openai-compatible", BaseURL: server.URL + "/v1",
		Model: "test-model", IsDefault: true, Temperature: 0.1, MaxTokens: 512,
	}); err != nil {
		t.Fatal(err)
	}
	p := New(f.models, f.mem, f.reg, "proj", t.TempDir())
	if _, err := p.Plan(context.Background(), task.PlanRequest{
		Task:     &types.Task{ID: "t-max", Title: "测试", Description: "测试最大步骤数", Workspace: t.TempDir()},
		MaxSteps: 35,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Continue(context.Background(), task.ContinueRequest{
		Task:      &types.Task{ID: "t-max", Title: "测试", Description: "测试最大步骤数", Workspace: t.TempDir()},
		Steps:     []types.TaskStep{{ID: "s1", Title: "步骤1"}, {ID: "s2", Title: "步骤2"}},
		Round:     1,
		MaxRounds: 3,
		MaxSteps:  35,
	}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(bodies))
	}
	if !strings.Contains(bodies[0], "最多 35 步") {
		t.Fatalf("expected plan prompt to contain configured max steps, got: %s", bodies[0])
	}
	if strings.Contains(bodies[1], "总步骤上限 35 步") {
		t.Fatalf("expected step budget not to be duplicated in system prompt, got: %s", bodies[1])
	}
	if !strings.Contains(bodies[1], "步骤预算：已执行 2/35 步，本轮最多还可追加 33 步。") {
		t.Fatalf("expected continue user prompt to contain step budget, got: %s", bodies[1])
	}
}

func TestIdentityPromptInjectedInPlanAndFinalize(t *testing.T) {
	f := newFixture(t)
	var mu sync.Mutex
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(raw))
		callIdx := len(bodies)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		content := `{"goal":"回答身份","steps":[],"direct_response":"我是呦呦（YOUYOU）。"}`
		if callIdx > 1 {
			content = "我是呦呦（YOUYOU）。"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": content},
			}},
		})
	}))
	defer server.Close()
	if _, err := f.models.Save(types.ModelConfigInput{
		Name: "test", Provider: "openai-compatible", BaseURL: server.URL + "/v1",
		Model: "test-model", IsDefault: true, Temperature: 0.1, MaxTokens: 512,
	}); err != nil {
		t.Fatal(err)
	}
	p := New(f.models, f.mem, f.reg, "proj", t.TempDir())
	if _, err := p.Plan(context.Background(), task.PlanRequest{
		Task: &types.Task{ID: "t-id", Title: "你是谁", Description: "你的中文名和意义是什么", Workspace: t.TempDir()},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Finalize(context.Background(), task.FinalizeRequest{
		Task: &types.Task{ID: "t-id", Title: "你是谁", Description: "你的中文名和意义是什么", Workspace: t.TempDir()},
	}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(bodies))
	}
	for i, body := range bodies {
		for _, want := range []string{"呦呦", "YOUYOU", "诗经·小雅·鹿鸣", "有所呼，应有所应。始于鹿鸣，终于行动。"} {
			if !strings.Contains(body, want) {
				t.Fatalf("request %d missing identity text %q", i, want)
			}
		}
	}
}

func TestStripPlaceholderWebFetchSteps(t *testing.T) {
	steps := []types.PlanStep{
		{Title: "search", Type: "tool", Tool: "web.search", Input: map[string]any{"query": "芯片制造流程"}},
		{Title: "placeholder", Type: "tool", Tool: "web.fetch", Input: map[string]any{"url": "https://example.com/placeholder"}},
		{Title: "empty", Type: "tool", Tool: "web.fetch", Input: map[string]any{"url": "   "}},
		{Title: "example-org", Type: "tool", Tool: "web.fetch", Input: map[string]any{"url": "https://www.example.org/page"}},
		{Title: "real", Type: "tool", Tool: "web.fetch", Input: map[string]any{"url": "https://zh.wikipedia.org/wiki/IC"}},
	}
	got := stripPlaceholderWebFetchSteps(steps)
	if len(got) != 2 {
		t.Fatalf("expected 2 steps kept, got %d: %+v", len(got), got)
	}
	if got[0].Tool != "web.search" || got[1].Input["url"] != "https://zh.wikipedia.org/wiki/IC" {
		t.Fatalf("unexpected kept steps: %+v", got)
	}

	// Without web.search, do not drop standalone web.fetch steps.
	standalone := []types.PlanStep{
		{Title: "fetch", Type: "tool", Tool: "web.fetch", Input: map[string]any{"url": "https://example.com/placeholder"}},
	}
	if got := stripPlaceholderWebFetchSteps(standalone); len(got) != 1 {
		t.Fatalf("expected standalone step preserved, got %+v", got)
	}
}
