// Package schedule exposes YOUYOU's persisted built-in scheduler to the
// Agent. It deliberately manages youyou scheduled_jobs rather than Windows
// Task Scheduler: jobs stay local, auditable and execute through Task Engine.
package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	corescheduler "github.com/snowtraces/youyou/internal/scheduler"
	"github.com/snowtraces/youyou/internal/tool"
	"github.com/snowtraces/youyou/pkg/types"
)

type Adapter struct {
	name string
	risk types.RiskLevel
	get  func() *corescheduler.Service
}

func NewAll(get func() *corescheduler.Service) []*Adapter {
	return []*Adapter{
		{name: tool.ScheduleCreate, risk: types.RiskL1, get: get},
		{name: tool.ScheduleList, risk: types.RiskL0, get: get},
		{name: tool.ScheduleSetEnabled, risk: types.RiskL1, get: get},
		{name: tool.ScheduleDelete, risk: types.RiskL2, get: get},
	}
}

func (a *Adapter) Name() string { return a.name }

func (a *Adapter) Description() string {
	switch a.name {
	case tool.ScheduleCreate:
		return "Create a persistent job in YOUYOU's built-in scheduler. Use this for reminders, daily/weekly/interval reports and other future tasks. Do NOT use Windows Task Scheduler, schtasks, Register-ScheduledTask or write a separate scheduling script. Daily/weekly jobs use time_of_day HH:MM; one-time jobs use run_at (RFC3339). Returns the job id and next run time."
	case tool.ScheduleList:
		return "List YOUYOU built-in scheduled jobs with id, state, schedule specification, next run time and prompt. Read-only and automatically allowed."
	case tool.ScheduleSetEnabled:
		return "Enable or disable an existing YOUYOU scheduled job by id."
	case tool.ScheduleDelete:
		return "Delete an existing YOUYOU scheduled job by id."
	default:
		return "Manage YOUYOU scheduled jobs"
	}
}

func (a *Adapter) RiskLevel() types.RiskLevel { return a.risk }
func (a *Adapter) Timeout() time.Duration     { return 15 * time.Second }
func (a *Adapter) Idempotent() bool           { return a.name == tool.ScheduleList }
func (a *Adapter) OutputSchema() map[string]any {
	return map[string]any{"type": "object"}
}

func objectSchema(properties map[string]any, required []any) map[string]any {
	return map[string]any{
		"type":                 "object",
		"properties":           properties,
		"required":             required,
		"additionalProperties": false,
	}
}

func (a *Adapter) InputSchema() map[string]any {
	switch a.name {
	case tool.ScheduleCreate:
		return objectSchema(map[string]any{
			"name":             map[string]any{"type": "string", "minLength": 1, "maxLength": 100},
			"prompt":           map[string]any{"type": "string", "minLength": 1, "maxLength": 4000},
			"schedule_type":    map[string]any{"type": "string", "enum": []any{"once", "daily", "weekly", "interval"}},
			"time_of_day":      map[string]any{"type": "string", "pattern": `^([01]\d|2[0-3]):[0-5]\d$`, "description": "HH:MM in the job's timezone, for daily/weekly."},
			"weekday":          map[string]any{"type": "integer", "minimum": 0, "maximum": 6, "description": "0=Sunday ... 6=Saturday, for weekly."},
			"interval_seconds": map[string]any{"type": "integer", "minimum": 1, "maximum": 31536000, "description": "For interval schedules."},
			"run_at":           map[string]any{"type": "string", "description": "RFC3339 timestamp, required for once and optional as first run for interval."},
			"timezone":         map[string]any{"type": "string", "description": "IANA zone or Local; defaults to Local."},
			"catchup_policy":   map[string]any{"type": "string", "enum": []any{"all", "skip", "latest"}, "description": "Missed-run policy; defaults to skip."},
			"enabled":          map[string]any{"type": "boolean", "description": "Defaults to true."},
		}, []any{"name", "prompt", "schedule_type"})
	case tool.ScheduleList:
		return objectSchema(map[string]any{
			"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
		}, []any{})
	case tool.ScheduleSetEnabled:
		return objectSchema(map[string]any{
			"id":      map[string]any{"type": "string", "minLength": 1, "maxLength": 128},
			"enabled": map[string]any{"type": "boolean"},
		}, []any{"id", "enabled"})
	case tool.ScheduleDelete:
		return objectSchema(map[string]any{
			"id": map[string]any{"type": "string", "minLength": 1, "maxLength": 128},
		}, []any{"id"})
	default:
		return objectSchema(map[string]any{}, []any{})
	}
}

