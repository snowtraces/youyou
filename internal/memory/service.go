// Package memory manages long-term, traceable user/project memory on top of
// SQLite and FTS5. Memory is never injected without a source and timestamps.
package memory

import (
	"errors"
	"fmt"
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

func validMemoryType(memoryType types.MemoryType) bool {
	switch memoryType {
	case types.MemoryUser, types.MemoryProject, types.MemoryTask, types.MemorySession, types.MemoryExperience:
		return true
	default:
		return false
	}
}

func validateInput(input types.MemoryInput) error {
	if !validMemoryType(input.MemoryType) {
		return fmt.Errorf("无效的记忆类型 %q", input.MemoryType)
	}
	if strings.TrimSpace(input.Title) == "" {
		return errors.New("记忆标题不能为空")
	}
	if strings.TrimSpace(input.Content) == "" {
		return errors.New("记忆内容不能为空")
	}
	if input.Importance < 0 || input.Importance > 5 {
		return errors.New("记忆重要性必须在 0 到 5 之间")
	}
	if input.ValidUntil < 0 {
		return errors.New("有效期不能为负数")
	}
	return nil
}

func (s *Service) Create(input types.MemoryInput) (*types.Memory, error) {
	if err := validateInput(input); err != nil {
		return nil, err
	}
	now := types.NowMS()
	if input.ValidUntil > 0 && input.ValidUntil <= now {
		return nil, errors.New("记忆有效期必须晚于当前时间")
	}
	status := strings.TrimSpace(input.Status)
	if status == "" {
		status = "active"
	}
	if status != "active" && status != "archived" {
		return nil, errors.New("记忆状态必须为 active 或 archived")
	}
	sourceType := strings.TrimSpace(input.SourceType)
	if sourceType == "" {
		return nil, errors.New("长期记忆必须记录来源类型")
	}
	memory := &types.Memory{
		ID: types.NewID("mem"), MemoryType: input.MemoryType, ScopeID: strings.TrimSpace(input.ScopeID),
		Title: strings.TrimSpace(input.Title), Content: strings.TrimSpace(input.Content),
		SourceType: sourceType, SourceID: strings.TrimSpace(input.SourceID), Importance: input.Importance,
		Status: status, ValidUntil: input.ValidUntil, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.store.CreateMemory(memory); err != nil {
		return nil, err
	}
	s.publish("memory.created", memory)
	return memory, nil
}

func (s *Service) Update(input types.MemoryInput) (*types.Memory, error) {
	if strings.TrimSpace(input.ID) == "" {
		return nil, errors.New("记忆 ID 不能为空")
	}
	existing, err := s.store.GetMemory(input.ID)
	if err != nil {
		return nil, err
	}
	// An update is a full replacement of editable fields. Missing source fields
	// retain their audit origin so provenance cannot be silently erased.
	if strings.TrimSpace(input.Title) == "" {
		input.Title = existing.Title
	}
	if strings.TrimSpace(input.Content) == "" {
		input.Content = existing.Content
	}
	if input.MemoryType == "" {
		input.MemoryType = existing.MemoryType
	}
	if strings.TrimSpace(input.SourceType) == "" {
		input.SourceType = existing.SourceType
	}
	if strings.TrimSpace(input.ScopeID) == "" {
		input.ScopeID = existing.ScopeID
	}
	if input.Status == "" {
		input.Status = existing.Status
	}
	if err := validateInput(input); err != nil {
		return nil, err
	}
	if input.Status != "active" && input.Status != "archived" {
		return nil, errors.New("记忆状态必须为 active 或 archived")
	}
	existing.MemoryType = input.MemoryType
	existing.ScopeID = strings.TrimSpace(input.ScopeID)
	existing.Title = strings.TrimSpace(input.Title)
	existing.Content = strings.TrimSpace(input.Content)
	existing.SourceType = strings.TrimSpace(input.SourceType)
	if strings.TrimSpace(input.SourceID) != "" {
		existing.SourceID = strings.TrimSpace(input.SourceID)
	}
	existing.Importance = input.Importance
	existing.Status = input.Status
	existing.ValidUntil = input.ValidUntil
	existing.UpdatedAt = types.NowMS()
	if err := s.store.UpdateMemory(existing); err != nil {
		return nil, err
	}
	s.publish("memory.updated", existing)
	return existing, nil
}

func (s *Service) Delete(id string) error {
	existing, err := s.store.GetMemory(id)
	if err != nil {
		return err
	}
	if err := s.store.DeleteMemory(id); err != nil {
		return err
	}
	s.publish("memory.deleted", existing)
	return nil
}

func (s *Service) Get(id string) (*types.Memory, error) {
	return s.store.GetMemory(id)
}

func (s *Service) Search(filter types.MemoryFilter) ([]types.Memory, error) {
	if filter.Limit <= 0 {
		filter.Limit = 20
	}
	if filter.Limit > 100 {
		filter.Limit = 100
	}
	if filter.Status == "" {
		filter.Status = "active"
	}
	if filter.Status == "all" {
		filter.Status = ""
	}
	if filter.MemoryType != "" && !validMemoryType(filter.MemoryType) {
		return nil, fmt.Errorf("无效的记忆类型 %q", filter.MemoryType)
	}
	results, err := s.store.ListMemories(filter)
	if err != nil {
		return nil, err
	}
	if len(results) > 0 {
		ids := make([]string, 0, len(results))
		for _, item := range results {
			ids = append(ids, item.ID)
		}
		_ = s.store.TouchMemories(ids)
	}
	return results, nil
}

// BuildContext returns a bounded set of active memories suitable for injection
// into an agent prompt. Project-specific memories are included only for the
// matching project while user memories remain global.
func (s *Service) BuildContext(query, projectID string, maxItems, maxChars int) []types.Memory {
	if maxItems <= 0 {
		maxItems = 4
	}
	if maxChars <= 0 {
		maxChars = 1200
	}
	query = strings.TrimSpace(query)
	candidates, err := s.Search(types.MemoryFilter{Query: query, Status: "active", Limit: maxItems * 3})
	if err != nil {
		return nil
	}
	if len(candidates) == 0 && query != "" {
		// A natural-language sentence rarely appears verbatim in memory. Fall
		// back to the highest-importance active memories so stable preferences
		// still reach the agent under the same strict item/character budget.
		candidates, _ = s.ListActive(maxItems * 3)
	}
	out := make([]types.Memory, 0, maxItems)
	used := 0
	for _, item := range candidates {
		if item.MemoryType != types.MemoryUser {
			if item.MemoryType != types.MemoryProject || projectID == "" {
				continue
			}
			if item.ScopeID != "" && item.ScopeID != projectID {
				continue
			}
		}
		cost := len([]rune(item.Title)) + len([]rune(item.Content)) + 16
		if len(out) >= maxItems || used+cost > maxChars {
			break
		}
		out = append(out, item)
		used += cost
	}
	return out
}

func (s *Service) ListActive(limit int) ([]types.Memory, error) {
	if limit <= 0 {
		limit = 20
	}
	return s.store.ListMemories(types.MemoryFilter{Status: "active", Limit: limit})
}

func (s *Service) publish(eventType string, memory *types.Memory) {
	if s.bus == nil || memory == nil {
		return
	}
	s.bus.Publish(events.New(eventType, "", "", map[string]any{
		"memory_id": memory.ID, "memory_type": memory.MemoryType, "scope_id": memory.ScopeID,
		"title": memory.Title, "status": memory.Status,
	}))
}
