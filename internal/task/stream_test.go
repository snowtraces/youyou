package task

import (
	"context"
	"strings"
	"testing"
	"time"

	event "github.com/snowtraces/youyou/internal/bus"
	"github.com/snowtraces/youyou/pkg/events"
)

func drainEvents(ch <-chan events.Event) []events.Event {
	var out []events.Event
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return out
			}
			if ev.Type == "message.stream" {
				out = append(out, ev)
			}
		default:
			return out
		}
	}
}

func TestStreamContextPublishesThrottledDeltasAndDone(t *testing.T) {
	bus := event.NewBus()
	ch, cancel := bus.Subscribe(32)
	defer cancel()

	e := &Engine{bus: bus}
	ctx, finish := e.streamContext(context.Background(), "task_1", "conv_1")
	if !HasStream(ctx) {
		t.Fatal("expected HasStream to be true")
	}

	// First chunk emits immediately.
	ReportStreamDelta(ctx, "你好")
	// Rapid subsequent chunks coalesce into the next flush.
	ReportStreamDelta(ctx, "，")
	ReportStreamDelta(ctx, "世界")
	time.Sleep(streamFlushInterval + 20*time.Millisecond)
	finish(true)

	got := drainEvents(ch)
	if len(got) < 2 {
		t.Fatalf("expected at least 2 message.stream events, got %d", len(got))
	}
	var combined strings.Builder
	sawDone := false
	for _, ev := range got {
		if d, ok := ev.Payload["delta"].(string); ok {
			combined.WriteString(d)
		}
		if done, ok := ev.Payload["done"].(bool); ok && done {
			sawDone = true
		}
		if ev.TaskID != "task_1" || ev.SessionID != "conv_1" {
			t.Fatalf("unexpected identifiers: task=%q session=%q", ev.TaskID, ev.SessionID)
		}
	}
	if combined.String() != "你好，世界" {
		t.Fatalf("combined delta = %q, want %q", combined.String(), "你好，世界")
	}
	if !sawDone {
		t.Fatal("expected final event with done=true")
	}
}

func TestStreamContextResetClearsInFlightFlag(t *testing.T) {
	bus := event.NewBus()
	ch, cancel := bus.Subscribe(32)
	defer cancel()

	e := &Engine{bus: bus}
	ctx, finish := e.streamContext(context.Background(), "task_2", "conv_2")
	ReportStreamDelta(ctx, "partial")
	ReportStreamReset(ctx)
	finish(true)

	got := drainEvents(ch)
	resets := 0
	for _, ev := range got {
		if r, ok := ev.Payload["reset"].(bool); ok && r {
			resets++
		}
	}
	if resets != 1 {
		t.Fatalf("expected 1 reset event, got %d", resets)
	}
}
