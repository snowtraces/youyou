// Package scheduler implements the persistent in-process scheduler described in
// TDD section 8. It supports one-time, daily, weekly and fixed-interval jobs with
// explicit missed-run policies and durable run history.
package scheduler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // Windows production binaries have no system IANA tz database; embed it for Asia/Shanghai etc.

	event "github.com/snowtraces/youyou/internal/bus"
	"github.com/snowtraces/youyou/internal/storage"
	"github.com/snowtraces/youyou/internal/task"
	"github.com/snowtraces/youyou/pkg/events"
	"github.com/snowtraces/youyou/pkg/types"
)

const (
	defaultGracePeriod = 2 * time.Second
	maxCatchupTriggers = 200
)

type TaskCreator interface {
	CreateTask(input task.CreateTaskInput) (*types.Task, error)
}

type Service struct {
	store   *storage.Store
	tasks   TaskCreator
	bus     *event.Bus
	logger  *slog.Logger
	storeMu sync.Mutex // serialises RunDue and CRUD-triggered mutations

	ctx    context.Context
	cancel context.CancelFunc
	wake   chan struct{}
	sub    func()
	wg     sync.WaitGroup

	now          func() time.Time
	tickInterval time.Duration
	gracePeriod  time.Duration
}

func NewService(store *storage.Store, tasks TaskCreator, bus *event.Bus, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Service{
		store: store, tasks: tasks, bus: bus, logger: logger, wake: make(chan struct{}, 1),
		now: time.Now, tickInterval: time.Second, gracePeriod: defaultGracePeriod,
	}
}

func (s *Service) SetClock(now func() time.Time) { s.now = now }

func (s *Service) Start(ctx context.Context) error {
	s.ctx, s.cancel = context.WithCancel(ctx)
	if s.bus != nil {
		ch, cancel := s.bus.Subscribe(256)
		s.sub = cancel
		s.wg.Add(1)
		go s.watchTaskEvents(ch)
	}
	s.wg.Add(1)
	go s.loop()
	s.Wake()
	return nil
}

func (s *Service) Stop(ctx context.Context) error {
	if s.cancel != nil {
		s.cancel()
	}
	if s.sub != nil {
		s.sub()
	}
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Service) loop() {
	defer s.wg.Done()
	ticker := time.NewTicker(s.tickInterval)
	defer ticker.Stop()
	for {
		if _, err := s.RunDue(); err != nil {
			s.logger.Error("scheduler tick failed", "error", err)
		}
		select {
		case <-s.ctx.Done():
			return
		case <-s.wake:
		case <-ticker.C:
		}
	}
}

func (s *Service) watchTaskEvents(ch <-chan events.Event) {
	defer s.wg.Done()
	statusByEvent := map[string]string{
		"task.completed": "completed", "task.failed": "failed", "task.cancelled": "cancelled",
	}
	for ev := range ch {
		status, ok := statusByEvent[ev.Type]
		if !ok || ev.TaskID == "" {
			continue
		}
		if err := s.store.UpdateScheduleRunStatus(ev.TaskID, status); err != nil {
			s.logger.Warn("update schedule run status failed", "task_id", ev.TaskID, "error", err)
			continue
		}
		if s.bus != nil {
			s.bus.Publish(events.New(events.TypeScheduleRunUpdated, ev.TaskID, "", map[string]any{"status": status}))
		}
	}
}

func parseTimeOfDay(value string) (hour, minute int, err error) {
	parts := strings.Split(strings.TrimSpace(value), ":")
	if len(parts) != 2 {
		return 0, 0, errors.New("时间格式应为 HH:MM")
	}
	hour, err = strconv.Atoi(parts[0])
	if err != nil || hour < 0 || hour > 23 {
		return 0, 0, errors.New("小时必须在 00-23 之间")
	}
	minute, err = strconv.Atoi(parts[1])
	if err != nil || minute < 0 || minute > 59 {
		return 0, 0, errors.New("分钟必须在 00-59 之间")
	}
	return hour, minute, nil
}

func loadLocation(name string) (*time.Location, error) {
	name = strings.TrimSpace(name)
	if name == "" || strings.EqualFold(name, "local") {
		return time.Local, nil
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("无效时区 %q: %w", name, err)
	}
	return loc, nil
}

