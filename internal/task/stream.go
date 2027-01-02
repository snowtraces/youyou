package task

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/snowtraces/youyou/pkg/events"
)

// StreamUpdate describes a live, non-persisted token stream update emitted
// while generating an assistant message (for example during task finalization).
type StreamUpdate struct {
	Delta string
	Reset bool
	Done  bool
}

type StreamFunc func(StreamUpdate)

type streamContextKey struct{}

// WithStream attaches a live token stream reporter to ctx. Passing nil returns
// ctx unchanged.
func WithStream(ctx context.Context, fn StreamFunc) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, streamContextKey{}, fn)
}

// HasStream reports whether ctx carries a live token stream reporter.
func HasStream(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	fn, ok := ctx.Value(streamContextKey{}).(StreamFunc)
	return ok && fn != nil
}

// ReportStreamDelta emits an incremental text chunk to any stream reporter on
// ctx. Empty deltas are ignored.
func ReportStreamDelta(ctx context.Context, delta string) {
	if ctx == nil || delta == "" {
		return
	}
	fn, ok := ctx.Value(streamContextKey{}).(StreamFunc)
	if !ok || fn == nil {
		return
	}
	fn(StreamUpdate{Delta: delta})
}

// ReportStreamReset clears the in-flight streamed buffer on the UI before a
// retry or after a partial stream error.
func ReportStreamReset(ctx context.Context) {
	if ctx == nil {
		return
	}
	fn, ok := ctx.Value(streamContextKey{}).(StreamFunc)
	if !ok || fn == nil {
		return
	}
	fn(StreamUpdate{Reset: true})
}

const streamFlushInterval = 35 * time.Millisecond

// streamContext attaches a throttled live token stream publisher to ctx.
// Unlike emitWithSession, message.stream events are published straight to the
// in-memory event bus and are never persisted to task_events in SQLite.
func (e *Engine) streamContext(ctx context.Context, taskID, sessionID string) (context.Context, func(done bool)) {
	var (
		mu       sync.Mutex
		buf      strings.Builder
		sentAny  bool
		lastSent time.Time
		timer    *time.Timer
		closed   bool
	)

	publishLocked := func(reset, done bool) {
		delta := buf.String()
		buf.Reset()
		if !reset && !done && delta == "" {
			return
		}
		if reset {
			sentAny = false
		}
		if delta != "" {
			sentAny = true
		}
		lastSent = time.Now()
		payload := map[string]any{
			"task_id":         taskID,
			"conversation_id": sessionID,
		}
		if delta != "" {
			payload["delta"] = delta
		}
		if reset {
			payload["reset"] = true
		}
		if done {
			payload["done"] = true
		}
		e.publish(events.New(events.TypeMessageStream, taskID, sessionID, payload))
	}

	stopTimerLocked := func() {
		if timer != nil {
			timer.Stop()
			timer = nil
		}
	}

	fn := func(update StreamUpdate) {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return
		}
		if update.Reset {
			buf.Reset()
			stopTimerLocked()
			if sentAny {
				publishLocked(true, false)
			}
			return
		}
		if update.Delta != "" {
			buf.WriteString(update.Delta)
		}
		if update.Done {
			stopTimerLocked()
			publishLocked(false, true)
			return
		}
		if buf.Len() == 0 {
			return
		}
		now := time.Now()
		if !sentAny || now.Sub(lastSent) >= streamFlushInterval {
			stopTimerLocked()
			publishLocked(false, false)
			return
		}
		if timer == nil {
			wait := streamFlushInterval - now.Sub(lastSent)
			if wait < 5*time.Millisecond {
				wait = 5 * time.Millisecond
			}
			timer = time.AfterFunc(wait, func() {
				mu.Lock()
				defer mu.Unlock()
				timer = nil
				if closed || buf.Len() == 0 {
					return
				}
				publishLocked(false, false)
			})
		}
	}

	finish := func(done bool) {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return
		}
		closed = true
		stopTimerLocked()
		if buf.Len() > 0 || (done && sentAny) {
			publishLocked(false, done)
		}
	}

	return WithStream(ctx, fn), finish
}
