package bus

import (
	"testing"
	"time"

	"github.com/snowtraces/youyou/pkg/events"
)

func TestBusFansOutAndUnsubscribes(t *testing.T) {
	bus := NewBus()
	first, cancelFirst := bus.Subscribe(4)
	second, cancelSecond := bus.Subscribe(4)
	defer cancelSecond()

	bus.Publish(events.New("task.created", "task-1", "", map[string]any{"n": 1}))
	for i, ch := range []<-chan events.Event{first, second} {
		select {
		case ev := <-ch:
			if ev.Type != "task.created" || ev.TaskID != "task-1" {
				t.Fatalf("subscriber %d received %#v", i, ev)
			}
		case <-time.After(time.Second):
			t.Fatalf("subscriber %d timed out", i)
		}
	}
	cancelFirst()
	_, ok := <-first
	if ok {
		t.Fatal("first subscriber channel should be closed after cancel")
	}
	bus.Publish(events.New("task.completed", "task-1", "", nil))
	select {
	case ev := <-second:
		if ev.Type != "task.completed" {
			t.Fatalf("unexpected event %q", ev.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("second subscriber did not receive event")
	}
}