func (a *Adapter) Execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return &types.ToolResult{Success: false, Error: "操作已取消"}, nil
	}
	svc := a.get()
	if svc == nil {
		return &types.ToolResult{Success: false, Error: "定时任务服务尚未就绪"}, nil
	}
	switch a.name {
	case tool.ScheduleCreate:
		return a.create(svc, raw)
	case tool.ScheduleList:
		return a.list(svc, raw)
	case tool.ScheduleSetEnabled:
		return a.setEnabled(svc, raw)
	case tool.ScheduleDelete:
		return a.delete(svc, raw)
	default:
		return &types.ToolResult{Success: false, Error: "未知定时任务操作"}, nil
	}
}

func (a *Adapter) create(svc *corescheduler.Service, raw json.RawMessage) (*types.ToolResult, error) {
	var in struct {
		Name            string             `json:"name"`
		Prompt          string             `json:"prompt"`
		ScheduleType    types.ScheduleType `json:"schedule_type"`
		TimeOfDay       string             `json:"time_of_day"`
		Weekday         int                `json:"weekday"`
		IntervalSeconds int                `json:"interval_seconds"`
		RunAt           string             `json:"run_at"`
		Timezone        string             `json:"timezone"`
		CatchupPolicy   string             `json:"catchup_policy"`
		Enabled         *bool              `json:"enabled"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return &types.ToolResult{Success: false, Error: "定时任务参数无效: " + err.Error()}, nil
	}
	input := types.ScheduleInput{
		Name: strings.TrimSpace(in.Name), Prompt: strings.TrimSpace(in.Prompt), ScheduleType: in.ScheduleType,
		TimeOfDay: strings.TrimSpace(in.TimeOfDay), Weekday: in.Weekday, IntervalSeconds: in.IntervalSeconds,
		Timezone: strings.TrimSpace(in.Timezone), CatchupPolicy: strings.TrimSpace(in.CatchupPolicy), Enabled: true,
	}
	if in.Enabled != nil {
		input.Enabled = *in.Enabled
	}
	if strings.TrimSpace(in.RunAt) != "" {
		parsed, err := parseRunAt(in.RunAt, input.Timezone)
		if err != nil {
			return &types.ToolResult{Success: false, Error: err.Error()}, nil
		}
		input.RunAt = parsed.UnixMilli()
	}
	job, err := svc.CreateJob(input)
	if err != nil {
		return &types.ToolResult{Success: false, Error: "创建定时任务失败: " + err.Error()}, nil
	}
	return &types.ToolResult{
		Success: true, Output: "已创建内置定时任务：" + describeJob(job, false),
		Data: map[string]any{"job": job},
	}, nil
}

func (a *Adapter) list(svc *corescheduler.Service, raw json.RawMessage) (*types.ToolResult, error) {
	var in struct {
		Limit int `json:"limit"`
	}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &in)
	}
	if in.Limit <= 0 || in.Limit > 100 {
		in.Limit = 100
	}
	jobs, err := svc.ListJobs()
	if err != nil {
		return &types.ToolResult{Success: false, Error: err.Error()}, nil
	}
	if len(jobs) > in.Limit {
		jobs = jobs[:in.Limit]
	}
	if len(jobs) == 0 {
		return &types.ToolResult{Success: true, Output: "当前没有内置定时任务。", Data: map[string]any{"jobs": []types.ScheduleJob{}}}, nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "共 %d 个内置定时任务：\n", len(jobs))
	for i := range jobs {
		b.WriteString("- ")
		b.WriteString(describeJob(&jobs[i], true))
		b.WriteByte('\n')
	}
	return &types.ToolResult{Success: true, Output: strings.TrimSpace(b.String()), Data: map[string]any{"jobs": jobs}}, nil
}

func (a *Adapter) setEnabled(svc *corescheduler.Service, raw json.RawMessage) (*types.ToolResult, error) {
	var in struct {
		ID      string `json:"id"`
		Enabled bool   `json:"enabled"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return &types.ToolResult{Success: false, Error: err.Error()}, nil
	}
	job, err := svc.SetEnabled(strings.TrimSpace(in.ID), in.Enabled)
	if err != nil {
		return &types.ToolResult{Success: false, Error: "更新定时任务失败: " + err.Error()}, nil
	}
	state := "已停用"
	if job.Enabled {
		state = "已启用"
	}
	return &types.ToolResult{Success: true, Output: state + "：" + describeJob(job, false), Data: map[string]any{"job": job}}, nil
}

