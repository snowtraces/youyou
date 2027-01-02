package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/snowtraces/youyou/internal/storage"
	"github.com/snowtraces/youyou/pkg/types"
)

func (e *Engine) cancelActive(taskID string) {
	e.mu.Lock()
	run := e.active[taskID]
	e.mu.Unlock()
	if run != nil {
		run.cancel()
	}
}

func (e *Engine) CancelTask(taskID string) (*types.Task, error) {
	task, err := e.store.GetTask(taskID)
	if err != nil {
		return nil, err
	}
	if task.Status == types.TaskCancelled {
		return task, nil
	}
	if task.Status.Terminal() {
		return nil, fmt.Errorf("任务已处于终态 %s，不能取消", task.Status)
	}
	from := task.Status
	now := types.NowMS()
	result := &types.TaskResult{Status: types.TaskCancelled, Content: "任务已取消。", FinishedAt: now}
	ok, err := e.store.FinishTask(taskID, types.TaskCancelled, "", result, task.CurrentStepID, from)
	if err != nil {
		return nil, err
	}
	if !ok {
		latest, getErr := e.store.GetTask(taskID)
		if getErr == nil && latest.Status == types.TaskCancelled {
			return latest, nil
		}
		return nil, storage.ErrConflict
	}
	task.Status = types.TaskCancelled
	task.ErrorMessage = ""
	task.Result = result
	task.CurrentStepID = ""
	task.CompletedAt = now
	task.UpdatedAt = now
	e.cancelActive(taskID)

	approvals, _ := e.store.ListApprovalsByTask(taskID)
	_ = e.store.CancelPendingApprovalsForTask(taskID, "任务已取消", now)
	for _, approval := range approvals {
		if approval.Status == types.ApprovalPending {
			e.emitWithSession(taskID, task.ConversationID, "approval.cancelled", map[string]any{
				"approval_id": approval.ID, "task_id": taskID, "execution_id": approval.ExecutionID, "reason": "任务已取消",
			})
		}
	}
	steps, _ := e.store.ListTaskSteps(taskID)
	for i := range steps {
		step := &steps[i]
		switch step.Status {
		case types.StepRunning, types.StepWaitingApproval, types.StepRetrying:
			step.Status = types.StepCancelled
			step.ErrorMessage = "任务已取消"
			step.CompletedAt = now
			_ = e.store.UpdateTaskStep(step)
		case types.StepPending:
			step.Status = types.StepSkipped
			step.CompletedAt = now
			_ = e.store.UpdateTaskStep(step)
		}
	}
	executions, _ := e.store.ListToolExecutionsByTask(taskID)
	for i := range executions {
		exec := &executions[i]
		if exec.Status == "running" || exec.Status == "waiting_approval" {
			exec.Status = "cancelled"
			exec.ErrorMessage = "任务已取消"
			exec.CompletedAt = now
			_ = e.store.UpdateToolExecution(exec)
		}
	}
	_ = e.store.PersistCheckpoint(e.buildCheckpoint(taskID, types.TaskCancelled, ""))
	e.emitWithSession(taskID, task.ConversationID, "task.cancelled", map[string]any{
		"from": from, "to": types.TaskCancelled, "reason": "用户取消", "status": types.TaskCancelled,
	})
	e.addAssistantMessage(task, "任务已取消。")
	e.notifyTerminal(task, result)
	return e.store.GetTask(taskID)
}

func (e *Engine) PauseTask(taskID string) (*types.Task, error) {
	task, err := e.store.GetTask(taskID)
	if err != nil {
		return nil, err
	}
	if task.Status != types.TaskRunning && task.Status != types.TaskRetrying {
		return nil, fmt.Errorf("只有执行中或重试中的任务可以暂停，当前状态 %s", task.Status)
	}
	ok, err := e.transition(taskID, types.TaskPaused, "用户暂停", task.Status)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, storage.ErrConflict
	}
	e.cancelActive(taskID)
	_ = e.store.PersistCheckpoint(e.buildCheckpoint(taskID, types.TaskPaused, task.CurrentStepID))
	return e.store.GetTask(taskID)
}

func (e *Engine) ResumeTask(taskID string) (*types.Task, error) {
	task, err := e.store.GetTask(taskID)
	if err != nil {
		return nil, err
	}
	if task.Status != types.TaskPaused && task.Status != types.TaskWaitingInput {
		return nil, fmt.Errorf("只有已暂停或等待输入的任务可以继续，当前状态 %s", task.Status)
	}
	e.mu.Lock()
	_, active := e.active[taskID]
	e.mu.Unlock()
	if active {
		return nil, errors.New("任务正在停止，请稍后重试")
	}
	steps, err := e.store.ListTaskSteps(taskID)
	if err != nil {
		return nil, err
	}
	currentIdx := -1
	for i := range steps {
		if steps[i].ID == task.CurrentStepID {
			currentIdx = i
			break
		}
	}
	if currentIdx == -1 {
		for i := range steps {
			if steps[i].Status != types.StepCompleted && steps[i].Status != types.StepSkipped {
				currentIdx = i
				break
			}
		}
	}
	if currentIdx >= 0 {
		step := &steps[currentIdx]
		if step.Status == types.StepRunning || step.Status == types.StepRetrying || step.Status == types.StepWaitingApproval {
			if step.Attempt <= 0 {
				step.Attempt = 1
			}
			step.Attempt++
			step.Status = types.StepPending
			step.ExecutionID = types.NewID("exec")
			step.Output = nil
			step.ErrorMessage = ""
			step.StartedAt = 0
			step.CompletedAt = 0
			if err := e.store.UpdateTaskStep(step); err != nil {
				return nil, err
			}
		}
	}
	ok, err := e.transition(taskID, types.TaskRunning, "用户继续执行", task.Status)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, storage.ErrConflict
	}
	// On crash recovery a WAITING_INPUT task may have no active goroutine.
	// launch() is idempotent per task and refuses to start while stopping.
	e.launch(taskID)
	return e.store.GetTask(taskID)
}

