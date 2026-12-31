package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/snowtraces/youyou/pkg/types"
)

const taskColumns = `id, conversation_id, title, description, status, source, task_type, workspace,
	model_config_id, tools_json, current_step_id, plan_json, checkpoint_json, result_json,
	error_message, created_at, updated_at, started_at, completed_at`

func scanTask(scanner interface{ Scan(...any) error }) (*types.Task, error) {
	var t types.Task
	var conversationID, currentStep, planJSON, checkpointJSON, resultJSON, errorMessage sql.NullString
	var status, source, taskType, modelConfigID, toolsJSON string
	var startedAt, completedAt sql.NullInt64
	err := scanner.Scan(
		&t.ID, &conversationID, &t.Title, &t.Description, &status, &source, &taskType, &t.Workspace,
		&modelConfigID, &toolsJSON, &currentStep, &planJSON, &checkpointJSON, &resultJSON,
		&errorMessage, &t.CreatedAt, &t.UpdatedAt, &startedAt, &completedAt,
	)
	if err != nil {
		return nil, err
	}
	t.Status = types.TaskStatus(status)
	t.Source = source
	t.TaskType = taskType
	t.ModelConfigID = modelConfigID
	t.ConversationID = nullString(conversationID)
	t.CurrentStepID = nullString(currentStep)
	t.ErrorMessage = nullString(errorMessage)
	t.StartedAt = nullInt(startedAt)
	t.CompletedAt = nullInt(completedAt)
	if err := json.Unmarshal([]byte(toolsJSON), &t.Tools); err != nil {
		return nil, fmt.Errorf("decode task tools: %w", err)
	}
	if planJSON.Valid && planJSON.String != "" {
		var plan types.Plan
		if err := json.Unmarshal([]byte(planJSON.String), &plan); err != nil {
			return nil, fmt.Errorf("decode task plan: %w", err)
		}
		t.Plan = &plan
	}
	if checkpointJSON.Valid && checkpointJSON.String != "" {
		var cp types.Checkpoint
		if err := json.Unmarshal([]byte(checkpointJSON.String), &cp); err != nil {
			return nil, fmt.Errorf("decode task checkpoint: %w", err)
		}
		t.Checkpoint = &cp
	}
	if resultJSON.Valid && resultJSON.String != "" {
		var result types.TaskResult
		if err := json.Unmarshal([]byte(resultJSON.String), &result); err != nil {
			return nil, fmt.Errorf("decode task result: %w", err)
		}
		t.Result = &result
	}
	return &t, nil
}

func nullString(v sql.NullString) string {
	if v.Valid {
		return v.String
	}
	return ""
}

func taskInsertValues(t *types.Task) ([]any, error) {
	if t == nil {
		return nil, errors.New("task is nil")
	}
	if strings.TrimSpace(t.ID) == "" || strings.TrimSpace(t.Title) == "" || strings.TrimSpace(t.Source) == "" {
		return nil, errors.New("task id, title and source are required")
	}
	if t.Status == "" {
		t.Status = types.TaskPending
	}
	if t.TaskType == "" {
		t.TaskType = "general"
	}
	if t.Tools == nil {
		t.Tools = []string{}
	}
	toolsJSON, err := json.Marshal(t.Tools)
	if err != nil {
		return nil, err
	}
	planJSON, err := encodeJSON(t.Plan)
	if err != nil {
		return nil, err
	}
	checkpointJSON, err := encodeJSON(t.Checkpoint)
	if err != nil {
		return nil, err
	}
	resultJSON, err := encodeJSON(t.Result)
	if err != nil {
		return nil, err
	}
	return []any{
		t.ID, nullable(t.ConversationID), t.Title, t.Description, string(t.Status), t.Source, t.TaskType,
		t.Workspace, t.ModelConfigID, string(toolsJSON), nullable(t.CurrentStepID), planJSON, checkpointJSON, resultJSON,
		nullable(t.ErrorMessage), t.CreatedAt, t.UpdatedAt, nullableInt(t.StartedAt), nullableInt(t.CompletedAt),
	}, nil
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullableInt(v int64) any {
	if v == 0 {
		return nil
	}
	return v
}

func (s *Store) CreateTask(t *types.Task) error {
	values, err := taskInsertValues(t)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO tasks (`+taskColumns+`) VALUES (`+placeholders(19)+`)`, values...)
	if err != nil {
		return fmt.Errorf("insert task: %w", err)
	}
	return nil
}

func (s *Store) GetTask(id string) (*types.Task, error) {
	t, err := scanTask(s.db.QueryRow(`SELECT `+taskColumns+` FROM tasks WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get task: %w", err)
	}
	return t, nil
}

