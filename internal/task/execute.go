package task

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	cuapolicy "github.com/snowtraces/youyou/internal/cua/policy"
	"github.com/snowtraces/youyou/internal/security"
	"github.com/snowtraces/youyou/internal/storage"
	"github.com/snowtraces/youyou/internal/tool"
	"github.com/snowtraces/youyou/pkg/events"
	"github.com/snowtraces/youyou/pkg/types"
)

type stepOutcome int

const (
	outcomeSuccess stepOutcome = iota
	outcomeFailed
	outcomeNeedsRepair
	outcomeWaitingApproval
	outcomePaused
	outcomeCancelled
	outcomeStopped
)

func (e *Engine) planAndExecute(ctx context.Context, task *types.Task) {
	if e.planner == nil {
		e.failTask(task.ID, "未配置任务规划器", types.TaskPlanning)
		return
	}
	var messages []types.Message
	if task.ConversationID != "" {
		if history, err := e.store.ListRecentMessages(task.ConversationID, 40); err == nil {
			messages = history
		}
	}
	progressCtx := e.progressContext(ctx, task.ID, task.ConversationID, "", "planning")
	usageCtx := e.usageContext(progressCtx, task.ID, task.ConversationID, "", "planning")
	streamCtx, finishStream := e.streamContext(usageCtx, task.ID, task.ConversationID)
	outcome, err := e.planner.Plan(streamCtx, PlanRequest{Task: task, Messages: messages, MaxSteps: e.cfg.MaxTaskSteps})
	finishStream(true)
	if err != nil {
		if e.isStopping() {
			return
		}
		current, getErr := e.store.GetTask(task.ID)
		if getErr != nil || current.Status != types.TaskPlanning {
			return
		}
		e.failTask(task.ID, "规划失败："+err.Error(), types.TaskPlanning)
		return
	}
	if e.isStopping() {
		return
	}
	current, err := e.store.GetTask(task.ID)
	if err != nil || current.Status != types.TaskPlanning {
		return
	}
	plan, steps, err := e.validatePlan(task, outcome)
	if err != nil {
		e.failTask(task.ID, "规划校验失败："+err.Error(), types.TaskPlanning)
		return
	}
	if len(steps) == 0 {
		ok, _ := e.transition(task.ID, types.TaskRunning, "", types.TaskPlanning)
		if !ok {
			return
		}
		e.completeTask(task.ID, strings.TrimSpace(outcome.DirectResponse), nil)
		return
	}
	if err := e.store.ReplacePlan(task.ID, plan, steps); err != nil {
		e.failTask(task.ID, "保存执行计划失败："+err.Error(), types.TaskPlanning)
		return
	}
	planSummaries := make([]map[string]any, 0, len(steps))
	for _, step := range steps {
		planSummaries = append(planSummaries, map[string]any{
			"id": step.ID, "title": step.Title, "tool": step.ToolName, "risk": int(step.RiskLevel),
		})
	}
	e.emitWithSession(task.ID, task.ConversationID, "task.planned", map[string]any{
		"goal": plan.Goal, "step_count": len(steps), "steps": planSummaries,
	})
	ok, err := e.transition(task.ID, types.TaskRunning, "", types.TaskPlanning)
	if err != nil || !ok {
		if err != nil {
			e.logger.Error("transition planned task failed", "task_id", task.ID, "error", err)
		}
		return
	}
	e.executePlan(ctx, task.ID)
}