func (a *Adapter) delete(svc *corescheduler.Service, raw json.RawMessage) (*types.ToolResult, error) {
	var in struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return &types.ToolResult{Success: false, Error: err.Error()}, nil
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		return &types.ToolResult{Success: false, Error: "缺少定时任务 id"}, nil
	}
	if err := svc.DeleteJob(id); err != nil {
		return &types.ToolResult{Success: false, Error: "删除定时任务失败: " + err.Error()}, nil
	}
	return &types.ToolResult{Success: true, Output: "已删除定时任务 " + id, Data: map[string]any{"deleted": id}}, nil
}

func parseRunAt(value, timezone string) (time.Time, error) {
	value = strings.TrimSpace(value)
	if parsed, err := time.Parse(time.RFC3339, value); err == nil {
		return parsed, nil
	}
	loc := time.Local
	if strings.TrimSpace(timezone) != "" && !strings.EqualFold(timezone, "Local") {
		if loaded, err := time.LoadLocation(timezone); err == nil {
			loc = loaded
		} else {
			return time.Time{}, fmt.Errorf("无效时区 %q: %w", timezone, err)
		}
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02 15:04"} {
		if parsed, err := time.ParseInLocation(layout, value, loc); err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, errors.New("run_at 必须是 RFC3339 时间，例如 2026-12-31T09:00:00+08:00")
}

func describeJob(job *types.ScheduleJob, compact bool) string {
	if job == nil {
		return ""
	}
	loc := time.Local
	if strings.TrimSpace(job.Timezone) != "" && !strings.EqualFold(job.Timezone, "Local") {
		if loaded, err := time.LoadLocation(job.Timezone); err == nil {
			loc = loaded
		}
	}
	state := "停用"
	if job.Enabled {
		state = "启用"
	}
	next := "无"
	if job.NextRunAt > 0 {
		next = time.UnixMilli(job.NextRunAt).In(loc).Format("2006-01-02 15:04:05 MST")
	}
	prompt := strings.Join(strings.Fields(job.Prompt), " ")
	if compact && len([]rune(prompt)) > 100 {
		prompt = string([]rune(prompt)[:100]) + "…"
	}
	return fmt.Sprintf("%s（id=%s，%s，%s，下次=%s）%s",
		job.Name, job.ID, state, describeSchedule(job, loc), next, promptSuffix(prompt))
}

func promptSuffix(prompt string) string {
	if prompt == "" {
		return ""
	}
	return "；内容：" + prompt
}

func describeSchedule(job *types.ScheduleJob, loc *time.Location) string {
	switch job.ScheduleType {
	case types.ScheduleOnce:
		return "单次 " + time.UnixMilli(job.RunAt).In(loc).Format("2006-01-02 15:04")
	case types.ScheduleDaily:
		return "每天 " + job.TimeOfDay + " " + job.Timezone
	case types.ScheduleWeekly:
		names := []string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}
		day := "?"
		if job.Weekday >= 0 && job.Weekday <= 6 {
			day = names[job.Weekday]
		}
		return "每" + day + " " + job.TimeOfDay + " " + job.Timezone
	case types.ScheduleInterval:
		return fmt.Sprintf("每 %d 秒", job.IntervalSeconds)
	default:
		return string(job.ScheduleType)
	}
}
