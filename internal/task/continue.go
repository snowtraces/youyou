package task

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/snowtraces/youyou/pkg/types"
)

// continueOrFinalize gives the planner a chance to look at the actual tool
// evidence and the final artifact after the current plan has run. It may add
// follow-up steps (fetch the pages whose links search just returned, fill the
// real data, re-read the deliverable and repair it). Only when the planner
// reports no further steps, or the bounded continuation budget is exhausted,
// does the task move to final reply generation.
func (e *Engine) continueOrFinalize(ctx context.Context, taskID string) {
	task, err := e.store.GetTask(taskID)
	if err != nil || task.Status != types.TaskRunning {
		return
	}
	continuation, ok := e.planner.(ContinuationPlanner)
	if !ok || task.Plan == nil {
		e.finalizeSuccess(ctx, taskID, "")
		return
	}
	rounds := 0
	if task.Plan.Continuation != nil {
		rounds = task.Plan.Continuation.Round
	}
	if rounds >= e.cfg.MaxContinuationRounds {
		e.finalizeSuccess(ctx, taskID,
			fmt.Sprintf("已完成 %d 轮自动续规划并达到上限；如果交付物仍有占位、缺数或未核验，请在最终回复如实说明未完成。", rounds))
		return
	}
	steps, err := e.store.ListTaskSteps(taskID)
	if err != nil {
		e.finalizeSuccess(ctx, taskID, "无法读取已完成步骤，未能自动复查交付物。")
		return
	}
	for _, step := range steps {
		if step.Status != types.StepCompleted && step.Status != types.StepSkipped {
			return
		}
	}
	var messages []types.Message
	if task.ConversationID != "" {
		messages, _ = e.store.ListRecentMessages(task.ConversationID, 20)
	}
	round := rounds + 1
	msg := "正在根据结果规划下一步"
	if round > 1 {
		msg = fmt.Sprintf("正在根据结果规划下一步（第 %d 轮）", round)
	}
	e.emitWithSession(taskID, task.ConversationID, "task.continuing", map[string]any{
		"round": round, "max_rounds": e.cfg.MaxContinuationRounds,
		"message": msg,
	})
	continueCtx := e.usageContext(e.progressContext(ctx, taskID, task.ConversationID, "", "continuing"), taskID, task.ConversationID, "", "continuing")
	outcome, err := continuation.Continue(continueCtx, ContinueRequest{
		Task: task, Messages: messages, Steps: steps,
		DeliverableState: deliverableState(task), Round: round, MaxRounds: e.cfg.MaxContinuationRounds,
		MaxSteps: e.cfg.MaxTaskSteps,
	})
	if e.isStopping() || ctx.Err() != nil {
		return
	}
	current, getErr := e.store.GetTask(taskID)
	if getErr != nil || current.Status != types.TaskRunning {
		return
	}
	if err != nil {
		e.logger.Warn("continuation planning failed", "task_id", taskID, "round", round, "error", err)
		e.finalizeSuccess(ctx, taskID, "自动复查规划失败（"+err.Error()+"），未能确认交付物是否完整；如果交付物仍不完整，最终回复必须如实说明。")
		return
	}
	if outcome == nil || outcome.Plan == nil || len(outcome.Plan.Steps) == 0 {
		reason := ""
		if outcome != nil {
			reason = strings.TrimSpace(outcome.DirectResponse)
		}
		e.finalizeSuccess(ctx, taskID, reason)
		return
	}
	validated, newSteps, err := e.validatePlan(current, outcome)
	if err != nil {
		e.logger.Warn("continuation plan validation failed", "task_id", taskID, "round", round, "error", err)
		e.finalizeSuccess(ctx, taskID, "续规划返回的步骤未通过校验（"+err.Error()+"）；如果交付物仍不完整，最终回复必须如实说明。")
		return
	}
	filtered := filterDuplicateFollowUps(steps, newSteps)
	if len(filtered) == 0 {
		e.finalizeSuccess(ctx, taskID, "续规划返回的步骤都与已完成读步骤重复，已跳过以免空转重试；若交付物仍未满足要求，请在最终回复如实说明未完成。")
		return
	}
	newSteps = filtered
	if len(steps)+len(newSteps) > e.cfg.MaxTaskSteps {
		e.finalizeSuccess(ctx, taskID, fmt.Sprintf(
			"续规划需要追加 %d 步，但超过总步骤上限 %d；如果交付物仍不完整，最终回复必须如实说明。",
			len(newSteps), e.cfg.MaxTaskSteps))
		return
	}
	newPlan := &types.Plan{
		Goal:        task.Plan.Goal,
		Deliverable: task.Plan.Deliverable,
		Continuation: &types.PlanContinuation{
			Round: round, MaxRounds: e.cfg.MaxContinuationRounds,
		},
	}
	if nextGoal := strings.TrimSpace(validated.Goal); nextGoal != "" && nextGoal != newPlan.Goal {
		newPlan.Goal = nextGoal
	}
	for i := range newSteps {
		newSteps[i].TaskID = taskID
		newSteps[i].Sequence = len(steps) + i + 1
	}
	for i := range steps {
		newPlan.Steps = append(newPlan.Steps, planStepFromTaskStep(steps[i]))
	}
	for i := range newSteps {
		newPlan.Steps = append(newPlan.Steps, planStepFromTaskStep(newSteps[i]))
	}
	// Append only the new suffix. Earlier steps (and their tool_executions,
	// which cascade from step_id) are the evidence this continuation used and
	// must survive for inspection, subsequent rounds, and crash recovery.
	if err := e.store.AppendPlanSteps(taskID, newPlan, newSteps); err != nil {
		e.logger.Warn("persist continuation plan failed", "task_id", taskID, "round", round, "error", err)
		e.finalizeSuccess(ctx, taskID, "续规划步骤保存失败（"+err.Error()+"）；如果交付物仍不完整，最终回复必须如实说明。")
		return
	}
	reloaded, getErr := e.store.GetTask(taskID)
	if getErr != nil || reloaded.Status != types.TaskRunning {
		return
	}
	e.emitWithSession(taskID, task.ConversationID, "task.continued", map[string]any{
		"round": round, "max_rounds": e.cfg.MaxContinuationRounds,
		"step_count": len(newSteps), "reason": strings.TrimSpace(outcome.DirectResponse),
		"deliverable": task.Plan.Deliverable,
	})
	_ = e.store.SetTaskCurrentStep(taskID, newSteps[0].ID)
	_ = e.store.PersistCheckpoint(e.buildCheckpoint(taskID, types.TaskRunning, newSteps[0].ID))
	e.executePlan(ctx, taskID)
}