// NextOccurrence computes the first run strictly after the supplied instant.
// A zero time means the schedule has no future occurrence (a spent one-shot).
func NextOccurrence(job types.ScheduleJob, after time.Time) (time.Time, error) {
	loc, err := loadLocation(job.Timezone)
	if err != nil {
		return time.Time{}, err
	}
	localAfter := after.In(loc)
	switch job.ScheduleType {
	case types.ScheduleOnce:
		if job.RunAt <= 0 || job.RunAt <= after.UnixMilli() {
			return time.Time{}, nil
		}
		return time.UnixMilli(job.RunAt).In(loc), nil
	case types.ScheduleInterval:
		if job.IntervalSeconds <= 0 {
			return time.Time{}, errors.New("固定间隔必须大于 0 秒")
		}
		if job.RunAt > after.UnixMilli() {
			return time.UnixMilli(job.RunAt).In(loc), nil
		}
		return after.Add(time.Duration(job.IntervalSeconds) * time.Second).In(loc), nil
	case types.ScheduleDaily:
		hour, minute, err := parseTimeOfDay(job.TimeOfDay)
		if err != nil {
			return time.Time{}, err
		}
		candidate := time.Date(localAfter.Year(), localAfter.Month(), localAfter.Day(), hour, minute, 0, 0, loc)
		if !candidate.After(after) {
			candidate = time.Date(localAfter.Year(), localAfter.Month(), localAfter.Day()+1, hour, minute, 0, 0, loc)
		}
		return candidate, nil
	case types.ScheduleWeekly:
		if job.Weekday < 0 || job.Weekday > 6 {
			return time.Time{}, errors.New("星期必须在 0（周日）到 6（周六）之间")
		}
		hour, minute, err := parseTimeOfDay(job.TimeOfDay)
		if err != nil {
			return time.Time{}, err
		}
		delta := (job.Weekday - int(localAfter.Weekday()) + 7) % 7
		candidate := time.Date(localAfter.Year(), localAfter.Month(), localAfter.Day()+delta, hour, minute, 0, 0, loc)
		if !candidate.After(after) {
			candidate = time.Date(localAfter.Year(), localAfter.Month(), localAfter.Day()+delta+7, hour, minute, 0, 0, loc)
		}
		return candidate, nil
	default:
		return time.Time{}, fmt.Errorf("不支持的调度类型 %q", job.ScheduleType)
	}
}

func validateSchedule(input types.ScheduleInput) error {
	if strings.TrimSpace(input.Name) == "" {
		return errors.New("定时任务名称不能为空")
	}
	if strings.TrimSpace(input.Prompt) == "" {
		return errors.New("定时任务执行内容不能为空")
	}
	if _, err := loadLocation(input.Timezone); err != nil {
		return err
	}
	switch input.CatchupPolicy {
	case "", types.CatchupAll, types.CatchupSkip, types.CatchupLatest:
	default:
		return fmt.Errorf("无效的错过补执行策略 %q", input.CatchupPolicy)
	}
	switch input.ScheduleType {
	case types.ScheduleOnce:
		if input.RunAt <= 0 {
			return errors.New("单次任务必须设置执行时间")
		}
	case types.ScheduleDaily:
		if _, _, err := parseTimeOfDay(input.TimeOfDay); err != nil {
			return err
		}
	case types.ScheduleWeekly:
		if input.Weekday < 0 || input.Weekday > 6 {
			return errors.New("星期必须在 0（周日）到 6（周六）之间")
		}
		if _, _, err := parseTimeOfDay(input.TimeOfDay); err != nil {
			return err
		}
	case types.ScheduleInterval:
		if input.IntervalSeconds <= 0 {
			return errors.New("固定间隔必须大于 0 秒")
		}
	default:
		return fmt.Errorf("不支持的调度类型 %q", input.ScheduleType)
	}
	return nil
}

func normalizeInput(input types.ScheduleInput) types.ScheduleInput {
	input.Name = strings.TrimSpace(input.Name)
	input.Prompt = strings.TrimSpace(input.Prompt)
	if strings.TrimSpace(input.Timezone) == "" {
		input.Timezone = "Local"
	}
	if input.CatchupPolicy == "" {
		input.CatchupPolicy = types.CatchupSkip
	}
	return input
}

