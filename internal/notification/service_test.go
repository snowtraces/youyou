package notification

import (
	"path/filepath"
	"testing"
	"time"

	event "github.com/snowtraces/youyou/internal/bus"
	"github.com/snowtraces/youyou/internal/storage"
)

func TestNotificationPersistsAndPublishes(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "notify.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	bus := event.NewBus()
	ch, cancel := bus.Subscribe(4)
	defer cancel()
	svc := NewService(store, bus)
	n, err := svc.Create("任务完成", "内容", "success", "task-1")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-ch:
		if ev.Type != "notification.created" || ev.TaskID != "task-1" {
			t.Fatalf("event = %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("notification event not published")
	}
	list, err := svc.List(10)
	if err != nil || len(list) != 1 || list[0].ID != n.ID || list[0].Read {
		t.Fatalf("list = %+v err=%v", list, err)
	}
	if err := svc.MarkRead(n.ID); err != nil {
		t.Fatal(err)
	}
	list, _ = svc.List(10)
	if !list[0].Read {
		t.Fatal("notification was not marked read")
	}
}