func stepInvocationKey(toolName string, input map[string]any) string {
	raw, _ := json.Marshal(input)
	return toolName + "\x00" + string(raw)
}

// readOnlyInvocation reports tools that cannot change workspace or external
// state. Repeating a read immediately after only other reads adds no evidence;
// the same read after a write/shell step is allowed because the state changed.
func readOnlyInvocation(toolName string) bool {
	switch toolName {
	case "filesystem.read", "filesystem.list", "filesystem.search", "filesystem.stat",
		"web.search", "web.fetch", "memory.list", "task.list", "schedule.list":
		return true
	default:
		return false
	}
}

// filterDuplicateFollowUps drops follow-up invocations that exactly repeat a
// completed read when nothing has changed since. validatePlan assigns fresh
// IDs, so without this check a model could loop on "read the same URL again"
// until the continuation budget is exhausted. A repeat after a write or shell
// step is kept (for example re-reading the report that was just rewritten).
func filterDuplicateFollowUps(existing, candidates []types.TaskStep) []types.TaskStep {
	history := make([]types.TaskStep, 0, len(existing)+len(candidates))
	fetchedURLs := make(map[string]int)
	for _, step := range existing {
		if step.Status == types.StepCompleted {
			history = append(history, step)
			if step.ToolName == "web.fetch" {
				if u, maxChars := fetchCallKey(step.Input); u != "" {
					if maxChars > fetchedURLs[u] {
						fetchedURLs[u] = maxChars
					}
				}
			}
		}
	}
	accepted := make([]types.TaskStep, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.ToolName == "web.fetch" {
			if u, maxChars := fetchCallKey(candidate.Input); u != "" {
				if prevMax, seen := fetchedURLs[u]; seen && maxChars <= prevMax {
					continue
				}
				fetchedURLs[u] = maxChars
			}
			history = append(history, candidate)
			accepted = append(accepted, candidate)
			continue
		}
		if !readOnlyInvocation(candidate.ToolName) {
			// Never suppress a write, shell command or other state-changing
			// tool: an identical call may be intentional (retry, rebuild,
			// polling) and only the model can judge that.
			history = append(history, candidate)
			accepted = append(accepted, candidate)
			continue
		}
		key := stepInvocationKey(candidate.ToolName, candidate.Input)
		duplicate := false
		for i := len(history) - 1; i >= 0; i-- {
			if history[i].ToolName != candidate.ToolName || stepInvocationKey(history[i].ToolName, history[i].Input) != key {
				continue
			}
			duplicate = true
			for j := i + 1; j < len(history); j++ {
				if !readOnlyInvocation(history[j].ToolName) {
					duplicate = false
					break
				}
			}
			break
		}
		if duplicate {
			continue
		}
		history = append(history, candidate)
		accepted = append(accepted, candidate)
	}
	return accepted
}

func fetchCallKey(input map[string]any) (string, int) {
	if input == nil {
		return "", 0
	}
	rawURL, _ := input["url"].(string)
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return "", 0
	}
	maxChars := 12000
	switch v := input["max_chars"].(type) {
	case float64:
		if v > 0 {
			maxChars = int(v)
		}
	case int:
		if v > 0 {
			maxChars = v
		}
	}
	return u, maxChars
}
