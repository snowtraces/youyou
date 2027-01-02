// Package notification persists in-app notifications and publishes them on the
// unified event bus. The Wails layer turns them into native desktop toasts.
package notification

import (
	"errors"
	"strings"

	event "github.com/snowtraces/youyou/internal/bus"
	"github.com/snowtraces/youyou/internal/storage"
	"github.com/snowtraces/youyou/pkg/events"
	"github.com/snowtraces/youyou/pkg/types"
)

type Service struct {
	store *storage.Store
	bus   *event.Bus
}

func NewService(store *storage.Store, bus *event.Bus) *Service {
	return &Service{store: store, bus: bus}
}

func (s *Service) Create(title, body, kind, taskID string) (*types.Notification, error) {
	title = strings.TrimSpace(title)
	body = strings.TrimSpace(body)
	if title == "" {
		return nil, errors.New("通知标题不能为空")
	}
	if kind == "" {
		kind = "info"
	}
	n := &types.Notification{ID: types.NewID("ntf"), Title: title, Body: body, Kind: kind, TaskID: taskID, CreatedAt: types.NowMS()}
	if err := s.store.CreateNotification(n); err != nil {
		return nil, err
	}
	if s.bus != nil {
		s.bus.Publish(events.New(events.TypeNotificationCreated, taskID, "", map[string]any{"notification": n}))
	}
	return n, nil
}

func (s *Service) List(limit int) ([]types.Notification, error) {
	return s.store.ListNotifications(limit)
}

func (s *Service) MarkRead(id string) error {
	return s.store.MarkNotificationRead(id)
}