func (e *Engine) executePlan(ctx context.Context, taskID string) {
	task, err := e.store.GetTask(taskID)
	if err != nil {
		e.logger.Error("load task for execution failed", "task_id", taskID, "error", err)
		return
	}
	if task.Status != types.TaskRunning {
		return
	}
	steps, err := e.store.ListTaskSteps(taskID)
	if err != nil {
		e.failTask(taskID, "读取执行步骤失败："+err.Error(), types.TaskRunning)
		return
	}
	if len(steps) == 0 {
		e.failTask(taskID, "执行计划为空，没有可执行步骤", types.TaskRunning)
		return
	}
	startIdx := -1
	for i := range steps {
		if steps[i].Status != types.StepCompleted && steps[i].Status != types.StepSkipped {
			startIdx = i
			break
		}
	}
	if startIdx == -1 {
		if task.Plan != nil && task.Plan.Recovery != nil {
			repairer, ok := e.planner.(FailureAnalyzer)
			if !ok {
				e.failTask(taskID, "缺少修复后计划校验器", types.TaskRunning)
				return
			}
			steps, startIdx, err = e.reconcileAfterRepair(ctx, taskID, steps, repairer)
			if err != nil {
				e.failTask(taskID, "修复后计划判断失败："+err.Error(), types.TaskRunning)
				return
			}
			if steps == nil {
				return
			}
			if startIdx >= len(steps) {
				e.continueOrFinalize(ctx, taskID)
				return
			}
		} else {
			e.continueOrFinalize(ctx, taskID)
			return
		}
	}
	_ = e.store.SetTaskCurrentStep(taskID, steps[startIdx].ID)
	repairRounds := 0
	totalRepairRounds := 0
	if task.Plan != nil {
		totalRepairRounds = task.Plan.TotalRepairRounds
		if task.Plan.Recovery != nil {
			repairRounds = task.Plan.Recovery.Round
		}
	}
	for i := startIdx; i < len(steps); i++ {
		if e.isStopping() || ctx.Err() != nil {
			return
		}
		current, err := e.store.GetTask(taskID)
		if err != nil {
			e.logger.Error("reload task failed", "task_id", taskID, "error", err)
			return
		}
		if current.Status != types.TaskRunning {
			return
		}
		if err := e.store.SetTaskCurrentStep(taskID, steps[i].ID); err != nil {
			e.logger.Warn("set current step failed", "task_id", taskID, "error", err)
		}
		steps[i].TaskID = taskID
		outcome := e.runStep(ctx, current, &steps[i])
		switch outcome {
		case outcomeSuccess:
			nextID := ""
			if i+1 < len(steps) {
				nextID = steps[i+1].ID
			}
			cp := e.buildCheckpoint(taskID, types.TaskRunning, nextID)
			if err := e.store.PersistCheckpoint(cp); err != nil {
				e.failTask(taskID, "保存 Checkpoint 失败："+err.Error(), types.TaskRunning)
				return
			}
			e.emit(taskID, events.TypeTaskCheckpoint, map[string]any{
				"status": types.TaskRunning, "step_id": steps[i].ID, "next_step_id": nextID,
				"completed_steps": cp.CompletedSteps,
			})
			if i == len(steps)-1 {
				current, getErr := e.store.GetTask(taskID)
				if getErr == nil && current.Status == types.TaskRunning && current.Plan != nil && current.Plan.Recovery != nil {
					repairer, ok := e.planner.(FailureAnalyzer)
					if !ok {
						e.failTask(taskID, "缺少修复后计划校验器", types.TaskRunning)
						return
					}
					updatedSteps, restartAt, reconcileErr := e.reconcileAfterRepair(ctx, taskID, steps, repairer)
					if reconcileErr != nil {
						e.failTask(taskID, "修复后计划判断失败："+reconcileErr.Error(), types.TaskRunning)
						return
					}
					if updatedSteps == nil {
						return
					}
					steps = updatedSteps
					i = restartAt - 1
					repairRounds = 0
				}
			}
		case outcomeFailed:
			return
		case outcomeNeedsRepair:
			var disabledTools []string
			if current.Plan != nil {
				disabledTools = append([]string(nil), current.Plan.DisabledTools...)
				if current.Plan.TotalRepairRounds > totalRepairRounds {
					totalRepairRounds = current.Plan.TotalRepairRounds
				}
				if current.Plan.Recovery != nil && current.Plan.Recovery.Round > repairRounds {
					repairRounds = current.Plan.Recovery.Round
				}
			}
			unavailable := isUnavailableToolError(steps[i].ErrorMessage)
			if unavailable {
				disabledTools = appendUniqueString(disabledTools, steps[i].ToolName)
				e.emitWithSession(taskID, current.ConversationID, "task.tool.disabled", map[string]any{
					"step_id": steps[i].ID, "tool": steps[i].ToolName, "error": steps[i].ErrorMessage,
				})
			}
			if (!unavailable && repairRounds >= e.cfg.MaxAIRepairRounds) || totalRepairRounds >= e.cfg.MaxTotalRepairRounds {
				e.failTask(taskID, steps[i].ErrorMessage, types.TaskRunning)
				return
			}
			repairer, ok := e.planner.(FailureAnalyzer)
			if !ok {
				e.failTask(taskID, steps[i].ErrorMessage, types.TaskRunning)
				return
			}
			if unavailable {
				// Switching away from a deterministically missing tool starts a
				// fresh consecutive chain bounded by MaxTotalRepairRounds.
				repairRounds = 1
			} else {
				repairRounds++
			}
			totalRepairRounds++
			updatedSteps, restartAt, repairErr := e.repairFailedPlan(ctx, taskID, steps, i, repairRounds, totalRepairRounds, disabledTools, repairer)
			if repairErr != nil {
				e.failTask(taskID, fmt.Sprintf("AI 失败分析/修复失败（第 %d/%d 轮，总计 %d/%d）：%v；原始错误：%s", repairRounds, e.cfg.MaxAIRepairRounds, totalRepairRounds, e.cfg.MaxTotalRepairRounds, repairErr, steps[i].ErrorMessage), types.TaskRunning)
				return
			}
			if updatedSteps == nil {
				return
			}
			steps = updatedSteps
			i = restartAt - 1
		case outcomeWaitingApproval, outcomePaused, outcomeCancelled, outcomeStopped:
			return
		}
	}
	current, err := e.store.GetTask(taskID)
	if err == nil && current.Status == types.TaskRunning {
		e.continueOrFinalize(ctx, taskID)
	}
}

func isPolicyApprovalRequired(res *types.ToolResult) bool {
	if res == nil || res.Data == nil {
		return false
	}
	action, _ := res.Data["policy_action"].(string)
	return action == "approve"
}