func (s *Service) CreateJob(input types.ScheduleInput) (*types.ScheduleJob, error) {
	input = normalizeInput(input)
	if err := validateSchedule(input); err != nil {
		return nil, err
	}
	now := s.now()
	if input.ScheduleType == types.ScheduleOnce && input.RunAt <= now.UnixMilli() {
		return nil, errors.New("单次任务的执行时间必须晚于当前时间")
	}
	job := &types.ScheduleJob{
		ID: types.NewID("job"), Name: input.Name, Prompt: input.Prompt, ScheduleType: input.ScheduleType,
		RunAt: input.RunAt, TimeOfDay: input.TimeOfDay, Weekday: input.Weekday, IntervalSeconds: input.IntervalSeconds,
		Timezone: input.Timezone, CatchupPolicy: input.CatchupPolicy, Enabled: input.Enabled,
		CreatedAt: now.UnixMilli(), UpdatedAt: now.UnixMilli(),
	}
	if job.Enabled {
		next, err := NextOccurrence(*job, now)
		if err != nil {
			return nil, err
		}
		if next.IsZero() {
			return nil, errors.New("计划没有未来执行时间")
		}
		job.NextRunAt = next.UnixMilli()
	}
	if err := s.store.CreateJob(job); err != nil {
		return nil, err
	}
	s.Wake()
	return job, nil
}

func (s *Service) UpdateJob(input types.ScheduleInput) (*types.ScheduleJob, error) {
	if strings.TrimSpace(input.ID) == "" {
		return nil, errors.New("定时任务 ID 不能为空")
	}
	existing, err := s.store.GetJob(input.ID)
	if err != nil {
		return nil, err
	}
	input = normalizeInput(input)
	if err := validateSchedule(input); err != nil {
		return nil, err
	}
	now := s.now()
	if input.ScheduleType == types.ScheduleOnce && input.RunAt <= now.UnixMilli() {
		return nil, errors.New("单次任务的执行时间必须晚于当前时间")
	}
	existing.Name = input.Name
	existing.Prompt = input.Prompt
	existing.ScheduleType = input.ScheduleType
	existing.RunAt = input.RunAt
	existing.TimeOfDay = input.TimeOfDay
	existing.Weekday = input.Weekday
	existing.IntervalSeconds = input.IntervalSeconds
	existing.Timezone = input.Timezone
	existing.CatchupPolicy = input.CatchupPolicy
	existing.Enabled = input.Enabled
	existing.UpdatedAt = now.UnixMilli()
	existing.NextRunAt = 0
	if existing.Enabled {
		next, err := NextOccurrence(*existing, now)
		if err != nil {
			return nil, err
		}
		if next.IsZero() {
			return nil, errors.New("计划没有未来执行时间")
		}
		existing.NextRunAt = next.UnixMilli()
	}
	if err := s.store.UpdateJob(existing); err != nil {
		return nil, err
	}
	s.Wake()
	return existing, nil
}

func (s *Service) SetEnabled(id string, enabled bool) (*types.ScheduleJob, error) {
	job, err := s.store.GetJob(id)
	if err != nil {
		return nil, err
	}
	now := s.now()
	job.Enabled = enabled
	job.UpdatedAt = now.UnixMilli()
	if enabled {
		next, err := NextOccurrence(*job, now)
		if err != nil {
			return nil, err
		}
		if next.IsZero() {
			return nil, errors.New("计划没有未来执行时间")
		}
		job.NextRunAt = next.UnixMilli()
	} else {
		job.NextRunAt = 0
	}
	if err := s.store.UpdateJob(job); err != nil {
		return nil, err
	}
	s.Wake()
	return job, nil
}

func (s *Service) DeleteJob(id string) error {
	return s.store.DeleteJob(id)
}

func (s *Service) GetJob(id string) (*types.ScheduleJob, error) {
	return s.store.GetJob(id)
}

func (s *Service) ListJobs() ([]types.ScheduleJob, error) {
	return s.store.ListJobs()
}

func (s *Service) ListRuns(jobID string, limit int) ([]types.ScheduleRun, error) {
	return s.store.ListScheduleRuns(jobID, limit)
}