func (s *Store) ListTasks(limit int, statuses []types.TaskStatus, conversationID string) ([]types.Task, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	query := `SELECT ` + taskColumns + ` FROM tasks`
	where := make([]string, 0, 2)
	args := make([]any, 0, len(statuses)+2)
	if conversationID != "" {
		where = append(where, "conversation_id=?")
		args = append(args, conversationID)
	}
	if len(statuses) > 0 {
		where = append(where, "status IN ("+placeholders(len(statuses))+")")
		for _, status := range statuses {
			args = append(args, string(status))
		}
	}
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY created_at DESC, id DESC LIMIT ?"
	args = append(args, limit)
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	defer rows.Close()
	tasks := make([]types.Task, 0)
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, fmt.Errorf("scan task: %w", err)
		}
		tasks = append(tasks, *t)
	}
	return tasks, rows.Err()
}

func (s *Store) UpdateTask(t *types.Task) error {
	values, err := taskInsertValues(t)
	if err != nil {
		return err
	}
	args := append(values[1:], t.ID)
	result, err := s.db.Exec(`UPDATE tasks SET
		conversation_id=?, title=?, description=?, status=?, source=?, task_type=?,
		workspace=?, model_config_id=?, tools_json=?, current_step_id=?, plan_json=?, checkpoint_json=?, result_json=?,
		error_message=?, created_at=?, updated_at=?, started_at=?, completed_at=?
		WHERE id=?`, args...)
	if err != nil {
		return fmt.Errorf("update task: %w", err)
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// SetTaskWorkspace stores the effective workspace snapshot without rewriting
// the rest of the task. It is used for runtime migration of legacy tasks.
func (s *Store) SetTaskWorkspace(id, workspace string) error {
	result, err := s.db.Exec(`UPDATE tasks SET workspace=? WHERE id=?`, workspace, id)
	if err != nil {
		return fmt.Errorf("set task workspace: %w", err)
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	return nil
}

// TransitionTask performs a compare-and-set status change. It returns false
// when the task was not in one of the expected states.
func (s *Store) TransitionTask(id string, to types.TaskStatus, errorMessage string, from ...types.TaskStatus) (bool, error) {
	if len(from) == 0 {
		return false, errors.New("transition requires at least one expected status")
	}
	now := types.NowMS()
	query := `UPDATE tasks SET status=?, updated_at=?, error_message=?`
	if to == types.TaskPlanning || to == types.TaskRunning {
		query += `, started_at=COALESCE(started_at, ?)`
	}
	if to.Terminal() {
		query += `, completed_at=?`
	}
	query += ` WHERE id=? AND status IN (` + placeholders(len(from)) + `)`
	args := []any{string(to), now, nullable(errorMessage)}
	if to == types.TaskPlanning || to == types.TaskRunning {
		args = append(args, now)
	}
	if to.Terminal() {
		args = append(args, now)
	}
	args = append(args, id)
	for _, status := range from {
		args = append(args, string(status))
	}
	result, err := s.db.Exec(query, args...)
	if err != nil {
		return false, fmt.Errorf("transition task: %w", err)
	}
	affected, _ := result.RowsAffected()
	return affected == 1, nil
}

// ClaimPendingTask atomically moves the oldest pending task to PLANNING.
func (s *Store) ClaimPendingTask() (*types.Task, error) {
	now := types.NowMS()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var id string
	err = tx.QueryRow(`SELECT id FROM tasks WHERE status=? ORDER BY created_at ASC, id ASC LIMIT 1`, string(types.TaskPending)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	res, err := tx.Exec(`UPDATE tasks SET status=?, updated_at=?, started_at=COALESCE(started_at, ?) WHERE id=? AND status=?`,
		string(types.TaskPlanning), now, now, id, string(types.TaskPending))
	if err != nil {
		return nil, err
	}
	affected, _ := res.RowsAffected()
	if affected != 1 {
		return nil, ErrConflict
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetTask(id)
}

// ReplacePlan atomically stores a validated plan and materialises its steps.
func (s *Store) ReplacePlan(taskID string, plan *types.Plan, steps []types.TaskStep) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	planJSON, err := encodeJSON(plan)
	if err != nil {
		return err
	}
	now := types.NowMS()
	var current string
	if len(steps) > 0 {
		current = steps[0].ID
	}
	res, err := tx.Exec(`UPDATE tasks SET plan_json=?, current_step_id=?, tools_json=?, updated_at=? WHERE id=?`,
		planJSON, nullable(current), toolsJSONFromPlan(plan), now, taskID)
	if err != nil {
		return fmt.Errorf("store task plan: %w", err)
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	if _, err := tx.Exec(`DELETE FROM task_steps WHERE task_id=?`, taskID); err != nil {
		return fmt.Errorf("clear task steps: %w", err)
	}
	for _, step := range steps {
		if err := insertTaskStep(tx, step); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func insertTaskStep(tx *sql.Tx, step types.TaskStep) error {
	inputJSON, err := encodeJSON(step.Input)
	if err != nil {
		return err
	}
	outputJSON, err := encodeJSON(step.Output)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO task_steps
		(id, task_id, sequence, title, step_type, tool_name, status, input_json, output_json,
		 error_message, execution_id, risk_level, attempt, started_at, completed_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		step.ID, step.TaskID, step.Sequence, step.Title, step.StepType, nullable(step.ToolName),
		string(step.Status), inputJSON, outputJSON, nullable(step.ErrorMessage), nullable(step.ExecutionID),
		int(step.RiskLevel), step.Attempt, nullableInt(step.StartedAt), nullableInt(step.CompletedAt))
	if err != nil {
		return fmt.Errorf("insert task step: %w", err)
	}
	return nil
}

// AppendPlanSteps stores updated plan metadata and inserts only the new steps.
// Unlike ReplacePlan it never deletes earlier steps, so their tool_executions
// records (ON DELETE CASCADE on step_id) and the evidence they hold survive
// evidence-driven continuation rounds.
func (s *Store) AppendPlanSteps(taskID string, plan *types.Plan, newSteps []types.TaskStep) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	planJSON, err := encodeJSON(plan)
	if err != nil {
		return err
	}
	res, err := tx.Exec(`UPDATE tasks SET plan_json=?, tools_json=?, updated_at=? WHERE id=? AND status=?`,
		planJSON, toolsJSONFromPlan(plan), types.NowMS(), taskID, string(types.TaskRunning))
	if err != nil {
		return fmt.Errorf("store task plan: %w", err)
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return ErrConflict
	}
	for _, step := range newSteps {
		if err := insertTaskStep(tx, step); err != nil {
			return fmt.Errorf("append task step: %w", err)
		}
	}
	return tx.Commit()
}

// ReplacePlanFrom atomically replaces only the plan suffix starting at keep
// existing steps. Steps before keep (and their tool_executions history) remain
// untouched. steps is the complete combined plan; entries from keep onward are
// inserted as the replacement suffix.
func (s *Store) ReplacePlanFrom(taskID string, plan *types.Plan, keep int, steps []types.TaskStep) error {
	if keep < 0 {
		keep = 0
	}
	if keep > len(steps) {
		return fmt.Errorf("replace plan: keep %d exceeds %d steps", keep, len(steps))
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	planJSON, err := encodeJSON(plan)
	if err != nil {
		return err
	}
	current := ""
	if keep < len(steps) {
		current = steps[keep].ID
	} else if len(steps) > 0 {
		current = steps[0].ID
	}
	res, err := tx.Exec(`UPDATE tasks SET plan_json=?, current_step_id=?, tools_json=?, updated_at=? WHERE id=? AND status=?`,
		planJSON, nullable(current), toolsJSONFromPlan(plan), types.NowMS(), taskID, string(types.TaskRunning))
	if err != nil {
		return fmt.Errorf("store task plan: %w", err)
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return ErrConflict
	}
	if _, err := tx.Exec(`DELETE FROM task_steps WHERE task_id=? AND sequence>?`, taskID, keep); err != nil {
		return fmt.Errorf("clear task step suffix: %w", err)
	}
	for _, step := range steps[keep:] {
		if err := insertTaskStep(tx, step); err != nil {
			return fmt.Errorf("insert replacement task step: %w", err)
		}
	}
	return tx.Commit()
}

// SetTaskCurrentStep updates only scheduling metadata so it can never overwrite
// a concurrent status transition made by cancel/pause.
func (s *Store) SetTaskCurrentStep(taskID, stepID string) error {
	result, err := s.db.Exec(`UPDATE tasks SET current_step_id=?, updated_at=? WHERE id=?`,
		nullable(stepID), types.NowMS(), taskID)
	if err != nil {
		return fmt.Errorf("set task current step: %w", err)
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	return nil
}

// PersistCheckpoint atomically appends a checkpoint row and updates the
// candidate checkpoint pointer on the task without touching task status.
func (s *Store) PersistCheckpoint(cp *types.Checkpoint) error {
	if cp == nil || cp.TaskID == "" {
		return errors.New("checkpoint task id is required")
	}
	stateJSON, err := encodeJSON(cp)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	_, err = tx.Exec(`INSERT INTO task_checkpoints(id, task_id, task_status, current_step_id, state_json, created_at)
		VALUES (?,?,?,?,?,?)`, types.NewID("chk"), cp.TaskID, string(cp.TaskStatus), nullable(cp.CurrentStepID), stateJSON, cp.LastPersistedAt)
	if err != nil {
		return fmt.Errorf("insert checkpoint: %w", err)
	}
	result, err := tx.Exec(`UPDATE tasks SET checkpoint_json=?, current_step_id=?, updated_at=? WHERE id=? AND status=?`,
		stateJSON, nullable(cp.CurrentStepID), cp.LastPersistedAt, cp.TaskID, string(cp.TaskStatus))
	if err != nil {
		return fmt.Errorf("update task checkpoint: %w", err)
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrConflict
	}
	return tx.Commit()
}

// FinishTask writes status, result and timestamps in one transaction. It is
// guarded by the expected source statuses to make concurrent completion and
// cancellation safe.
func (s *Store) FinishTask(taskID string, to types.TaskStatus, errorMessage string, result *types.TaskResult, currentStepID string, from ...types.TaskStatus) (bool, error) {
	if len(from) == 0 {
		return false, errors.New("finish requires expected statuses")
	}
	if !to.Terminal() {
		return false, errors.New("finish target must be terminal")
	}
	resultJSON, err := encodeJSON(result)
	if err != nil {
		return false, err
	}
	now := types.NowMS()
	args := []any{string(to), nullable(errorMessage), resultJSON, now, now, nullable(currentStepID), taskID}
	for _, status := range from {
		args = append(args, string(status))
	}
	res, err := s.db.Exec(`UPDATE tasks SET status=?, error_message=?, result_json=?, updated_at=?, completed_at=?,
		current_step_id=? WHERE id=? AND status IN (`+placeholders(len(from))+`)`, args...)
	if err != nil {
		return false, fmt.Errorf("finish task: %w", err)
	}
	affected, _ := res.RowsAffected()
	return affected == 1, nil
}

func toolsJSONFromPlan(plan *types.Plan) string {
	seen := map[string]bool{}
	tools := make([]string, 0)
	if plan != nil {
		for _, step := range plan.Steps {
			if step.Tool != "" && !seen[step.Tool] {
				seen[step.Tool] = true
				tools = append(tools, step.Tool)
			}
		}
	}
	raw, _ := json.Marshal(tools)
	return string(raw)
}

const taskStepColumns = `id, task_id, sequence, title, step_type, COALESCE(tool_name,''),
		status, input_json, output_json, COALESCE(error_message,''), COALESCE(execution_id,''),
		risk_level, attempt, started_at, completed_at`

func scanTaskStep(scanner interface{ Scan(...any) error }) (*types.TaskStep, error) {
	var step types.TaskStep
	var status string
	var inputJSON, outputJSON sql.NullString
	var startedAt, completedAt sql.NullInt64
	if err := scanner.Scan(&step.ID, &step.TaskID, &step.Sequence, &step.Title, &step.StepType, &step.ToolName,
		&status, &inputJSON, &outputJSON, &step.ErrorMessage, &step.ExecutionID,
		&step.RiskLevel, &step.Attempt, &startedAt, &completedAt); err != nil {
		return nil, err
	}
	step.Status = types.StepStatus(status)
	step.StartedAt = nullInt(startedAt)
	step.CompletedAt = nullInt(completedAt)
	if err := decodeJSON(inputJSON, &step.Input); err != nil {
		return nil, err
	}
	if err := decodeJSON(outputJSON, &step.Output); err != nil {
		return nil, err
	}
	return &step, nil
}

func (s *Store) ListTaskSteps(taskID string) ([]types.TaskStep, error) {
	rows, err := s.db.Query(`SELECT `+taskStepColumns+`
		FROM task_steps WHERE task_id=? ORDER BY sequence ASC`, taskID)
	if err != nil {
		return nil, fmt.Errorf("list task steps: %w", err)
	}
	defer rows.Close()
	steps := make([]types.TaskStep, 0)
	for rows.Next() {
		step, err := scanTaskStep(rows)
		if err != nil {
			return nil, fmt.Errorf("scan task step: %w", err)
		}
		steps = append(steps, *step)
	}
	return steps, rows.Err()
}

func (s *Store) GetTaskStep(id string) (*types.TaskStep, error) {
	step, err := scanTaskStep(s.db.QueryRow(`SELECT `+taskStepColumns+` FROM task_steps WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get task step: %w", err)
	}
	return step, nil
}

func (s *Store) UpdateTaskStep(step *types.TaskStep) error {
	inputJSON, err := encodeJSON(step.Input)
	if err != nil {
		return err
	}
	outputJSON, err := encodeJSON(step.Output)
	if err != nil {
		return err
	}
	result, err := s.db.Exec(`UPDATE task_steps SET title=?, step_type=?, tool_name=?, status=?,
		input_json=?, output_json=?, error_message=?, execution_id=?, risk_level=?, attempt=?, started_at=?, completed_at=?
		WHERE id=? AND task_id=?`,
		step.Title, step.StepType, nullable(step.ToolName), string(step.Status), inputJSON, outputJSON,
		nullable(step.ErrorMessage), nullable(step.ExecutionID), int(step.RiskLevel), step.Attempt,
		nullableInt(step.StartedAt), nullableInt(step.CompletedAt), step.ID, step.TaskID)
	if err != nil {
		return fmt.Errorf("update task step: %w", err)
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) AppendTaskEvent(event *types.TaskEvent) error {
	payloadJSON, err := encodeJSON(event.Payload)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO task_events(id, task_id, event_type, payload_json, created_at) VALUES (?,?,?,?,?)`,
		event.ID, event.TaskID, event.Type, payloadJSON, event.CreatedAt)
	if err != nil {
		return fmt.Errorf("append task event: %w", err)
	}
	return nil
}

func (s *Store) ListTaskEvents(taskID string, limit int) ([]types.TaskEvent, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.db.Query(`SELECT id, task_id, event_type, payload_json, created_at
		FROM task_events WHERE task_id=? ORDER BY created_at ASC, rowid ASC LIMIT ?`, taskID, limit)
	if err != nil {
		return nil, fmt.Errorf("list task events: %w", err)
	}
	defer rows.Close()
	events := make([]types.TaskEvent, 0)
	for rows.Next() {
		var event types.TaskEvent
		var payloadJSON sql.NullString
		if err := rows.Scan(&event.ID, &event.TaskID, &event.Type, &payloadJSON, &event.CreatedAt); err != nil {
			return nil, err
		}
		if err := decodeJSON(payloadJSON, &event.Payload); err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, rows.Err()
}

func (s *Store) CreateCheckpoint(cp types.Checkpoint) error {
	stateJSON, err := encodeJSON(cp)
	if err != nil {
		return err
	}
	if cp.TaskID == "" {
		return errors.New("checkpoint task id is required")
	}
	_, err = s.db.Exec(`INSERT INTO task_checkpoints(id, task_id, task_status, current_step_id, state_json, created_at)
		VALUES (?,?,?,?,?,?)`,
		types.NewID("chk"), cp.TaskID, string(cp.TaskStatus), nullable(cp.CurrentStepID), stateJSON, cp.LastPersistedAt)
	if err != nil {
		return fmt.Errorf("create checkpoint: %w", err)
	}
	return nil
}

func (s *Store) ListCheckpoints(taskID string) ([]types.Checkpoint, error) {
	rows, err := s.db.Query(`SELECT state_json FROM task_checkpoints WHERE task_id=? ORDER BY created_at DESC, rowid DESC`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]types.Checkpoint, 0)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var cp types.Checkpoint
		if err := json.Unmarshal([]byte(raw), &cp); err != nil {
			return nil, err
		}
		out = append(out, cp)
	}
	return out, rows.Err()
}