func (e *Engine) runStep(ctx context.Context, task *types.Task, step *types.TaskStep) stepOutcome {
	verifiedWorkspace, err := e.workspaces.ValidateBound(task.Workspace)
	if err != nil {
		e.failTask(task.ID, "工作区不可用："+err.Error(), types.TaskRunning)
		return outcomeFailed
	}
	task.Workspace = verifiedWorkspace
	scopedCtx := security.WithWorkspace(ctx, task.Workspace)
	scopedCtx = cuapolicy.WithTaskID(scopedCtx, task.ID)
	cuaScopeID := strings.TrimSpace(task.ConversationID)
	if cuaScopeID == "" {
		cuaScopeID = task.ID
	}
	scopedCtx = cuapolicy.WithScopeID(scopedCtx, cuaScopeID)
	for {
		if e.isStopping() || ctx.Err() != nil {
			return outcomeStopped
		}
		current, err := e.store.GetTask(task.ID)
		if err != nil {
			return outcomeStopped
		}
		if current.Status != types.TaskRunning {
			if current.Status == types.TaskPaused {
				return outcomePaused
			}
			if current.Status == types.TaskCancelled {
				return outcomeCancelled
			}
			return outcomeStopped
		}
		toolImpl, err := e.registry.Get(step.ToolName)
		if err != nil {
			e.failTask(task.ID, "工具不可用："+err.Error(), types.TaskRunning)
			return outcomeFailed
		}
		raw, err := json.Marshal(step.Input)
		if err != nil {
			e.failTask(task.ID, "步骤参数无法编码："+err.Error(), types.TaskRunning)
			return outcomeFailed
		}
		decision := e.security.EvaluateFor(scopedCtx, security.EvaluationInput{Tool: step.ToolName, BaseRisk: toolImpl.RiskLevel(), Input: raw})
		step.RiskLevel = decision.Risk
		if decision.Action == security.ActionDeny {
			return e.denyStep(task, step, raw, decision)
		}

		approved, err := e.findApprovedApproval(task.ID, step.ExecutionID, decision.Risk)
		if err != nil {
			e.failTask(task.ID, "读取审批记录失败："+err.Error(), types.TaskRunning)
			return outcomeFailed
		}
		if decision.Action == security.ActionRequireApproval && approved == nil {
			return e.requestApproval(task, step, raw, decision)
		}

		now := types.NowMS()
		if step.ExecutionID == "" {
			step.ExecutionID = types.NewID("exec")
		}
		if step.StartedAt == 0 {
			step.StartedAt = now
		}
		step.Status = types.StepRunning
		step.ErrorMessage = ""
		step.CompletedAt = 0
		step.RiskLevel = decision.Risk
		if err := e.store.UpdateTaskStep(step); err != nil {
			e.failTask(task.ID, "更新步骤状态失败："+err.Error(), types.TaskRunning)
			return outcomeFailed
		}
		execRec, err := e.store.GetToolExecution(step.ExecutionID)
		if errors.Is(err, storage.ErrNotFound) {
			execRec = &types.ToolExecution{
				ID: step.ExecutionID, TaskID: task.ID, StepID: step.ID, ToolName: step.ToolName,
				Status: "running", Input: step.Input, RiskLevel: decision.Risk, Attempt: step.Attempt, StartedAt: now,
			}
			if err := e.store.CreateToolExecution(execRec); err != nil {
				e.failTask(task.ID, "创建工具执行记录失败："+err.Error(), types.TaskRunning)
				return outcomeFailed
			}
		} else if err != nil {
			e.failTask(task.ID, "读取工具执行记录失败："+err.Error(), types.TaskRunning)
			return outcomeFailed
		} else {
			execRec.Status = "running"
			execRec.ErrorMessage = ""
			execRec.CompletedAt = 0
			execRec.RiskLevel = decision.Risk
			execRec.Attempt = step.Attempt
			if err := e.store.UpdateToolExecution(execRec); err != nil {
				e.failTask(task.ID, "更新工具执行记录失败："+err.Error(), types.TaskRunning)
				return outcomeFailed
			}
		}
		stepPayload := map[string]any{
			"step_id": step.ID, "tool": step.ToolName, "risk": decision.Risk,
			"risk_name": decision.Risk.String(), "execution_id": step.ExecutionID, "attempt": step.Attempt,
		}
		e.emitWithSession(task.ID, task.ConversationID, "task.step.started", stepPayload)
		e.emitWithSession(task.ID, task.ConversationID, "tool.started", stepPayload)
		startedExec := time.Now()
		scopedCtx = e.progressContext(scopedCtx, task.ID, task.ConversationID, step.ID, step.ToolName)
		result, execErr := e.registry.Execute(scopedCtx, step.ToolName, raw)
		duration := time.Since(startedExec)
		if execErr != nil {
			result = &types.ToolResult{Success: false, Error: execErr.Error()}
		}
		if result == nil {
			result = &types.ToolResult{Success: false, Error: "工具返回空结果"}
		}

		if e.isStopping() {
			return outcomeStopped
		}
		latest, getErr := e.store.GetTask(task.ID)
		if getErr != nil {
			return outcomeStopped
		}
		if latest.Status == types.TaskCancelled {
			return outcomeCancelled
		}
		if latest.Status == types.TaskPaused {
			now = types.NowMS()
			execRec.Status = "interrupted"
			execRec.ErrorMessage = "用户暂停了任务"
			execRec.CompletedAt = now
			_ = e.store.UpdateToolExecution(execRec)
			e.emitWithSession(task.ID, task.ConversationID, "tool.failed", map[string]any{
				"tool": step.ToolName, "step_id": step.ID, "execution_id": step.ExecutionID, "error": "用户暂停了任务", "cancelled": true,
			})
			return outcomePaused
		}
		if latest.Status != types.TaskRunning {
			return outcomeStopped
		}

		now = types.NowMS()
		execRec.Output = result
		execRec.CompletedAt = now
		if result.Success {
			execRec.Status = "succeeded"
			execRec.ErrorMessage = ""
			if err := e.store.UpdateToolExecution(execRec); err != nil {
				e.logger.Error("update execution failed", "task_id", task.ID, "error", err)
			}
			step.Output = result
			step.Status = types.StepCompleted
			step.ErrorMessage = ""
			step.CompletedAt = now
			if err := e.store.UpdateTaskStep(step); err != nil {
				e.failTask(task.ID, "保存步骤结果失败："+err.Error(), types.TaskRunning)
				return outcomeFailed
			}
			payload := map[string]any{
				"step_id": step.ID, "tool": step.ToolName, "execution_id": step.ExecutionID,
				"success": true, "duration_ms": duration.Milliseconds(), "output_preview": truncateRunes(result.Output, 600),
			}
			e.emitWithSession(task.ID, task.ConversationID, "tool.completed", payload)
			e.emitWithSession(task.ID, task.ConversationID, "task.step.completed", payload)
			return outcomeSuccess
		}

		if !result.Success && approved == nil && isPolicyApprovalRequired(result) {
			risk := decision.Risk
			if rn, ok := result.Data["risk_level"].(string); ok && rn == "L4" {
				risk = types.RiskL4
			} else if rn == "L3" {
				risk = types.RiskL3
			}
			rule, _ := result.Data["policy_rule"].(string)
			return e.requestApproval(task, step, raw, security.Decision{
				Action: security.ActionRequireApproval,
				Risk:   risk,
				Rule:   rule,
				Reason: result.Error,
			})
		}

		errorMessage := strings.TrimSpace(result.Error)
		if errorMessage == "" {
			errorMessage = "工具执行失败"
		}
		execRec.Status = "failed"
		execRec.ErrorMessage = errorMessage
		if err := e.store.UpdateToolExecution(execRec); err != nil {
			e.logger.Error("update failed execution failed", "task_id", task.ID, "error", err)
		}
		step.Output = result
		step.Status = types.StepFailed
		step.ErrorMessage = errorMessage
		step.CompletedAt = now
		if err := e.store.UpdateTaskStep(step); err != nil {
			e.logger.Error("update failed step failed", "task_id", task.ID, "error", err)
		}
		failurePayload := map[string]any{
			"step_id": step.ID, "tool": step.ToolName, "execution_id": step.ExecutionID,
			"success": false, "error": errorMessage, "duration_ms": duration.Milliseconds(),
		}
		e.emitWithSession(task.ID, task.ConversationID, "tool.failed", failurePayload)
		e.emitWithSession(task.ID, task.ConversationID, "task.step.failed", failurePayload)

		if e.canAutoRetry(task.ID, step, result, decision.Risk) {
			ok, err := e.transition(task.ID, types.TaskRetrying, errorMessage, types.TaskRunning)
			if err != nil || !ok {
				return outcomeStopped
			}
			step.Status = types.StepRetrying
			if err := e.store.UpdateTaskStep(step); err != nil {
				e.logger.Warn("mark step retrying failed", "task_id", task.ID, "error", err)
			}
			e.emitWithSession(task.ID, task.ConversationID, "task.retrying", map[string]any{
				"step_id": step.ID, "attempt": step.Attempt, "next_attempt": step.Attempt + 1,
				"max_retries": e.cfg.MaxRetries, "delay_ms": e.cfg.RetryDelay.Milliseconds(), "error": errorMessage,
			})
			_ = e.store.PersistCheckpoint(e.buildCheckpoint(task.ID, types.TaskRetrying, step.ID))
			timer := time.NewTimer(e.cfg.RetryDelay)
			select {
			case <-ctx.Done():
				timer.Stop()
				latest, _ := e.store.GetTask(task.ID)
				if latest != nil && latest.Status == types.TaskRunning {
					_, _ = e.transition(task.ID, types.TaskRunning, "", types.TaskRetrying)
					_ = e.store.UpdateTaskStep(step)
				}
				return outcomeStopped
			case <-timer.C:
			}
			ok, err = e.transition(task.ID, types.TaskRunning, "", types.TaskRetrying)
			if err != nil || !ok {
				// If the task was cancelled while retrying, the terminal handler owns it.
				return outcomeStopped
			}
			step.Attempt++
			step.Status = types.StepPending
			step.ExecutionID = types.NewID("exec")
			step.Output = nil
			step.ErrorMessage = ""
			step.StartedAt = 0
			step.CompletedAt = 0
			if err := e.store.UpdateTaskStep(step); err != nil {
				e.failTask(task.ID, "重置重试步骤失败："+err.Error(), types.TaskRunning)
				return outcomeFailed
			}
			continue
		}

		return outcomeNeedsRepair
	}
}