// RunNow creates an immediate scheduled task without changing the next planned
// occurrence.
func (s *Service) RunNow(jobID string) (*types.ScheduleRun, error) {
	job, err := s.store.GetJob(jobID)
	if err != nil {
		return nil, err
	}
	s.storeMu.Lock()
	defer s.storeMu.Unlock()
	nowMs := s.now().UnixMilli()
	return s.triggerOccurrence(job, nowMs, "manual")
}

type occurrence struct {
	scheduledFor int64
	triggerType  string
}

func (s *Service) RunDue() (int, error) {
	s.storeMu.Lock()
	defer s.storeMu.Unlock()
	nowTime := s.now()
	nowMs := nowTime.UnixMilli()
	jobs, err := s.store.ListDueJobs(nowMs)
	if err != nil {
		return 0, err
	}
	totalTriggered := 0
	for i := range jobs {
		n, err := s.processDueJob(&jobs[i], nowTime)
		if err != nil {
			// Leave this job's next_run_at untouched so the next tick retries it.
			s.logger.Error("process due job failed", "job_id", jobs[i].ID, "error", err)
			continue
		}
		totalTriggered += n
	}
	return totalTriggered, nil
}

func (s *Service) processDueJob(job *types.ScheduleJob, now time.Time) (int, error) {
	nowMs := now.UnixMilli()
	if !job.Enabled || job.NextRunAt <= 0 || job.NextRunAt > nowMs {
		return 0, nil
	}
	loc, err := loadLocation(job.Timezone)
	if err != nil {
		return 0, err
	}
	nextDue := time.UnixMilli(job.NextRunAt).In(loc)
	missed := now.Sub(nextDue) > s.gracePeriod
	if !missed {
		triggered := 0
		n, err := s.triggerIfNeeded(job, job.NextRunAt, "scheduled")
		if err != nil {
			return 0, err
		}
		triggered += n
		next, err := NextOccurrence(*job, nextDue)
		if err != nil {
			return triggered, err
		}
		job.NextRunAt = 0
		if !next.IsZero() && job.ScheduleType != types.ScheduleOnce {
			job.NextRunAt = next.UnixMilli()
		}
		if job.ScheduleType == types.ScheduleOnce {
			job.Enabled = false
		}
		job.LastRunAt = nowMs
		job.UpdatedAt = nowMs
		if err := s.store.UpdateJob(job); err != nil {
			return triggered, err
		}
		return triggered, nil
	}

	due, nextAfter, omitted, err := s.collectDue(job, now, loc)
	if err != nil {
		return 0, err
	}
	selected := make([]int64, 0, len(due))
	switch job.CatchupPolicy {
	case types.CatchupAll:
		selected = append(selected, due...)
	case types.CatchupLatest:
		if len(due) > 0 {
			selected = append(selected, due[len(due)-1])
		}
	default: // skip
	}
	triggered := 0
	for _, scheduledFor := range due {
		chosen := false
		for _, selectedFor := range selected {
			if selectedFor == scheduledFor {
				chosen = true
				break
			}
		}
		if chosen {
			n, err := s.triggerIfNeeded(job, scheduledFor, "catchup")
			if err != nil {
				return triggered, err
			}
			triggered += n
		} else if s.occurrenceUnrecorded(job.ID, scheduledFor) {
			if err := s.recordSkipped(job, scheduledFor, nowMs); err != nil {
				return triggered, err
			}
		}
	}
	_ = omitted
	if job.ScheduleType == types.ScheduleOnce {
		job.Enabled = false
		job.NextRunAt = 0
	} else {
		job.NextRunAt = nextAfter
		if nextAfter == 0 {
			job.Enabled = false
		}
	}
	if triggered > 0 {
		job.LastRunAt = nowMs
	}
	job.UpdatedAt = nowMs
	if err := s.store.UpdateJob(job); err != nil {
		return triggered, err
	}
	return triggered, nil
}

