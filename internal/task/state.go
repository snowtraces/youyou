package task

import "github.com/snowtraces/youyou/pkg/types"

var allowedTransitions = map[types.TaskStatus]map[types.TaskStatus]bool{
	types.TaskPending: {
		types.TaskPlanning: true, types.TaskCancelled: true,
	},
	types.TaskPlanning: {
		types.TaskRunning: true, types.TaskFailed: true, types.TaskCancelled: true,
		// Recovery-only: no tool has run at this point, so replanning is safe.
		types.TaskPending: true,
	},
	types.TaskRunning: {
		types.TaskWaitingApproval: true, types.TaskWaitingInput: true, types.TaskRetrying: true,
		types.TaskCompleted: true, types.TaskFailed: true, types.TaskPaused: true, types.TaskCancelled: true,
	},
	types.TaskWaitingApproval: {
		types.TaskRunning: true, types.TaskCancelled: true,
	},
	types.TaskWaitingInput: {
		types.TaskRunning: true, types.TaskCancelled: true,
	},
	types.TaskPaused: {
		types.TaskRunning: true, types.TaskCancelled: true,
	},
	types.TaskRetrying: {
		types.TaskRunning: true, types.TaskFailed: true, types.TaskCancelled: true, types.TaskPaused: true,
	},
}

func CanTransition(from, to types.TaskStatus) bool {
	return allowedTransitions[from][to]
}