func isUnavailableToolError(errMsg string) bool {
	lower := strings.ToLower(errMsg)
	return strings.Contains(errMsg, "未找到可执行命令") ||
		strings.Contains(lower, "executable file not found") ||
		strings.Contains(lower, "not found in %path%") ||
		strings.Contains(lower, "not found in $path")
}

func appendUniqueString(items []string, value string) []string {
	value = strings.TrimSpace(value)
	if value == "" {
		return items
	}
	for _, existing := range items {
		if existing == value {
			return items
		}
	}
	return append(items, value)
}

func containsString(items []string, value string) bool {
	for _, item := range items {
		if item == value {
			return true
		}
	}
	return false
}

func (e *Engine) repairFailedPlan(ctx context.Context, taskID string, steps []types.TaskStep, failedIndex, round, totalRound int, disabledTools []string, repairer FailureAnalyzer) ([]types.TaskStep, int, error) {
	task, err := e.store.GetTask(taskID)
	if err != nil || task.Status != types.TaskRunning {
		return nil, 0, nil
	}
	completed := make([]types.TaskStep, 0, failedIndex)
	for _, step := range steps[:failedIndex] {
		if step.Status == types.StepCompleted {
			completed = append(completed, step)
		}
	}
	var messages []types.Message
	if task.ConversationID != "" {
		messages, _ = e.store.ListRecentMessages(task.ConversationID, 40)
	}
	failed := steps[failedIndex]
	previousFailure := failed.ErrorMessage
	remaining := make([]types.PlanStep, 0)
	if task.Plan != nil && task.Plan.Recovery != nil {
		previousFailure = task.Plan.Recovery.FailureError
		remaining = append(remaining, task.Plan.Recovery.RemainingSteps...)
	} else {
		for _, pending := range steps[failedIndex+1:] {
			remaining = append(remaining, planStepFromTaskStep(pending))
		}
	}
	failedAndPending := append([]types.TaskStep(nil), steps[failedIndex:]...)
	if task.Plan == nil || task.Plan.Recovery == nil {
		failedAndPending = failedAndPending[:1]
	}
	e.emitWithSession(taskID, task.ConversationID, "task.repairing", map[string]any{
		"step_id": failed.ID, "round": round, "max_rounds": e.cfg.MaxAIRepairRounds,
		"total_round": totalRound, "max_total_rounds": e.cfg.MaxTotalRepairRounds,
		"error": failed.ErrorMessage, "disabled_tools": disabledTools,
	})
	repairCtx := e.usageContext(e.progressContext(ctx, taskID, task.ConversationID, failed.ID, "repairing"), taskID, task.ConversationID, failed.ID, "repairing")
	outcome, err := repairer.Repair(repairCtx, FailureAnalysisRequest{
		Task: task, FailedStep: failed, Error: failed.ErrorMessage, PreviousFailure: previousFailure,
		CompletedSteps: completed, RemainingSteps: failedAndPending, SupersededSteps: remaining,
		Messages: messages, RepairRound: round, MaxRepairRounds: e.cfg.MaxAIRepairRounds,
		DisabledTools: append([]string(nil), disabledTools...),
	})
	if err != nil {
		return nil, 0, err
	}
	current, err := e.store.GetTask(taskID)
	if err != nil || current.Status != types.TaskRunning {
		return nil, 0, nil
	}
	plan, repairedSteps, err := e.validatePlan(current, outcome)
	if err != nil {
		return nil, 0, fmt.Errorf("修正版计划校验失败：%w", err)
	}
	for _, s := range repairedSteps {
		if containsString(disabledTools, s.ToolName) {
			return nil, 0, fmt.Errorf("修正版计划仍引用了已禁用工具：%s", s.ToolName)
		}
	}
	if task.Plan != nil {
		plan.Deliverable = task.Plan.Deliverable
		plan.Continuation = task.Plan.Continuation
	}
	plan.TotalRepairRounds = totalRound
	plan.DisabledTools = append([]string(nil), disabledTools...)
	if len(repairedSteps) == 0 {
		return nil, 0, errors.New("修复结果没有可执行步骤")
	}
	combined := append([]types.TaskStep(nil), steps[:failedIndex]...)
	combined = append(combined, repairedSteps...)
	if len(combined)+len(remaining) > e.cfg.MaxTaskSteps {
		return nil, 0, fmt.Errorf("修复后的计划超过最大步骤数 %d", e.cfg.MaxTaskSteps)
	}
	plan.Recovery = &types.PlanRecovery{
		FailureError: previousFailure, RemainingSteps: remaining,
		Round: round, MaxRounds: e.cfg.MaxAIRepairRounds,
	}
	plan.Steps = make([]types.PlanStep, 0, len(combined))
	for i := range combined {
		combined[i].TaskID = taskID
		combined[i].Sequence = i + 1
		plan.Steps = append(plan.Steps, types.PlanStep{
			ID: combined[i].ID, Title: combined[i].Title, Type: combined[i].StepType,
			Tool: combined[i].ToolName, Input: combined[i].Input,
		})
	}
	if err := e.store.ReplacePlanFrom(taskID, plan, failedIndex, combined); err != nil {
		return nil, 0, fmt.Errorf("保存修正版计划失败：%w", err)
	}
	restartAt := failedIndex
	_ = e.store.SetTaskCurrentStep(taskID, combined[restartAt].ID)
	_ = e.store.PersistCheckpoint(e.buildCheckpoint(taskID, types.TaskRunning, combined[restartAt].ID))
	e.emitWithSession(taskID, task.ConversationID, "task.repaired", map[string]any{
		"round": round, "max_rounds": e.cfg.MaxAIRepairRounds,
		"replaced_from_step_id": failed.ID, "step_count": len(combined) - restartAt,
	})
	return combined, restartAt, nil
}

