package records

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/snowtraces/youyou/pkg/types"
)

type fakeMemory struct {
	items  []types.Memory
	filter types.MemoryFilter
}

func (f *fakeMemory) Search(filter types.MemoryFilter) ([]types.Memory, error) {
	f.filter = filter
	return append([]types.Memory(nil), f.items...), nil
}

type fakeTasks struct {
	items []types.Task
}

func (f *fakeTasks) ListTasks(limit int, _ []types.TaskStatus, _ string) ([]types.Task, error) {
	if limit > 0 && len(f.items) > limit {
		return append([]types.Task(nil), f.items[:limit]...), nil
	}
	return append([]types.Task(nil), f.items...), nil
}

func callRecords(t *testing.T, a *Adapter, input any) *types.ToolResult {
	t.Helper()
	raw, _ := json.Marshal(input)
	res, err := a.Execute(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestMemoryListFiltersSinceAndLimit(t *testing.T) {
	now := time.Now().UnixMilli()
	fake := &fakeMemory{items: []types.Memory{
		{ID: "new", Title: "新记忆", Content: "今天新增", CreatedAt: now - 1000},
		{ID: "old", Title: "旧记忆", Content: "很久以前", CreatedAt: now - 72*3600*1000},
		{ID: "new2", Title: "另一条新记忆", Content: "刚刚", CreatedAt: now - 2000},
	}}
	a := NewMemoryList(fake)
	res := callRecords(t, a, map[string]any{"since_hours": 24, "limit": 1, "query": "记忆", "status": "all"})
	if !res.Success || !strings.Contains(res.Output, `"count":1`) || strings.Contains(res.Output, `"old"`) {
		t.Fatalf("memory list output = %+v", res)
	}
	if fake.filter.Status != "all" || fake.filter.Limit != 100 || fake.filter.Query != "记忆" {
		t.Fatalf("filter = %+v", fake.filter)
	}
}

func TestTaskListDefaultsToUnfinishedAndSupportsAll(t *testing.T) {
	now := time.Now().UnixMilli()
	fake := &fakeTasks{items: []types.Task{
		{ID: "running", Title: "待处理", Status: types.TaskRunning, UpdatedAt: now},
		{ID: "done", Title: "已完成", Status: types.TaskCompleted, UpdatedAt: now, Result: &types.TaskResult{Content: strings.Repeat("结果", 200)}},
		{ID: "failed", Title: "失败", Status: types.TaskFailed, ErrorMessage: "boom", UpdatedAt: now - 48*3600*1000},
	}}
	a := NewTaskList(fake)
	res := callRecords(t, a, map[string]any{})
	if !res.Success || !strings.Contains(res.Output, `"running"`) || strings.Contains(res.Output, `"done"`) || strings.Contains(res.Output, `"failed"`) {
		t.Fatalf("default unfinished list = %+v", res)
	}
	res = callRecords(t, a, map[string]any{"unfinished_only": false, "since_hours": 24, "limit": 5})
	if !res.Success || !strings.Contains(res.Output, `"done"`) || !strings.Contains(res.Output, `"running"`) || strings.Contains(res.Output, `"failed"`) {
		t.Fatalf("recent all list = %+v", res)
	}
	var decoded struct {
		Count int            `json:"count"`
		Tasks []taskListItem `json:"tasks"`
	}
	if err := json.Unmarshal([]byte(res.Output), &decoded); err != nil || decoded.Count != 2 {
		t.Fatalf("decoded = %+v err=%v output=%s", decoded, err, res.Output)
	}
	for _, item := range decoded.Tasks {
		if len([]rune(item.ResultPreview)) > 301 {
			t.Fatalf("result preview not bounded: %d", len([]rune(item.ResultPreview)))
		}
	}
}
