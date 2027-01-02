package policy

import (
	"errors"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// Grant represents a task-scoped one-time authorization for one target app.
type Grant struct {
	Scope       string    `json:"scope"`
	TaskID      string    `json:"task_id"`
	ProcessName string    `json:"process_name"`
	ProcessPath string    `json:"process_path,omitempty"`
	WindowTitle string    `json:"window_title,omitempty"`
	GrantedAt   time.Time `json:"granted_at"`
}

// GrantStore holds active task-scoped Computer Use authorizations in memory.
type GrantStore struct {
	mu     sync.RWMutex
	grants map[string]Grant
}

// NewGrantStore creates an empty concurrent-safe GrantStore.
func NewGrantStore() *GrantStore {
	return &GrantStore{
		grants: make(map[string]Grant),
	}
}

// GrantApp records a task-scoped one-time authorization for the target app.
func (s *GrantStore) GrantApp(taskID string, target Target) (Grant, error) {
	key, err := normalizeGrantKey(taskID, target)
	if err != nil {
		return Grant{}, err
	}
	grant := Grant{
		Scope:       key,
		TaskID:      strings.TrimSpace(taskID),
		ProcessName: strings.ToLower(strings.TrimSpace(target.ProcessName)),
		ProcessPath: normalizePath(target.ProcessPath),
		WindowTitle: strings.TrimSpace(target.WindowTitle),
		GrantedAt:   time.Now().UTC(),
	}
	s.mu.Lock()
	s.grants[key] = grant
	s.mu.Unlock()
	return grant, nil
}

// Has reports whether taskID currently holds a grant for target.
func (s *GrantStore) Has(taskID string, target Target) bool {
	key, err := normalizeGrantKey(taskID, target)
	if err != nil {
		return false
	}
	s.mu.RLock()
	_, ok := s.grants[key]
	s.mu.RUnlock()
	return ok
}

// Revoke removes one grant scope within taskID.
func (s *GrantStore) Revoke(taskID, scope string) bool {
	taskID = strings.TrimSpace(taskID)
	scope = strings.TrimSpace(scope)
	if taskID == "" || scope == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.grants[scope]
	if !ok || g.TaskID != taskID {
		return false
	}
	delete(s.grants, scope)
	return true
}

// RevokeTask removes all grants associated with taskID and returns the count.
func (s *GrantStore) RevokeTask(taskID string) int {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return 0
	}
	removed := 0
	s.mu.Lock()
	for key, g := range s.grants {
		if g.TaskID == taskID {
			delete(s.grants, key)
			removed++
		}
	}
	s.mu.Unlock()
	return removed
}

// List returns active grants, optionally filtered by taskID.
func (s *GrantStore) List(taskID string) []Grant {
	taskID = strings.TrimSpace(taskID)
	s.mu.RLock()
	out := make([]Grant, 0, len(s.grants))
	for _, g := range s.grants {
		if taskID != "" && g.TaskID != taskID {
			continue
		}
		out = append(out, g)
	}
	s.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].TaskID != out[j].TaskID {
			return out[i].TaskID < out[j].TaskID
		}
		return out[i].Scope < out[j].Scope
	})
	return out
}

func normalizeGrantKey(taskID string, target Target) (string, error) {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return "", ErrTaskIDRequired
	}
	appKey := normalizePath(target.ProcessPath)
	if appKey == "" {
		appKey = strings.ToLower(strings.TrimSpace(target.ProcessName))
	}
	if appKey == "" {
		return "", errors.New("目标应用标识为空（缺少 process_path 与 process_name）")
	}
	return "task:" + taskID + "|app:" + appKey, nil
}

func normalizePath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	clean := filepath.Clean(raw)
	if runtime.GOOS == "windows" {
		clean = strings.ToLower(clean)
	}
	return strings.ReplaceAll(clean, `\`, `/`)
}