func (e *Engine) reconcileAfterRepair(ctx context.Context, taskID string, steps []types.TaskStep, repairer FailureAnalyzer) ([]types.TaskStep, int, error) {
	task, err := e.store.GetTask(taskID)
	if err != nil || task.Status != types.TaskRunning {
		return nil, 0, nil
	}
	if task.Plan == nil || task.Plan.Recovery == nil {
		return steps, len(steps), nil
	}
	completed := make([]types.TaskStep, 0, len(steps))
	for _, step := range steps {
		if step.Status != types.StepCompleted && step.Status != types.StepSkipped {
			return nil, 0, fmt.Errorf("修复步骤 %s 尚未完成", step.ID)
		}
		if step.Status == types.StepCompleted {
			completed = append(completed, step)
		}
	}
	var messages []types.Message
	if task.ConversationID != "" {
		messages, _ = e.store.ListRecentMessages(task.ConversationID, 40)
	}
	recovery := task.Plan.Recovery
	reconcileCtx := e.usageContext(e.progressContext(ctx, taskID, task.ConversationID, "", "reconciling"), taskID, task.ConversationID, "", "reconciling")
	outcome, err := repairer.Reconcile(reconcileCtx, FailureReconcileRequest{
		Task: task, FailureError: recovery.FailureError, CompletedSteps: completed,
		RemainingSteps: append([]types.PlanStep(nil), recovery.RemainingSteps...), Messages: messages,
		RepairRound: recovery.Round, MaxRepairRounds: recovery.MaxRounds,
		DisabledTools: append([]string(nil), task.Plan.DisabledTools...),
	})
	if err != nil {
		return nil, 0, err
	}
	current, err := e.store.GetTask(taskID)
	if err != nil || current.Status != types.TaskRunning {
		return nil, 0, nil
	}
	if outcome == nil {
		return nil, 0, errors.New("修复后计划判断返回空结果")
	}
	var suffixPlan *types.Plan
	if outcome.KeepRemaining {
		suffixPlan = &types.Plan{Goal: task.Plan.Goal, Steps: recovery.RemainingSteps}
	} else if outcome.Plan != nil {
		suffixPlan = outcome.Plan
	} else {
		return nil, 0, errors.New("重规划结果缺少计划")
	}
	goal := strings.TrimSpace(suffixPlan.Goal)
	if goal == "" {
		goal = task.Plan.Goal
	}
	newPlan := &types.Plan{
		Goal:              goal,
		Deliverable:       task.Plan.Deliverable,
		Continuation:      task.Plan.Continuation,
		TotalRepairRounds: task.Plan.TotalRepairRounds,
		DisabledTools:     append([]string(nil), task.Plan.DisabledTools...),
	}
	var suffix []types.TaskStep
	if len(suffixPlan.Steps) > 0 {
		_, suffix, err = e.validatePlan(current, &PlanOutcome{Plan: suffixPlan})
		if err != nil {
			return nil, 0, fmt.Errorf("修复后剩余计划校验失败：%w", err)
		}
		for _, s := range suffix {
			if containsString(task.Plan.DisabledTools, s.ToolName) {
				return nil, 0, fmt.Errorf("修复后剩余计划仍引用了已禁用工具：%s", s.ToolName)
			}
		}
	}
	combined := append([]types.TaskStep(nil), steps...)
	combined = append(combined, suffix...)
	if len(combined) > e.cfg.MaxTaskSteps {
		return nil, 0, fmt.Errorf("修复后计划超过最大步骤数 %d", e.cfg.MaxTaskSteps)
	}
	for i := range combined {
		combined[i].TaskID = taskID
		combined[i].Sequence = i + 1
		newPlan.Steps = append(newPlan.Steps, planStepFromTaskStep(combined[i]))
	}
	if err := e.store.ReplacePlanFrom(taskID, newPlan, len(steps), combined); err != nil {
		return nil, 0, fmt.Errorf("保存修复后计划失败：%w", err)
	}
	restartAt := len(steps)
	nextID := ""
	if restartAt < len(combined) {
		nextID = combined[restartAt].ID
		_ = e.store.SetTaskCurrentStep(taskID, nextID)
	}
	_ = e.store.PersistCheckpoint(e.buildCheckpoint(taskID, types.TaskRunning, nextID))
	e.emitWithSession(taskID, task.ConversationID, "task.reconciled", map[string]any{
		"round": recovery.Round, "kept_remaining": outcome.KeepRemaining,
		"remaining_step_count": len(combined) - restartAt, "reason": outcome.Reason,
	})
	return combined, restartAt, nil
}

