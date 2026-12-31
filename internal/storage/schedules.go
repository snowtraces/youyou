package storage

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/snowtraces/youyou/pkg/types"
)

const jobColumns = `id, name, prompt, schedule_type, run_at, time_of_day, weekday, interval_seconds,
	timezone, catchup_policy, enabled, next_run_at, last_run_at, created_at, updated_at`

func scanJob(scanner interface{ Scan(...any) error }) (*types.ScheduleJob, error) {
	var j types.ScheduleJob
	var scheduleType string
	var runAt, intervalSeconds, nextRunAt, lastRunAt sql.NullInt64
	var timeOfDayText sql.NullString
	var weekday sql.NullInt64
	var enabled int
	err := scanner.Scan(&j.ID, &j.Name, &j.Prompt, &scheduleType, &runAt, &timeOfDayText, &weekday,
		&intervalSeconds, &j.Timezone, &j.CatchupPolicy, &enabled, &nextRunAt, &lastRunAt, &j.CreatedAt, &j.UpdatedAt)
	if err != nil {
		return nil, err
	}
	j.ScheduleType = types.ScheduleType(scheduleType)
	j.RunAt = nullInt(runAt)
	j.TimeOfDay = nullString(timeOfDayText)
	j.Weekday = int(nullInt(weekday))
	j.IntervalSeconds = int(nullInt(intervalSeconds))
	j.Enabled = intToBool(enabled)
	j.NextRunAt = nullInt(nextRunAt)
	j.LastRunAt = nullInt(lastRunAt)
	return &j, nil
}

func (s *Store) CreateJob(j *types.ScheduleJob) error {
	if j == nil || j.ID == "" || j.Name == "" || j.Prompt == "" {
		return errors.New("schedule id, name and prompt are required")
	}
	_, err := s.db.Exec(`INSERT INTO scheduled_jobs (`+jobColumns+`) VALUES (`+placeholders(15)+`)`,
		j.ID, j.Name, j.Prompt, string(j.ScheduleType), nullableInt(j.RunAt), nullable(j.TimeOfDay), j.Weekday,
		j.IntervalSeconds, j.Timezone, j.CatchupPolicy, boolToInt(j.Enabled), nullableInt(j.NextRunAt),
		nullableInt(j.LastRunAt), j.CreatedAt, j.UpdatedAt)
	if err != nil {
		return fmt.Errorf("create schedule: %w", err)
	}
	return nil
}

func (s *Store) GetJob(id string) (*types.ScheduleJob, error) {
	j, err := scanJob(s.db.QueryRow(`SELECT `+jobColumns+` FROM scheduled_jobs WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get schedule: %w", err)
	}
	return j, nil
}

func (s *Store) ListJobs() ([]types.ScheduleJob, error) {
	rows, err := s.db.Query(`SELECT ` + jobColumns + ` FROM scheduled_jobs ORDER BY enabled DESC, next_run_at ASC, created_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("list schedules: %w", err)
	}
	defer rows.Close()
	out := make([]types.ScheduleJob, 0)
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *j)
	}
	return out, rows.Err()
}

func (s *Store) UpdateJob(j *types.ScheduleJob) error {
	result, err := s.db.Exec(`UPDATE scheduled_jobs SET name=?, prompt=?, schedule_type=?, run_at=?,
		time_of_day=?, weekday=?, interval_seconds=?, timezone=?, catchup_policy=?, enabled=?,
		next_run_at=?, last_run_at=?, updated_at=? WHERE id=?`,
		j.Name, j.Prompt, string(j.ScheduleType), nullableInt(j.RunAt), nullable(j.TimeOfDay), j.Weekday,
		j.IntervalSeconds, j.Timezone, j.CatchupPolicy, boolToInt(j.Enabled), nullableInt(j.NextRunAt),
		nullableInt(j.LastRunAt), j.UpdatedAt, j.ID)
	if err != nil {
		return fmt.Errorf("update schedule: %w", err)
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) DeleteJob(id string) error {
	result, err := s.db.Exec(`DELETE FROM scheduled_jobs WHERE id=?`, id)
	if err != nil {
		return fmt.Errorf("delete schedule: %w", err)
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) ListDueJobs(now int64) ([]types.ScheduleJob, error) {
	rows, err := s.db.Query(`SELECT `+jobColumns+` FROM scheduled_jobs
		WHERE enabled=1 AND next_run_at IS NOT NULL AND next_run_at>0 AND next_run_at<=?
		ORDER BY next_run_at ASC, id ASC`, now)
	if err != nil {
		return nil, fmt.Errorf("list due schedules: %w", err)
	}
	defer rows.Close()
	out := make([]types.ScheduleJob, 0)
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *j)
	}
	return out, rows.Err()
}

func (s *Store) CreateScheduleRun(r *types.ScheduleRun) error {
	if r == nil || r.ID == "" || r.JobID == "" {
		return errors.New("schedule run id and job are required")
	}
	_, err := s.db.Exec(`INSERT INTO scheduled_job_runs(id, job_id, task_id, scheduled_for, status, trigger_type, created_at)
		VALUES (?,?,?,?,?,?,?)`, r.ID, r.JobID, nullable(r.TaskID), r.ScheduledFor, r.Status, r.TriggerType, r.CreatedAt)
	if err != nil {
		return fmt.Errorf("create schedule run: %w", err)
	}
	return nil
}

func (s *Store) ListScheduleRuns(jobID string, limit int) ([]types.ScheduleRun, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT id, job_id, COALESCE(task_id,''), scheduled_for, status, trigger_type, created_at
		FROM scheduled_job_runs WHERE (?='' OR job_id=?) ORDER BY created_at DESC, rowid DESC LIMIT ?`, jobID, jobID, limit)
	if err != nil {
		return nil, fmt.Errorf("list schedule runs: %w", err)
	}
	defer rows.Close()
	out := make([]types.ScheduleRun, 0)
	for rows.Next() {
		var r types.ScheduleRun
		if err := rows.Scan(&r.ID, &r.JobID, &r.TaskID, &r.ScheduledFor, &r.Status, &r.TriggerType, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) GetScheduleRunByOccurrence(jobID string, scheduledFor int64) (*types.ScheduleRun, error) {
	var r types.ScheduleRun
	err := s.db.QueryRow(`SELECT id, job_id, COALESCE(task_id,''), scheduled_for, status, trigger_type, created_at
		FROM scheduled_job_runs WHERE job_id=? AND scheduled_for=?`, jobID, scheduledFor).
		Scan(&r.ID, &r.JobID, &r.TaskID, &r.ScheduledFor, &r.Status, &r.TriggerType, &r.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get schedule run: %w", err)
	}
	return &r, nil
}

func (s *Store) UpdateScheduleRunStatus(taskID, status string) error {
	_, err := s.db.Exec(`UPDATE scheduled_job_runs SET status=? WHERE task_id=?`, status, taskID)
	if err != nil {
		return fmt.Errorf("update schedule run: %w", err)
	}
	return nil
}
