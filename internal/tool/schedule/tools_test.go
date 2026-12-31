package schedule

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/snowtraces/youyou/internal/scheduler"
	"github.com/snowtraces/youyou/internal/storage"
	"github.com/snowtraces/youyou/internal/task"
	"github.com/snowtraces/youyou/pkg/types"
)

type fakeCreator struct{}

func (fakeCreator) CreateTask(input task.CreateTaskInput) (*types.Task, error) {
	return &types.Task{ID: types.NewID("task"), Title: input.Title, Status: types.TaskPending, Source: input.Source}, nil
}

func setup(t *testing.T) (map[string]*Adapter, *scheduler.Service) {
	t.Helper()
	store, err := storage.Open(filepath.Join(t.TempDir(), "schedule-tools.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc := scheduler.NewService(store, fakeCreator{}, nil, nil)
	adapters := map[string]*Adapter{}
	for _, adapter := range NewAll(func() *scheduler.Service { return svc }) {
		adapters[adapter.Name()] = adapter
	}
	return adapters, svc
}

func callTool(t *testing.T, adapter *Adapter, input any) *types.ToolResult {
	t.Helper()
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	result, err := adapter.Execute(context.Background(), raw)
	if err != nil {
		t.Fatalf("%s returned Go error: %v", adapter.Name(), err)
	}
	return result
}

func TestScheduleToolsCreateListToggleDelete(t *testing.T) {
	adapters, svc := setup(t)
	created := callTool(t, adapters["schedule.create"], map[string]any{
		"name": "每日知识库简报", "prompt": "汇总最近 24 小时新增记忆和未完成事项",
		"schedule_type": "daily", "time_of_day": "09:00", "timezone": "UTC",
	})
	if !created.Success || !strings.Contains(created.Output, "每日知识库简报") {
		t.Fatalf("create result = %+v", created)
	}
	jobs, err := svc.ListJobs()
	if err != nil || len(jobs) != 1 {
		t.Fatalf("jobs = %+v err=%v", jobs, err)
	}
	job := jobs[0]
	if job.ScheduleType != types.ScheduleDaily || job.TimeOfDay != "09:00" || job.NextRunAt == 0 || !job.Enabled {
		t.Fatalf("created job = %+v", job)
	}
	listed := callTool(t, adapters["schedule.list"], map[string]any{})
	if !listed.Success || !strings.Contains(listed.Output, job.ID) || !strings.Contains(listed.Output, "每天 09:00") {
		t.Fatalf("list result = %+v", listed)
	}
	disabled := callTool(t, adapters["schedule.set_enabled"], map[string]any{"id": job.ID, "enabled": false})
	if !disabled.Success {
		t.Fatalf("disable result = %+v", disabled)
	}
	jobs, _ = svc.ListJobs()
	if jobs[0].Enabled || jobs[0].NextRunAt != 0 {
		t.Fatalf("disabled job = %+v", jobs[0])
	}
	enabled := callTool(t, adapters["schedule.set_enabled"], map[string]any{"id": job.ID, "enabled": true})
	if !enabled.Success {
		t.Fatalf("enable result = %+v", enabled)
	}
	deleted := callTool(t, adapters["schedule.delete"], map[string]any{"id": job.ID})
	if !deleted.Success {
		t.Fatalf("delete result = %+v", deleted)
	}
	if jobs, _ := svc.ListJobs(); len(jobs) != 0 {
		t.Fatalf("jobs after delete = %+v", jobs)
	}
}

func TestScheduleToolsAcceptRFC3339OnceAndRejectInvalid(t *testing.T) {
	adapters, _ := setup(t)
	runAt := time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)
	created := callTool(t, adapters["schedule.create"], map[string]any{
		"name": "一次性提醒", "prompt": "提醒我", "schedule_type": "once", "run_at": runAt, "timezone": "UTC",
	})
	if !created.Success || !strings.Contains(created.Output, "单次") {
		t.Fatalf("once create = %+v", created)
	}
	invalid := callTool(t, adapters["schedule.create"], map[string]any{
		"name": "bad", "prompt": "x", "schedule_type": "daily", "time_of_day": "25:99",
	})
	if invalid.Success {
		t.Fatalf("invalid schedule should fail: %+v", invalid)
	}
	badTime := callTool(t, adapters["schedule.create"], map[string]any{
		"name": "bad", "prompt": "x", "schedule_type": "once", "run_at": "not-a-time",
	})
	if badTime.Success {
		t.Fatalf("invalid run_at should fail: %+v", badTime)
	}
}