func planStepFromTaskStep(step types.TaskStep) types.PlanStep {
	return types.PlanStep{ID: step.ID, Title: step.Title, Type: step.StepType, Tool: step.ToolName, Input: step.Input}
}

func (e *Engine) canAutoRetry(taskID string, step *types.TaskStep, result *types.ToolResult, risk types.RiskLevel) bool {
	if e.cfg.MaxRetries <= 0 || step.Attempt > e.cfg.MaxRetries {
		return false
	}
	if risk > types.RiskL1 || !e.registry.Idempotent(step.ToolName) {
		return false
	}
	if result != nil && result.Data != nil {
		if cancelled, ok := result.Data["cancelled"].(bool); ok && cancelled {
			return false
		}
	}
	return true
}

func (e *Engine) findApprovedApproval(taskID, executionID string, required types.RiskLevel) (*types.Approval, error) {
	if executionID == "" {
		return nil, nil
	}
	approvals, err := e.store.ListApprovalsByTask(taskID)
	if err != nil {
		return nil, err
	}
	for i := range approvals {
		a := approvals[i]
		if a.ExecutionID == executionID && a.Status == types.ApprovalApproved {
			if required >= types.RiskL4 || a.RiskLevel >= required {
				return &a, nil
			}
		}
	}
	return nil, nil
}

func (e *Engine) denyStep(task *types.Task, step *types.TaskStep, raw json.RawMessage, decision security.Decision) stepOutcome {
	now := types.NowMS()
	if step.ExecutionID == "" {
		step.ExecutionID = types.NewID("exec")
	}
	step.Status = types.StepFailed
	step.ErrorMessage = decision.Reason
	step.StartedAt = now
	step.CompletedAt = now
	step.RiskLevel = decision.Risk
	_ = e.store.UpdateTaskStep(step)
	execRec := &types.ToolExecution{
		ID: step.ExecutionID, TaskID: task.ID, StepID: step.ID, ToolName: step.ToolName,
		Status: "denied", Input: step.Input, RiskLevel: decision.Risk, Attempt: step.Attempt,
		StartedAt: now, CompletedAt: now, ErrorMessage: decision.Reason,
		Output: &types.ToolResult{Success: false, Error: decision.Reason, Data: map[string]any{"rule": decision.Rule, "risk": decision.Risk}},
	}
	if err := e.store.CreateToolExecution(execRec); err != nil {
		e.logger.Error("persist denied execution failed", "task_id", task.ID, "error", err)
	}
	e.emitWithSession(task.ID, task.ConversationID, "tool.failed", map[string]any{
		"step_id": step.ID, "tool": step.ToolName, "execution_id": step.ExecutionID,
		"error": decision.Reason, "rule": decision.Rule, "denied": true, "risk": decision.Risk,
	})
	e.emitWithSession(task.ID, task.ConversationID, "task.step.failed", map[string]any{
		"step_id": step.ID, "tool": step.ToolName, "error": decision.Reason,
	})
	if decision.Rule == "path.not_found" {
		// Missing files inside the authorized workspace are recoverable
		// planning errors, not security violations. Hand them back to AI repair
		// so the planner can inspect prior tool output (e.g. filesystem.list)
		// and retry with the actual path instead of aborting the task.
		return outcomeNeedsRepair
	}
	e.failTask(task.ID, decision.Reason, types.TaskRunning)
	return outcomeFailed
}

