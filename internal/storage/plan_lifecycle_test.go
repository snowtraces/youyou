package storage

import (
	"errors"
	"testing"

	"github.com/snowtraces/youyou/pkg/types"
)

func TestAppendPlanStepsPreservesHistoryAndRequiresRunningStatus(t *testing.T) {
	s := openTestStore(t)
	now := types.NowMS()
	task := &types.Task{
		ID: "task-lifecycle", Title: "continuation", Status: types.TaskRunning, Source: "test",
		CreatedAt: now, UpdatedAt: now,
	}
	if err := s.CreateTask(task); err != nil {
		t.Fatal(err)
	}
	step1 := types.TaskStep{
		ID: "step-1", TaskID: task.ID, Sequence: 1, Title: "first", StepType: "tool",
		ToolName: "filesystem.read", Status: types.StepCompleted, Attempt: 1,
		StartedAt: now, CompletedAt: now, ExecutionID: "exec-1",
	}
	firstPlan := &types.Plan{Goal: "goal", Steps: []types.PlanStep{{ID: step1.ID, Title: step1.Title, Type: "tool", Tool: step1.ToolName}}}
	if err := s.ReplacePlan(task.ID, firstPlan, []types.TaskStep{step1}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateToolExecution(&types.ToolExecution{
		ID: "exec-1", TaskID: task.ID, StepID: step1.ID, ToolName: "filesystem.read",
		Status: "succeeded", Attempt: 1, StartedAt: now, CompletedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	step2 := types.TaskStep{
		ID: "step-2", TaskID: task.ID, Sequence: 2, Title: "follow-up", StepType: "tool",
		ToolName: "filesystem.read", Status: types.StepPending, Attempt: 1,
	}
	secondPlan := &types.Plan{
		Goal: "goal",
		Steps: []types.PlanStep{
			{ID: step1.ID, Title: step1.Title, Type: "tool", Tool: step1.ToolName},
			{ID: step2.ID, Title: step2.Title, Type: "tool", Tool: step2.ToolName},
		},
	}
	if err := s.AppendPlanSteps(task.ID, secondPlan, []types.TaskStep{step2}); err != nil {
		t.Fatalf("append pending step: %v", err)
	}
	steps, err := s.ListTaskSteps(task.ID)
	if err != nil || len(steps) != 2 {
		t.Fatalf("expected both old and appended steps, got %+v err=%v", steps, err)
	}
	executions, err := s.ListToolExecutionsByTask(task.ID)
	if err != nil || len(executions) != 1 || executions[0].StepID != step1.ID {
		t.Fatalf("append must keep the earlier step's tool execution, got %+v err=%v", executions, err)
	}
	if err := s.SetTaskCurrentStep(task.ID, step2.ID); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.FinishTask(task.ID, types.TaskCancelled, "", &types.TaskResult{Status: types.TaskCancelled}, step2.ID, types.TaskRunning); err != nil || !ok {
		t.Fatalf("cancel task: ok=%v err=%v", ok, err)
	}
	// A stale RUNNING checkpoint and a continuation append racing with cancel
	// must not overwrite the cancelled task or re-add pending work.
	if err := s.PersistCheckpoint(&types.Checkpoint{
		TaskID: task.ID, TaskStatus: types.TaskRunning, CurrentStepID: step1.ID, LastPersistedAt: types.NowMS(),
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale RUNNING checkpoint after cancel should conflict, got %v", err)
	}
	step3 := step2
	step3.ID = "step-3"
	step3.Sequence = 3
	if err := s.AppendPlanSteps(task.ID, &types.Plan{
		Goal:  "goal",
		Steps: append(secondPlan.Steps, types.PlanStep{ID: step3.ID, Title: step3.Title, Type: "tool", Tool: step3.ToolName}),
	}, []types.TaskStep{step3}); !errors.Is(err, ErrConflict) {
		t.Fatalf("append after cancel should conflict, got %v", err)
	}
	final, err := s.GetTask(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if final.Status != types.TaskCancelled || final.CurrentStepID != step2.ID {
		t.Fatalf("cancelled task was modified by stale continuation writes: %+v", final)
	}
	steps, err = s.ListTaskSteps(task.ID)
	if err != nil || len(steps) != 2 {
		t.Fatalf("cancelled task should still have exactly two steps, got %+v err=%v", steps, err)
	}
}
