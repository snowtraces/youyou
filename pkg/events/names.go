package events

// Canonical event type identifiers published on the event bus.
const (
	TypeConversationCreated = "conversation.created"
	TypeConversationUpdated = "conversation.updated"
	TypeConversationDeleted = "conversation.deleted"

	TypeMessageCreated = "message.created"
	TypeMessageStream  = "message.stream"

	TypeMemoryCreated     = "memory.created"
	TypeMemoryUpdated     = "memory.updated"
	TypeMemoryDeleted     = "memory.deleted"
	TypeMemoryTreeUpdated = "memory.tree.updated"

	TypeNotificationCreated = "notification.created"
	TypeNotificationClicked = "notification.clicked"

	TypeScheduleTriggered  = "schedule.triggered"
	TypeScheduleSkipped    = "schedule.skipped"
	TypeScheduleRunUpdated = "schedule.run_updated"

	TypeTaskStarted    = "task.started"
	TypeTaskCheckpoint = "task.checkpoint"

	TypeVoiceProgress = "voice.progress"
	TypeVoiceAssets   = "voice.assets"

	TypeCUAStop         = "cua.estop"
	TypeCUAGrant        = "cua.grant"
	TypeCUAGrantRevoked = "cua.grant.revoked"
)