func (e *Engine) requestApproval(task *types.Task, step *types.TaskStep, raw json.RawMessage, decision security.Decision) stepOutcome {
	now := types.NowMS()
	if step.ExecutionID == "" {
		step.ExecutionID = types.NewID("exec")
	}
	step.Status = types.StepWaitingApproval
	step.RiskLevel = decision.Risk
	step.ErrorMessage = ""
	if step.StartedAt == 0 {
		step.StartedAt = now
	}
	step.CompletedAt = 0
	if err := e.store.UpdateTaskStep(step); err != nil {
		e.failTask(task.ID, "保存审批步骤失败："+err.Error(), types.TaskRunning)
		return outcomeFailed
	}
	execRec, err := e.store.GetToolExecution(step.ExecutionID)
	if errors.Is(err, storage.ErrNotFound) {
		execRec = &types.ToolExecution{
			ID: step.ExecutionID, TaskID: task.ID, StepID: step.ID, ToolName: step.ToolName,
			Status: "waiting_approval", Input: step.Input, RiskLevel: decision.Risk, Attempt: step.Attempt, StartedAt: now,
		}
		if err := e.store.CreateToolExecution(execRec); err != nil {
			e.failTask(task.ID, "创建审批执行记录失败："+err.Error(), types.TaskRunning)
			return outcomeFailed
		}
	} else if err != nil {
		e.failTask(task.ID, "读取审批执行记录失败："+err.Error(), types.TaskRunning)
		return outcomeFailed
	} else {
		execRec.Status = "waiting_approval"
		execRec.ErrorMessage = ""
		execRec.CompletedAt = 0
		execRec.RiskLevel = decision.Risk
		if err := e.store.UpdateToolExecution(execRec); err != nil {
			e.failTask(task.ID, "更新审批执行记录失败："+err.Error(), types.TaskRunning)
			return outcomeFailed
		}
	}
	summary := security.SummarizeInput(step.Input)
	if toolImpl, getErr := e.registry.Get(step.ToolName); getErr == nil {
		if previewer, ok := toolImpl.(tool.Previewer); ok {
			if preview := strings.TrimSpace(previewer.Preview(raw)); preview != "" {
				summary = preview
			}
		}
	}
	approval := &types.Approval{
		ID: types.NewID("appr"), TaskID: task.ID, StepID: step.ID, ExecutionID: step.ExecutionID,
		ToolName: step.ToolName, RiskLevel: decision.Risk, Reason: decision.Reason,
		Summary: summary, Input: step.Input, Status: types.ApprovalPending, RequestedAt: now,
	}
	if err := e.store.CreateApproval(approval); err != nil {
		e.failTask(task.ID, "创建审批请求失败："+err.Error(), types.TaskRunning)
		return outcomeFailed
	}
	ok, err := e.transition(task.ID, types.TaskWaitingApproval, decision.Reason, types.TaskRunning)
	if err != nil || !ok {
		_, _ = e.store.DecideApproval(approval.ID, types.ApprovalCancelled, "任务状态已变化", types.NowMS())
		execRec.Status = "interrupted"
		execRec.ErrorMessage = "任务状态在请求审批前发生变化"
		execRec.CompletedAt = types.NowMS()
		_ = e.store.UpdateToolExecution(execRec)
		return outcomeStopped
	}
	payload := map[string]any{
		"approval_id": approval.ID, "task_id": task.ID, "step_id": step.ID, "execution_id": step.ExecutionID,
		"tool": step.ToolName, "risk": decision.Risk, "risk_name": decision.Risk.String(),
		"reason": decision.Reason, "summary": summary, "input": step.Input,
	}
	e.emitWithSession(task.ID, task.ConversationID, "approval.requested", payload)
	e.emitWithSession(task.ID, task.ConversationID, "task.waiting_approval", map[string]any{
		"from": types.TaskRunning, "to": types.TaskWaitingApproval, "approval_id": approval.ID, "reason": decision.Reason,
	})
	_ = e.store.PersistCheckpoint(e.buildCheckpoint(task.ID, types.TaskWaitingApproval, step.ID))
	return outcomeWaitingApproval
}

func (e *Engine) buildCheckpoint(taskID string, status types.TaskStatus, currentStepID string) *types.Checkpoint {
	steps, _ := e.store.ListTaskSteps(taskID)
	completed := make([]string, 0, len(steps))
	refs := make(map[string]string)
	for _, step := range steps {
		if step.Status == types.StepCompleted {
			completed = append(completed, step.ID)
			refs[step.ID] = fmt.Sprintf("task:%s/step:%s", taskID, step.ID)
		}
	}
	cp := &types.Checkpoint{
		TaskID: taskID, TaskStatus: status, CurrentStepID: currentStepID,
		CompletedSteps: completed, OutputRefs: refs, LastPersistedAt: types.NowMS(),
	}
	if task, err := e.store.GetTask(taskID); err == nil {
		cp.ContextSnapshot = map[string]any{
			"title": task.Title, "conversation_id": task.ConversationID, "workspace": task.Workspace,
			"plan_goal": planGoal(task.Plan),
		}
	}
	return cp
}

func planGoal(plan *types.Plan) string {
	if plan == nil {
		return ""
	}
	return plan.Goal
}

func (e *Engine) finalizeSuccess(ctx context.Context, taskID, continuationReason string) {
	task, err := e.store.GetTask(taskID)
	if err != nil || task.Status != types.TaskRunning {
		return
	}
	steps, err := e.store.ListTaskSteps(taskID)
	if err != nil {
		e.failTask(taskID, "读取最终步骤失败："+err.Error(), types.TaskRunning)
		return
	}
	outputs := collectStepOutputs(steps)
	state := deliverableState(task)
	content := ""
	if e.planner != nil {
		e.emitWithSession(taskID, task.ConversationID, "task.finalizing", map[string]any{
			"message": "正在汇总执行结果并生成最终回复",
		})
		progressCtx := e.progressContext(ctx, taskID, task.ConversationID, "", "finalizing")
		usageCtx := e.usageContext(progressCtx, taskID, task.ConversationID, "", "finalizing")
		streamCtx, finishStream := e.streamContext(usageCtx, taskID, task.ConversationID)
		content, _ = e.planner.Finalize(streamCtx, FinalizeRequest{
			Task: task, Steps: steps, DeliverableState: state, ContinuationReason: continuationReason,
		})
		// Emit done so any live UI bubble clears cleanly even if Finalize
		// returned empty or the task is stopping before completeTask runs.
		finishStream(true)
	}
	if e.isStopping() || ctx.Err() != nil {
		return
	}
	if strings.TrimSpace(content) == "" {
		if strings.TrimSpace(continuationReason) != "" {
			content = "检查说明：" + strings.TrimSpace(continuationReason)
		} else {
			content = fallbackSummary(outputs)
		}
	}
	content = prependDeliverableWarnings(task, state, content)
	e.completeTask(taskID, content, outputs)
}

func collectStepOutputs(steps []types.TaskStep) []types.StepOutput {
	outputs := make([]types.StepOutput, 0, len(steps))
	for _, step := range steps {
		if step.Status != types.StepCompleted {
			continue
		}
		outputs = append(outputs, types.StepOutput{
			StepID: step.ID, Title: step.Title, ToolName: step.ToolName,
			Output: extractResultText(step.Output), Success: true,
		})
	}
	return outputs
}

