package scheduler

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	event "github.com/snowtraces/youyou/internal/bus"
	"github.com/snowtraces/youyou/internal/storage"
	"github.com/snowtraces/youyou/internal/task"
	"github.com/snowtraces/youyou/pkg/events"
	"github.com/snowtraces/youyou/pkg/types"
)

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Set(t time.Time) {
	c.mu.Lock()
	c.now = t
	c.mu.Unlock()
}

type createdTask struct {
	input task.CreateTaskInput
	task  *types.Task
}

type fakeCreator struct {
	mu    sync.Mutex
	items []createdTask
}

func (f *fakeCreator) CreateTask(input task.CreateTaskInput) (*types.Task, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := fmt.Sprintf("task-%d", len(f.items)+1)
	t := &types.Task{ID: id, Title: input.Title, Description: input.Description, Status: types.TaskPending, Source: input.Source, TaskType: input.TaskType}
	f.items = append(f.items, createdTask{input: input, task: t})
	return t, nil
}

func (f *fakeCreator) snapshot() []createdTask {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]createdTask(nil), f.items...)
}

type schedulerHarness struct {
	store   *storage.Store
	creator *fakeCreator
	service *Service
	clock   *testClock
	bus     *event.Bus
}

func newSchedulerHarness(t *testing.T, start time.Time) *schedulerHarness {
	t.Helper()
	store, err := storage.Open(filepath.Join(t.TempDir(), "sched.db"))
	if err != nil {
		t.Fatal(err)
	}
	creator := &fakeCreator{}
	clock := &testClock{now: start}
	bus := event.NewBus()
	svc := NewService(store, creator, bus, nil)
	svc.SetClock(clock.Now)
	svc.gracePeriod = 2 * time.Second
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = svc.Stop(ctx)
		_ = store.Close()
	})
	return &schedulerHarness{store: store, creator: creator, service: svc, clock: clock, bus: bus}
}