// collectDue returns due occurrence timestamps (oldest first), the next
// occurrence strictly after now, and the number of earliest occurrences omitted
// by the safety cap.
func (s *Service) collectDue(job *types.ScheduleJob, now time.Time, loc *time.Location) ([]int64, int64, int, error) {
	nowMs := now.UnixMilli()
	if job.NextRunAt > nowMs {
		return nil, job.NextRunAt, 0, nil
	}
	if job.ScheduleType == types.ScheduleOnce {
		return []int64{job.RunAt}, 0, 0, nil
	}
	if job.ScheduleType == types.ScheduleInterval {
		intervalMs := int64(job.IntervalSeconds) * 1000
		if intervalMs <= 0 {
			return nil, 0, 0, errors.New("固定间隔必须大于 0 秒")
		}
		count := (nowMs-job.NextRunAt)/intervalMs + 1
		omitted := 0
		start := int64(0)
		if count > maxCatchupTriggers {
			omitted = int(count - maxCatchupTriggers)
			start = count - maxCatchupTriggers
		}
		out := make([]int64, 0, count-start)
		for i := start; i < count; i++ {
			out = append(out, job.NextRunAt+i*intervalMs)
		}
		nextAfter := job.NextRunAt + count*intervalMs
		return out, nextAfter, omitted, nil
	}
	cursor := time.UnixMilli(job.NextRunAt).In(loc)
	out := make([]int64, 0, 16)
	omitted := 0
	for !cursor.After(now) {
		if len(out) >= maxCatchupTriggers {
			omitted++
			out = out[1:]
		}
		out = append(out, cursor.UnixMilli())
		next, err := NextOccurrence(*job, cursor)
		if err != nil {
			return nil, 0, omitted, err
		}
		if next.IsZero() {
			return out, 0, omitted, nil
		}
		cursor = next
	}
	return out, cursor.UnixMilli(), omitted, nil
}

func (s *Service) occurrenceUnrecorded(jobID string, scheduledFor int64) bool {
	_, err := s.store.GetScheduleRunByOccurrence(jobID, scheduledFor)
	return errors.Is(err, storage.ErrNotFound)
}

func (s *Service) triggerIfNeeded(job *types.ScheduleJob, scheduledFor int64, triggerType string) (int, error) {
	if !s.occurrenceUnrecorded(job.ID, scheduledFor) {
		return 0, nil
	}
	run, err := s.triggerOccurrence(job, scheduledFor, triggerType)
	if err != nil {
		return 0, err
	}
	if run == nil {
		return 0, nil
	}
	return 1, nil
}

func (s *Service) triggerOccurrence(job *types.ScheduleJob, scheduledFor int64, triggerType string) (*types.ScheduleRun, error) {
	nowMs := s.now().UnixMilli()
	created, err := s.tasks.CreateTask(task.CreateTaskInput{
		Title: job.Name, Description: job.Prompt, Source: "schedule:" + job.ID, TaskType: "scheduled",
	})
	if err != nil {
		return nil, fmt.Errorf("create scheduled task: %w", err)
	}
	run := &types.ScheduleRun{
		ID: types.NewID("run"), JobID: job.ID, TaskID: created.ID, ScheduledFor: scheduledFor,
		Status: "triggered", TriggerType: triggerType, CreatedAt: nowMs,
	}
	if err := s.store.CreateScheduleRun(run); err != nil {
		return nil, err
	}
	if s.bus != nil {
		s.bus.Publish(events.New(events.TypeScheduleTriggered, created.ID, "", map[string]any{
			"job_id": job.ID, "run_id": run.ID, "task_id": created.ID, "scheduled_for": scheduledFor, "trigger_type": triggerType,
		}))
	}
	return run, nil
}

func (s *Service) recordSkipped(job *types.ScheduleJob, scheduledFor, nowMs int64) error {
	run := &types.ScheduleRun{
		ID: types.NewID("run"), JobID: job.ID, ScheduledFor: scheduledFor,
		Status: "skipped", TriggerType: "missed", CreatedAt: nowMs,
	}
	if err := s.store.CreateScheduleRun(run); err != nil {
		return err
	}
	if s.bus != nil {
		s.bus.Publish(events.New(events.TypeScheduleSkipped, "", "", map[string]any{
			"job_id": job.ID, "run_id": run.ID, "scheduled_for": scheduledFor, "reason": "catchup_policy",
		}))
	}
	return nil
}