func extractResultText(v any) string {
	switch typed := v.(type) {
	case *types.ToolResult:
		if typed == nil {
			return ""
		}
		if typed.Output != "" {
			return typed.Output
		}
		return typed.Error
	case map[string]any:
		if output, ok := typed["output"].(string); ok && output != "" {
			return output
		}
		if errText, ok := typed["error"].(string); ok {
			return errText
		}
	}
	if v == nil {
		return ""
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(raw)
}

func fallbackSummary(outputs []types.StepOutput) string {
	if len(outputs) == 0 {
		return "任务已完成。"
	}
	if len(outputs) == 1 {
		if strings.TrimSpace(outputs[0].Output) == "" {
			return "任务已完成。"
		}
		return outputs[0].Output
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("已完成 %d 个步骤：\n", len(outputs)))
	for i, output := range outputs {
		if output.Output == "" {
			continue
		}
		b.WriteString(fmt.Sprintf("\n%d. %s\n%s\n", i+1, output.Title, output.Output))
	}
	return strings.TrimSpace(b.String())
}

func (e *Engine) completeTask(taskID, content string, outputs []types.StepOutput) {
	e.finalizeMu.Lock()
	defer e.finalizeMu.Unlock()
	task, err := e.store.GetTask(taskID)
	if err != nil || task.Status != types.TaskRunning {
		return
	}
	content = strings.TrimSpace(content)
	if content == "" {
		content = "任务已完成。"
	}
	now := types.NowMS()
	result := &types.TaskResult{Status: types.TaskCompleted, Content: content, Outputs: outputs, FinishedAt: now}
	ok, err := e.store.FinishTask(taskID, types.TaskCompleted, "", result, "", types.TaskRunning)
	if err != nil {
		e.logger.Error("finish completed task failed", "task_id", taskID, "error", err)
		return
	}
	if !ok {
		return
	}
	task.Status = types.TaskCompleted
	task.ErrorMessage = ""
	task.Result = result
	task.CurrentStepID = ""
	task.CompletedAt = now
	task.UpdatedAt = now
	_ = e.store.PersistCheckpoint(e.buildCheckpoint(taskID, types.TaskCompleted, ""))
	e.emitWithSession(taskID, task.ConversationID, "task.completed", map[string]any{
		"status": types.TaskCompleted, "content_preview": truncateRunes(content, 600), "output_count": len(outputs),
	})
	e.addAssistantMessage(task, content)
	e.notifyTerminal(task, result)
}

func (e *Engine) failTask(taskID, errorMessage string, from ...types.TaskStatus) {
	e.finalizeMu.Lock()
	defer e.finalizeMu.Unlock()
	if strings.TrimSpace(errorMessage) == "" {
		errorMessage = "任务执行失败"
	}
	task, err := e.store.GetTask(taskID)
	if err != nil || task.Status.Terminal() {
		return
	}
	if len(from) > 0 && !containsStatus(from, task.Status) {
		return
	}
	steps, _ := e.store.ListTaskSteps(taskID)
	outputs := collectStepOutputs(steps)
	now := types.NowMS()
	result := &types.TaskResult{
		Status: types.TaskFailed, Content: "任务执行失败：" + errorMessage,
		Outputs: outputs, Error: errorMessage, FinishedAt: now,
	}
	ok, err := e.store.FinishTask(taskID, types.TaskFailed, errorMessage, result, task.CurrentStepID, task.Status)
	if err != nil {
		e.logger.Error("finish failed task failed", "task_id", taskID, "error", err)
		return
	}
	if !ok {
		return
	}
	task.Status = types.TaskFailed
	task.ErrorMessage = errorMessage
	task.Result = result
	task.CompletedAt = now
	task.UpdatedAt = now
	for i := range steps {
		if steps[i].Status == types.StepPending || steps[i].Status == types.StepRetrying {
			steps[i].Status = types.StepSkipped
			steps[i].CompletedAt = now
			_ = e.store.UpdateTaskStep(&steps[i])
		}
	}
	_ = e.store.PersistCheckpoint(e.buildCheckpoint(taskID, types.TaskFailed, task.CurrentStepID))
	e.emitWithSession(taskID, task.ConversationID, "task.failed", map[string]any{
		"status": types.TaskFailed, "error": errorMessage, "completed_steps": len(outputs),
	})
	e.addAssistantMessage(task, result.Content)
	e.notifyTerminal(task, result)
}

func (e *Engine) addAssistantMessage(task *types.Task, content string) {
	if task == nil || task.ConversationID == "" || strings.TrimSpace(content) == "" {
		return
	}
	message := &types.Message{
		ID: types.NewID("msg"), ConversationID: task.ConversationID, Role: "assistant",
		Content: content, TaskID: task.ID, CreatedAt: types.NowMS(),
	}
	if err := e.store.CreateMessage(message); err != nil {
		e.logger.Error("persist assistant message failed", "task_id", task.ID, "error", err)
		return
	}
	e.publish(events.New(events.TypeMessageCreated, task.ID, task.ConversationID, map[string]any{"message": message}))
}

func (e *Engine) notifyTerminal(task *types.Task, result *types.TaskResult) {
	e.notifierMu.RLock()
	fn := e.notifier
	e.notifierMu.RUnlock()
	if fn != nil {
		fn(task, result)
	}
}

// WaitForTerminal is a polling helper for tests and CLI verification. Callers
// should normally subscribe to events instead.
func (e *Engine) WaitForTerminal(ctx context.Context, taskID string, timeout time.Duration) (*types.Task, error) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		e.finalizeMu.RLock()
		task, err := e.store.GetTask(taskID)
		e.finalizeMu.RUnlock()
		if err != nil {
			return nil, err
		}
		if task.Status.Terminal() {
			return task, nil
		}
		select {
		case <-ctx.Done():
			return task, ctx.Err()
		case <-deadline.C:
			return task, fmt.Errorf("task %s did not finish within %s (status=%s)", taskID, timeout, task.Status)
		case <-ticker.C:
		}
	}
}