func mustTime(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func TestNextOccurrenceRules(t *testing.T) {
	daily := types.ScheduleJob{ScheduleType: types.ScheduleDaily, TimeOfDay: "09:30", Timezone: "UTC"}
	next, err := NextOccurrence(daily, mustTime(t, "2026-01-01T08:00:00Z"))
	if err != nil || next.Format(time.RFC3339) != "2026-01-01T09:30:00Z" {
		t.Fatalf("daily before: %v err=%v", next, err)
	}
	next, _ = NextOccurrence(daily, mustTime(t, "2026-01-01T10:00:00Z"))
	if next.Format(time.RFC3339) != "2026-01-02T09:30:00Z" {
		t.Fatalf("daily after: %v", next)
	}
	weekly := types.ScheduleJob{ScheduleType: types.ScheduleWeekly, TimeOfDay: "09:00", Weekday: int(time.Monday), Timezone: "UTC"}
	next, _ = NextOccurrence(weekly, mustTime(t, "2026-01-01T10:00:00Z")) // Thursday
	if next.Format(time.RFC3339) != "2026-01-05T09:00:00Z" {
		t.Fatalf("weekly: %v", next)
	}
	interval := types.ScheduleJob{ScheduleType: types.ScheduleInterval, IntervalSeconds: 60, Timezone: "UTC"}
	next, _ = NextOccurrence(interval, mustTime(t, "2026-01-01T10:00:00Z"))
	if next.Format(time.RFC3339) != "2026-01-01T10:01:00Z" {
		t.Fatalf("interval: %v", next)
	}
	once := types.ScheduleJob{ScheduleType: types.ScheduleOnce, RunAt: mustTime(t, "2026-01-02T00:00:00Z").UnixMilli(), Timezone: "UTC"}
	next, _ = NextOccurrence(once, mustTime(t, "2026-01-01T00:00:00Z"))
	if next.UnixMilli() != once.RunAt {
		t.Fatalf("once: %v", next)
	}
	next, _ = NextOccurrence(once, mustTime(t, "2026-01-03T00:00:00Z"))
	if !next.IsZero() {
		t.Fatalf("spent once should be zero, got %v", next)
	}
}

func TestIANATimezoneLoadsInProductionBuild(t *testing.T) {
	if _, err := loadLocation("Asia/Shanghai"); err != nil {
		t.Fatalf("IANA timezone must be available in the embedded binary: %v", err)
	}
	job := types.ScheduleJob{ScheduleType: types.ScheduleDaily, TimeOfDay: "09:00", Timezone: "Asia/Shanghai"}
	next, err := NextOccurrence(job, mustTime(t, "2026-01-01T00:00:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	if next.Format(time.RFC3339) != "2026-01-01T09:00:00+08:00" {
		t.Fatalf("Asia/Shanghai next = %v", next.Format(time.RFC3339))
	}
}

func TestCreateUpdateEnableDisableValidation(t *testing.T) {
	now := mustTime(t, "2026-01-01T08:00:00Z")
	h := newSchedulerHarness(t, now)
	job, err := h.service.CreateJob(types.ScheduleInput{
		Name: "晨报", Prompt: "整理昨晚的构建状态", ScheduleType: types.ScheduleDaily,
		TimeOfDay: "09:00", Timezone: "UTC", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if job.NextRunAt != mustTime(t, "2026-01-01T09:00:00Z").UnixMilli() || job.CatchupPolicy != types.CatchupSkip {
		t.Fatalf("created job = %+v", job)
	}
	disabled, err := h.service.SetEnabled(job.ID, false)
	if err != nil || disabled.Enabled || disabled.NextRunAt != 0 {
		t.Fatalf("disable failed: %+v err=%v", disabled, err)
	}
	enabled, err := h.service.SetEnabled(job.ID, true)
	if err != nil || !enabled.Enabled || enabled.NextRunAt != job.NextRunAt {
		t.Fatalf("enable failed: %+v err=%v", enabled, err)
	}
	updated, err := h.service.UpdateJob(types.ScheduleInput{
		ID: job.ID, Name: "周末晨报", Prompt: "新内容", ScheduleType: types.ScheduleWeekly,
		TimeOfDay: "10:00", Weekday: int(time.Saturday), Timezone: "UTC", Enabled: true,
	})
	if err != nil || updated.Name != "周末晨报" || updated.ScheduleType != types.ScheduleWeekly {
		t.Fatalf("update failed: %+v err=%v", updated, err)
	}
	if updated.NextRunAt != mustTime(t, "2026-01-03T10:00:00Z").UnixMilli() {
		t.Fatalf("weekly next = %v", time.UnixMilli(updated.NextRunAt))
	}
	invalid := []types.ScheduleInput{
		{Name: "", Prompt: "x", ScheduleType: types.ScheduleDaily, TimeOfDay: "09:00"},
		{Name: "x", Prompt: "x", ScheduleType: types.ScheduleDaily, TimeOfDay: "25:00"},
		{Name: "x", Prompt: "x", ScheduleType: types.ScheduleWeekly, TimeOfDay: "09:00", Weekday: 8},
		{Name: "x", Prompt: "x", ScheduleType: types.ScheduleInterval, IntervalSeconds: 0},
		{Name: "x", Prompt: "x", ScheduleType: types.ScheduleOnce, RunAt: now.Add(-time.Minute).UnixMilli()},
		{Name: "x", Prompt: "x", ScheduleType: types.ScheduleDaily, TimeOfDay: "09:00", Timezone: "Bad/Zone"},
	}
	for i, input := range invalid {
		if _, err := h.service.CreateJob(input); err == nil {
			t.Errorf("invalid input %d accepted", i)
		}
	}
	if err := h.service.DeleteJob(job.ID); err != nil {
		t.Fatal(err)
	}
}

func TestDueDailyJobTriggersTaskAndAdvances(t *testing.T) {
	start := mustTime(t, "2026-01-01T08:00:00Z")
	h := newSchedulerHarness(t, start)
	job, err := h.service.CreateJob(types.ScheduleInput{
		Name: "每日构建检查", Prompt: "检查构建", ScheduleType: types.ScheduleDaily,
		TimeOfDay: "09:00", Timezone: "UTC", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := h.service.RunDue(); err != nil || n != 0 {
		t.Fatalf("not due yet: n=%d err=%v", n, err)
	}
	h.clock.Set(mustTime(t, "2026-01-01T09:00:00.100Z"))
	n, err := h.service.RunDue()
	if err != nil || n != 1 {
		t.Fatalf("due run: n=%d err=%v", n, err)
	}
	tasks := h.creator.snapshot()
	if len(tasks) != 1 || tasks[0].input.Title != "每日构建检查" || tasks[0].input.Source != "schedule:"+job.ID {
		t.Fatalf("created tasks = %+v", tasks)
	}
	after, _ := h.service.GetJob(job.ID)
	if after.NextRunAt != mustTime(t, "2026-01-02T09:00:00Z").UnixMilli() {
		t.Fatalf("next run = %v", time.UnixMilli(after.NextRunAt))
	}
	if after.LastRunAt != h.clock.Now().UnixMilli() {
		t.Fatalf("last_run_at = %d", after.LastRunAt)
	}
	runs, _ := h.service.ListRuns(job.ID, 10)
	if len(runs) != 1 || runs[0].Status != "triggered" || runs[0].TaskID != tasks[0].task.ID {
		t.Fatalf("runs = %+v", runs)
	}
	if n, _ := h.service.RunDue(); n != 0 {
		t.Fatalf("same occurrence triggered twice: %d", n)
	}
}

func setupMissed(t *testing.T, policy string) (*schedulerHarness, *types.ScheduleJob) {
	t.Helper()
	h := newSchedulerHarness(t, mustTime(t, "2026-01-01T08:00:00Z"))
	job, err := h.service.CreateJob(types.ScheduleInput{
		Name: "错过测试", Prompt: "x", ScheduleType: types.ScheduleDaily, TimeOfDay: "09:00",
		Timezone: "UTC", CatchupPolicy: policy, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.clock.Set(mustTime(t, "2026-01-04T10:00:00Z"))
	return h, job
}

func TestMissedSkipPolicy(t *testing.T) {
	h, job := setupMissed(t, types.CatchupSkip)
	n, err := h.service.RunDue()
	if err != nil || n != 0 {
		t.Fatalf("skip: n=%d err=%v", n, err)
	}
	if len(h.creator.snapshot()) != 0 {
		t.Fatal("skip policy created tasks")
	}
	runs, _ := h.service.ListRuns(job.ID, 10)
	if len(runs) != 4 {
		t.Fatalf("expected 4 skipped records, got %d: %+v", len(runs), runs)
	}
	for _, run := range runs {
		if run.Status != "skipped" || run.TaskID != "" {
			t.Fatalf("run = %+v", run)
		}
	}
	after, _ := h.service.GetJob(job.ID)
	if after.NextRunAt != mustTime(t, "2026-01-05T09:00:00Z").UnixMilli() {
		t.Fatalf("next after skip = %v", time.UnixMilli(after.NextRunAt))
	}
}

func TestMissedLatestPolicy(t *testing.T) {
	h, job := setupMissed(t, types.CatchupLatest)
	n, err := h.service.RunDue()
	if err != nil || n != 1 {
		t.Fatalf("latest: n=%d err=%v", n, err)
	}
	runs, _ := h.service.ListRuns(job.ID, 10)
	triggered, skipped := 0, 0
	for _, run := range runs {
		switch run.Status {
		case "triggered":
			triggered++
			if run.ScheduledFor != mustTime(t, "2026-01-04T09:00:00Z").UnixMilli() {
				t.Fatalf("latest triggered wrong occurrence: %+v", run)
			}
		case "skipped":
			skipped++
		}
	}
	if triggered != 1 || skipped != 3 {
		t.Fatalf("triggered=%d skipped=%d", triggered, skipped)
	}
	after, _ := h.service.GetJob(job.ID)
	if after.NextRunAt != mustTime(t, "2026-01-05T09:00:00Z").UnixMilli() {
		t.Fatalf("next = %v", time.UnixMilli(after.NextRunAt))
	}
}

func TestMissedAllPolicy(t *testing.T) {
	h, job := setupMissed(t, types.CatchupAll)
	n, err := h.service.RunDue()
	if err != nil || n != 4 {
		t.Fatalf("all: n=%d err=%v", n, err)
	}
	tasks := h.creator.snapshot()
	if len(tasks) != 4 {
		t.Fatalf("expected 4 catch-up tasks, got %d", len(tasks))
	}
	runs, _ := h.service.ListRuns(job.ID, 10)
	if len(runs) != 4 {
		t.Fatalf("runs = %+v", runs)
	}
	for _, run := range runs {
		if run.Status != "triggered" {
			t.Fatalf("run = %+v", run)
		}
	}
	after, _ := h.service.GetJob(job.ID)
	if after.NextRunAt != mustTime(t, "2026-01-05T09:00:00Z").UnixMilli() {
		t.Fatalf("next = %v", time.UnixMilli(after.NextRunAt))
	}
}

func TestRunNowDoesNotMoveNextRun(t *testing.T) {
	h, job := setupMissed(t, types.CatchupSkip)
	run, err := h.service.RunNow(job.ID)
	if err != nil || run.TriggerType != "manual" || run.Status != "triggered" {
		t.Fatalf("run now = %+v err=%v", run, err)
	}
	after, _ := h.service.GetJob(job.ID)
	if after.NextRunAt != job.NextRunAt {
		t.Fatalf("manual run moved next_run_at: %d -> %d", job.NextRunAt, after.NextRunAt)
	}
}

func TestRunCompletionUpdatesRunHistory(t *testing.T) {
	h, job := setupMissed(t, types.CatchupLatest)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := h.service.Start(ctx); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(h.creator.snapshot()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	tasks := h.creator.snapshot()
	if len(tasks) == 0 {
		t.Fatal("scheduled task not created by background loop")
	}
	h.bus.Publish(events.New("task.completed", tasks[0].task.ID, "", nil))
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		runs, _ := h.service.ListRuns(job.ID, 10)
		for _, run := range runs {
			if run.TaskID == tasks[0].task.ID && run.Status == "completed" {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("run status was not updated to completed")
}
