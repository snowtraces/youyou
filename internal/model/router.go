package model

import (
	"errors"
	"fmt"
	"strings"
	"sync"
)

// Tag is a task label used to route work to a candidate model configuration.
// Tags are chosen by system policy (the caller), never by model output.
type Tag string

const (
	// TagChat is ordinary Q&A and other lightweight conversation.
	TagChat Tag = "chat"
	// TagPlanning is task planning, which needs a tool-capable model.
	TagPlanning Tag = "planning"
	// TagReasoning is complex reasoning that needs a high-capability model.
	TagReasoning Tag = "reasoning"
	// TagCode is programming work, preferably delegated to Codex.
	TagCode Tag = "code"
	// TagDSH is DeepSeek Harness-specific work delegated to DSH.
	TagDSH Tag = "dsh"
)

// Default candidate IDs used by DefaultPolicies. They mirror the TDD 4.4
// example ("local-qwen") and the preferred delegation targets for code (Codex)
// and DSH. They are logical IDs only: callers should override any tag whose
// real model-configuration ID or capability differs (in particular, planning
// must point at a model that supports tool calling).
const (
	DefaultLightConfigID     = "local-qwen"
	DefaultReasoningConfigID = "deepseek-reasoner"
	DefaultCodeConfigID      = "codex"
	DefaultDSHConfigID       = "dsh"
)

var (
	// ErrUnknownTag reports a routing tag outside the five defined tags.
	ErrUnknownTag = errors.New("model: unknown routing tag")
	// ErrEmptyPolicy reports a policy that lists no candidate IDs. Every tag
	// must keep at least one candidate.
	ErrEmptyPolicy = errors.New("model: policy must contain at least one candidate")
)

// Tags returns the routing tags known to the router, in policy-table order.
func Tags() []Tag {
	return []Tag{TagChat, TagPlanning, TagReasoning, TagCode, TagDSH}
}

func (t Tag) valid() bool {
	for _, known := range Tags() {
		if t == known {
			return true
		}
	}
	return false
}

// DefaultPolicies returns a fresh copy of the default tag -> candidate-ID
// table:
//
//	chat      -> local-qwen
//	planning  -> local-qwen
//	reasoning -> deepseek-reasoner
//	code      -> codex
//	dsh       -> dsh
//
// Each value is an ordered candidate list; the first entry is the primary
// choice and later entries are caller-managed fallbacks.
func DefaultPolicies() map[Tag][]string {
	return map[Tag][]string{
		TagChat:      {DefaultLightConfigID},
		TagPlanning:  {DefaultLightConfigID},
		TagReasoning: {DefaultReasoningConfigID},
		TagCode:      {DefaultCodeConfigID},
		TagDSH:       {DefaultDSHConfigID},
	}
}

// Router maps system-selected task tags to ordered candidate model-config IDs.
// It stores policies only: it does not read or write the database, holds no
// credentials and never consults model output when routing. It is safe for
// concurrent use.
type Router struct {
	mu       sync.RWMutex
	policies map[Tag][]string
}

// NewRouter creates a router with the default policy table, then applies
// overrides (nil means defaults only). Overrides are validated as a whole
// before anything is applied.
func NewRouter(overrides map[Tag][]string) (*Router, error) {
	r := &Router{policies: DefaultPolicies()}
	if err := r.SetPolicies(overrides); err != nil {
		return nil, err
	}
	return r, nil
}

// Candidates returns a copy of the ordered candidate config IDs for tag. The
// first element is the preferred candidate.
func (r *Router) Candidates(tag Tag) ([]string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ids, ok := r.policies[tag]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownTag, tag)
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("%w for tag %q", ErrEmptyPolicy, tag)
	}
	return append([]string(nil), ids...), nil
}

// Select returns the primary (first) candidate config ID for tag. Callers can
// use Candidates when they want to fail over through the remaining entries.
func (r *Router) Select(tag Tag) (string, error) {
	ids, err := r.Candidates(tag)
	if err != nil {
		return "", err
	}
	return ids[0], nil
}

// SetPolicy replaces the candidate list for one tag. Candidate IDs are
// trimmed; blank IDs, duplicate IDs and an empty list are rejected without
// changing the existing policy. Unknown tags are rejected.
func (r *Router) SetPolicy(tag Tag, candidateIDs ...string) error {
	return r.SetPolicies(map[Tag][]string{tag: candidateIDs})
}

// SetPolicies atomically replaces the candidate lists of the given tags.
// Tags not mentioned keep their current policy. Every override is validated
// before any of them is applied, so an invalid entry leaves the router
// unchanged.
func (r *Router) SetPolicies(overrides map[Tag][]string) error {
	validated := make(map[Tag][]string, len(overrides))
	for tag, ids := range overrides {
		if !tag.valid() {
			return fmt.Errorf("%w: %q", ErrUnknownTag, tag)
		}
		if len(ids) == 0 {
			return fmt.Errorf("%w: %q", ErrEmptyPolicy, tag)
		}
		copied := make([]string, len(ids))
		seen := make(map[string]struct{}, len(ids))
		for i, raw := range ids {
			id := strings.TrimSpace(raw)
			if id == "" {
				return fmt.Errorf("model: tag %q candidate %d is blank", tag, i)
			}
			if _, dup := seen[id]; dup {
				return fmt.Errorf("model: tag %q contains duplicate candidate %q", tag, id)
			}
			seen[id] = struct{}{}
			copied[i] = id
		}
		validated[tag] = copied
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for tag, ids := range validated {
		r.policies[tag] = ids
	}
	return nil
}

// ResetPolicies restores the default policy table.
func (r *Router) ResetPolicies() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.policies = DefaultPolicies()
}