func (e *Engine) ApproveApproval(decision types.ApprovalDecision) (*types.Approval, error) {
	approval, err := e.store.GetApproval(decision.ApprovalID)
	if err != nil {
		return nil, err
	}
	if approval.Status != types.ApprovalPending {
		return nil, fmt.Errorf("审批已处理，当前状态 %s", approval.Status)
	}
	task, err := e.store.GetTask(approval.TaskID)
	if err != nil {
		return nil, err
	}
	if task.Status != types.TaskWaitingApproval {
		return nil, fmt.Errorf("任务当前不在等待审批状态（%s）", task.Status)
	}
	now := types.NowMS()
	reason := strings.TrimSpace(decision.Reason)
	decisionStatus := types.ApprovalRejected
	if decision.Approved {
		decisionStatus = types.ApprovalApproved
		if reason == "" {
			reason = "用户批准"
		}
	} else if reason == "" {
		reason = "用户拒绝"
	}
	ok, err := e.store.DecideApproval(approval.ID, decisionStatus, reason, now)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, storage.ErrConflict
	}
	approval.Status = decisionStatus
	approval.DecisionReason = reason
	approval.DecidedAt = now

	if !decision.Approved {
		ok, err = e.transition(task.ID, types.TaskRunning, "审批被拒绝", types.TaskWaitingApproval)
		if err != nil || !ok {
			return approval, fmt.Errorf("审批已拒绝，但任务状态已变化，无法更新执行状态: %w", err)
		}
		e.emitWithSession(task.ID, task.ConversationID, "approval.rejected", map[string]any{
			"approval_id": approval.ID, "task_id": task.ID, "step_id": approval.StepID,
			"execution_id": approval.ExecutionID, "tool": approval.ToolName, "reason": reason,
		})
		step, stepErr := e.store.GetTaskStep(approval.StepID)
		if stepErr == nil {
			step.Status = types.StepFailed
			step.ErrorMessage = "审批被拒绝：" + reason
			step.CompletedAt = now
			_ = e.store.UpdateTaskStep(step)
		}
		if exec, execErr := e.store.GetToolExecution(approval.ExecutionID); execErr == nil {
			exec.Status = "rejected"
			exec.ErrorMessage = "审批被拒绝：" + reason
			exec.CompletedAt = now
			exec.Output = &types.ToolResult{Success: false, Error: exec.ErrorMessage}
			_ = e.store.UpdateToolExecution(exec)
		}
		e.failTask(task.ID, "审批被拒绝："+reason, types.TaskRunning)
		return approval, nil
	}

	ok, err = e.transition(task.ID, types.TaskRunning, "审批通过", types.TaskWaitingApproval)
	if err != nil || !ok {
		// The decision is already durable; a concurrent cancellation still owns
		// the terminal task state.
		return approval, fmt.Errorf("审批已批准，但任务状态已变化: %w", err)
	}
	step, err := e.store.GetTaskStep(approval.StepID)
	if err != nil {
		e.failTask(task.ID, "审批后读取步骤失败："+err.Error(), types.TaskRunning)
		return approval, nil
	}
	step.Status = types.StepPending
	step.ErrorMessage = ""
	step.Output = nil
	step.CompletedAt = 0
	if err := e.store.UpdateTaskStep(step); err != nil {
		e.failTask(task.ID, "审批后更新步骤失败："+err.Error(), types.TaskRunning)
		return approval, nil
	}
	e.approvalGrantMu.RLock()
	granter := e.approvalGrant
	e.approvalGrantMu.RUnlock()
	if granter != nil {
		rawInput, _ := json.Marshal(step.Input)
		grantScopeID := strings.TrimSpace(task.ConversationID)
		if grantScopeID == "" {
			grantScopeID = task.ID
		}
		if grantErr := granter(grantScopeID, approval.ToolName, rawInput); grantErr != nil {
			e.logger.Warn("approval granter hook failed", "task_id", task.ID, "scope_id", grantScopeID, "tool", approval.ToolName, "error", grantErr)
		}
	}
	e.emitWithSession(task.ID, task.ConversationID, "approval.approved", map[string]any{
		"approval_id": approval.ID, "task_id": task.ID, "step_id": approval.StepID,
		"execution_id": approval.ExecutionID, "tool": approval.ToolName, "reason": reason,
	})
	e.launch(task.ID)
	return approval, nil
}

func (e *Engine) GetApproval(id string) (*types.Approval, error) {
	return e.store.GetApproval(id)
}

func (e *Engine) ListApprovals(status string, limit int) ([]types.Approval, error) {
	return e.store.ListApprovals(status, limit)
}
