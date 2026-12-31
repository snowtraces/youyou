package storage

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/snowtraces/youyou/pkg/types"
)

func (s *Store) CreateToolExecution(e *types.ToolExecution) error {
	if e == nil || e.ID == "" || e.TaskID == "" || e.StepID == "" || e.ToolName == "" {
		return errors.New("execution id, task, step and tool are required")
	}
	inputJSON, err := encodeJSON(e.Input)
	if err != nil {
		return err
	}
	outputJSON, err := encodeJSON(e.Output)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO tool_executions
		(execution_id, task_id, step_id, tool_name, status, input_json, output_json, error_message, risk_level, attempt, started_at, completed_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		e.ID, e.TaskID, e.StepID, e.ToolName, e.Status, inputJSON, outputJSON, nullable(e.ErrorMessage),
		int(e.RiskLevel), e.Attempt, e.StartedAt, nullableInt(e.CompletedAt))
	if err != nil {
		return fmt.Errorf("create tool execution: %w", err)
	}
	return nil
}

func (s *Store) UpdateToolExecution(e *types.ToolExecution) error {
	outputJSON, err := encodeJSON(e.Output)
	if err != nil {
		return err
	}
	result, err := s.db.Exec(`UPDATE tool_executions SET status=?, output_json=?, error_message=?, risk_level=?, completed_at=?
		WHERE execution_id=?`, e.Status, outputJSON, nullable(e.ErrorMessage), int(e.RiskLevel), nullableInt(e.CompletedAt), e.ID)
	if err != nil {
		return fmt.Errorf("update tool execution: %w", err)
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	return nil
}

func scanToolExecution(scanner interface{ Scan(...any) error }) (*types.ToolExecution, error) {
	var e types.ToolExecution
	var inputJSON, outputJSON, errorMessage sql.NullString
	var completedAt sql.NullInt64
	err := scanner.Scan(&e.ID, &e.TaskID, &e.StepID, &e.ToolName, &e.Status, &inputJSON, &outputJSON,
		&errorMessage, &e.RiskLevel, &e.Attempt, &e.StartedAt, &completedAt)
	if err != nil {
		return nil, err
	}
	e.ErrorMessage = nullString(errorMessage)
	e.CompletedAt = nullInt(completedAt)
	if err := decodeJSON(inputJSON, &e.Input); err != nil {
		return nil, err
	}
	if err := decodeJSON(outputJSON, &e.Output); err != nil {
		return nil, err
	}
	return &e, nil
}

func (s *Store) GetToolExecution(id string) (*types.ToolExecution, error) {
	e, err := scanToolExecution(s.db.QueryRow(`SELECT execution_id, task_id, step_id, tool_name, status,
		input_json, output_json, error_message, risk_level, attempt, started_at, completed_at
		FROM tool_executions WHERE execution_id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get tool execution: %w", err)
	}
	return e, nil
}

func (s *Store) ListToolExecutionsByTask(taskID string) ([]types.ToolExecution, error) {
	rows, err := s.db.Query(`SELECT execution_id, task_id, step_id, tool_name, status,
		input_json, output_json, error_message, risk_level, attempt, started_at, completed_at
		FROM tool_executions WHERE task_id=? ORDER BY started_at ASC, rowid ASC`, taskID)
	if err != nil {
		return nil, fmt.Errorf("list tool executions: %w", err)
	}
	defer rows.Close()
	out := make([]types.ToolExecution, 0)
	for rows.Next() {
		e, err := scanToolExecution(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *e)
	}
	return out, rows.Err()
}

func (s *Store) CreateApproval(a *types.Approval) error {
	if a == nil || a.ID == "" || a.TaskID == "" || a.ExecutionID == "" {
		return errors.New("approval id, task and execution are required")
	}
	inputJSON, err := encodeJSON(a.Input)
	if err != nil {
		return err
	}
	if a.Status == "" {
		a.Status = types.ApprovalPending
	}
	_, err = s.db.Exec(`INSERT INTO approvals
		(id, task_id, step_id, execution_id, tool_name, risk_level, reason, summary, input_json, status, decision_reason, requested_at, decided_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		a.ID, a.TaskID, a.StepID, a.ExecutionID, a.ToolName, int(a.RiskLevel), a.Reason, a.Summary, inputJSON,
		string(a.Status), nullable(a.DecisionReason), a.RequestedAt, nullableInt(a.DecidedAt))
	if err != nil {
		return fmt.Errorf("create approval: %w", err)
	}
	return nil
}

func scanApproval(scanner interface{ Scan(...any) error }) (*types.Approval, error) {
	var a types.Approval
	var inputJSON, decisionReason sql.NullString
	var status string
	var decidedAt sql.NullInt64
	err := scanner.Scan(&a.ID, &a.TaskID, &a.StepID, &a.ExecutionID, &a.ToolName, &a.RiskLevel, &a.Reason,
		&a.Summary, &inputJSON, &status, &decisionReason, &a.RequestedAt, &decidedAt)
	if err != nil {
		return nil, err
	}
	a.Status = types.ApprovalStatus(status)
	a.DecisionReason = nullString(decisionReason)
	a.DecidedAt = nullInt(decidedAt)
	if err := decodeJSON(inputJSON, &a.Input); err != nil {
		return nil, err
	}
	return &a, nil
}

func (s *Store) GetApproval(id string) (*types.Approval, error) {
	a, err := scanApproval(s.db.QueryRow(`SELECT id, task_id, step_id, execution_id, tool_name, risk_level, reason,
		summary, input_json, status, decision_reason, requested_at, decided_at FROM approvals WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get approval: %w", err)
	}
	return a, nil
}

func (s *Store) ListApprovals(status string, limit int) ([]types.Approval, error) {
	if limit <= 0 {
		limit = 100
	}
	query := `SELECT id, task_id, step_id, execution_id, tool_name, risk_level, reason,
		summary, input_json, status, decision_reason, requested_at, decided_at FROM approvals`
	args := make([]any, 0, 2)
	if status != "" {
		query += ` WHERE status=?`
		args = append(args, status)
	}
	query += ` ORDER BY requested_at DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("list approvals: %w", err)
	}
	defer rows.Close()
	out := make([]types.Approval, 0)
	for rows.Next() {
		a, err := scanApproval(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

func (s *Store) ListApprovalsByTask(taskID string) ([]types.Approval, error) {
	rows, err := s.db.Query(`SELECT id, task_id, step_id, execution_id, tool_name, risk_level, reason,
		summary, input_json, status, decision_reason, requested_at, decided_at
		FROM approvals WHERE task_id=? ORDER BY requested_at ASC, rowid ASC`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]types.Approval, 0)
	for rows.Next() {
		a, err := scanApproval(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

// DecideApproval compares-and-sets a pending approval to a terminal decision.
func (s *Store) DecideApproval(id string, decision types.ApprovalStatus, reason string, decidedAt int64) (bool, error) {
	if decision != types.ApprovalApproved && decision != types.ApprovalRejected && decision != types.ApprovalCancelled {
		return false, errors.New("decision must be approved, rejected or cancelled")
	}
	result, err := s.db.Exec(`UPDATE approvals SET status=?, decision_reason=?, decided_at=?
		WHERE id=? AND status=?`, string(decision), nullable(reason), decidedAt, id, string(types.ApprovalPending))
	if err != nil {
		return false, fmt.Errorf("decide approval: %w", err)
	}
	affected, _ := result.RowsAffected()
	return affected == 1, nil
}

func (s *Store) CancelPendingApprovalsForTask(taskID string, reason string, at int64) error {
	_, err := s.db.Exec(`UPDATE approvals SET status=?, decision_reason=?, decided_at=?
		WHERE task_id=? AND status=?`, string(types.ApprovalCancelled), nullable(reason), at, taskID, string(types.ApprovalPending))
	if err != nil {
		return fmt.Errorf("cancel approvals: %w", err)
	}
	return nil
}
