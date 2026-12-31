// Package events defines the single event envelope used by persistence, the
// in-process bus, Wails event gateway and the future remote gateway.
package events

import "github.com/snowtraces/youyou/pkg/types"

type Event struct {
	ID        string         `json:"id"`
	Type      string         `json:"type"`
	TaskID    string         `json:"task_id,omitempty"`
	SessionID string         `json:"session_id,omitempty"`
	Timestamp int64          `json:"timestamp"`
	Payload   map[string]any `json:"payload,omitempty"`
}

func New(eventType, taskID, sessionID string, payload map[string]any) Event {
	return Event{
		ID:        types.NewID("evt"),
		Type:      eventType,
		TaskID:    taskID,
		SessionID: sessionID,
		Timestamp: types.NowMS(),
		Payload:   payload,
	}
}
