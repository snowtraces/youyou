package model

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func TestDefaultPolicies(t *testing.T) {
	want := map[Tag][]string{
		TagChat:      {"local-qwen"},
		TagPlanning:  {"local-qwen"},
		TagReasoning: {"deepseek-reasoner"},
		TagCode:      {"codex"},
		TagDSH:       {"dsh"},
	}
	got := DefaultPolicies()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("DefaultPolicies() = %#v, want %#v", got, want)
	}
	if DefaultLightConfigID != "local-qwen" || DefaultReasoningConfigID != "deepseek-reasoner" ||
		DefaultCodeConfigID != "codex" || DefaultDSHConfigID != "dsh" {
		t.Fatalf("default constants changed: %q %q %q %q", DefaultLightConfigID, DefaultReasoningConfigID, DefaultCodeConfigID, DefaultDSHConfigID)
	}

	// Every call must return an independent table.
	got[TagChat][0] = "mutated"
	delete(got, TagReasoning)
	if again := DefaultPolicies(); !reflect.DeepEqual(again, want) {
		t.Fatalf("DefaultPolicies() after mutating a previous result = %#v, want %#v", again, want)
	}
}

func TestTags(t *testing.T) {
	want := []Tag{TagChat, TagPlanning, TagReasoning, TagCode, TagDSH}
	if got := Tags(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Tags() = %#v, want %#v", got, want)
	}
}

func TestNewRouter_Defaults(t *testing.T) {
	r, err := NewRouter(nil)
	if err != nil {
		t.Fatalf("NewRouter(nil): %v", err)
	}
	for tag, want := range DefaultPolicies() {
		got, err := r.Candidates(tag)
		if err != nil {
			t.Fatalf("Candidates(%q): %v", tag, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("Candidates(%q) = %#v, want %#v", tag, got, want)
		}
		primary, err := r.Select(tag)
		if err != nil {
			t.Fatalf("Select(%q): %v", tag, err)
		}
		if primary != want[0] {
			t.Errorf("Select(%q) = %q, want %q", tag, primary, want[0])
		}
	}

	// Callers cannot mutate router state through the returned slice.
	ids, err := r.Candidates(TagChat)
	if err != nil {
		t.Fatalf("Candidates(chat): %v", err)
	}
	ids[0] = "mutated"
	again, err := r.Candidates(TagChat)
	if err != nil {
		t.Fatalf("Candidates(chat): %v", err)
	}
	if again[0] != DefaultLightConfigID {
		t.Errorf("Candidates(chat) after mutating a previous result = %#v; router state leaked", again)
	}
}

func TestRouter_OverridesAndReset(t *testing.T) {
	overrides := map[Tag][]string{
		TagChat:      {"fast-local", "backup-local"},
		TagReasoning: {"strong-cloud"},
	}
	r, err := NewRouter(overrides)
	if err != nil {
		t.Fatalf("NewRouter(overrides): %v", err)
	}

	// Mutating the caller's slices after construction must not affect the router.
	overrides[TagChat][0] = "hacked"
	overrides[TagReasoning] = []string{"hacked"}

	gotChat, err := r.Candidates(TagChat)
	if err != nil {
		t.Fatalf("Candidates(chat): %v", err)
	}
	if want := []string{"fast-local", "backup-local"}; !reflect.DeepEqual(gotChat, want) {
		t.Errorf("Candidates(chat) = %#v, want %#v", gotChat, want)
	}
	if primary, err := r.Select(TagChat); err != nil || primary != "fast-local" {
		t.Errorf("Select(chat) = (%q, %v), want (fast-local, nil)", primary, err)
	}
	if primary, err := r.Select(TagReasoning); err != nil || primary != "strong-cloud" {
		t.Errorf("Select(reasoning) = (%q, %v), want (strong-cloud, nil)", primary, err)
	}
	// Tags that were not overridden keep their defaults.
	if got, err := r.Candidates(TagCode); err != nil || !reflect.DeepEqual(got, []string{DefaultCodeConfigID}) {
		t.Errorf("Candidates(code) = (%#v, %v), want default", got, err)
	}

	// SetPolicy replaces a single tag.
	if err := r.SetPolicy(TagChat, "new-primary", "new-fallback"); err != nil {
		t.Fatalf("SetPolicy(chat): %v", err)
	}
	if got, err := r.Candidates(TagChat); err != nil || !reflect.DeepEqual(got, []string{"new-primary", "new-fallback"}) {
		t.Errorf("Candidates(chat) after SetPolicy = (%#v, %v)", got, err)
	}

	// SetPolicies replaces several tags; surrounding whitespace is trimmed.
	if err := r.SetPolicies(map[Tag][]string{
		TagCode:     {"  local-code  "},
		TagDSH:      {"dsh-2", "dsh-backup"},
		TagPlanning: {"tools-model"},
	}); err != nil {
		t.Fatalf("SetPolicies: %v", err)
	}
	if primary, err := r.Select(TagCode); err != nil || primary != "local-code" {
		t.Errorf("Select(code) = (%q, %v), want (local-code, nil)", primary, err)
	}
	if primary, err := r.Select(TagDSH); err != nil || primary != "dsh-2" {
		t.Errorf("Select(dsh) = (%q, %v), want (dsh-2, nil)", primary, err)
	}
	if primary, err := r.Select(TagPlanning); err != nil || primary != "tools-model" {
		t.Errorf("Select(planning) = (%q, %v), want (tools-model, nil)", primary, err)
	}

	r.ResetPolicies()
	for tag, want := range DefaultPolicies() {
		got, err := r.Candidates(tag)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("Candidates(%q) after ResetPolicies = (%#v, %v), want %#v", tag, got, err, want)
		}
	}
}

func TestRouter_Validation(t *testing.T) {
	if _, err := NewRouter(map[Tag][]string{"unknown": {"m"}}); !errors.Is(err, ErrUnknownTag) {
		t.Errorf("NewRouter(unknown tag) error = %v, want ErrUnknownTag", err)
	}
	if _, err := NewRouter(map[Tag][]string{TagChat: {}}); !errors.Is(err, ErrEmptyPolicy) {
		t.Errorf("NewRouter(empty policy) error = %v, want ErrEmptyPolicy", err)
	}
	if _, err := NewRouter(map[Tag][]string{TagChat: {"  "}}); err == nil || !strings.Contains(err.Error(), "blank") {
		t.Errorf("NewRouter(blank candidate) error = %v, want blank-candidate error", err)
	}
	if _, err := NewRouter(map[Tag][]string{TagChat: {"m", " m "}}); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Errorf("NewRouter(duplicate candidate) error = %v, want duplicate-candidate error", err)
	}

	r, err := NewRouter(nil)
	if err != nil {
		t.Fatalf("NewRouter(nil): %v", err)
	}

	// SetPolicies validates everything before applying anything.
	err = r.SetPolicies(map[Tag][]string{
		TagChat:      {"changed"},
		TagReasoning: {},
	})
	if !errors.Is(err, ErrEmptyPolicy) {
		t.Errorf("SetPolicies(partial invalid) error = %v, want ErrEmptyPolicy", err)
	}
	if got, err := r.Candidates(TagChat); err != nil || !reflect.DeepEqual(got, []string{DefaultLightConfigID}) {
		t.Errorf("Candidates(chat) after rejected SetPolicies = (%#v, %v), want unchanged default", got, err)
	}

	// Invalid SetPolicy calls leave the old policy in place.
	if err := r.SetPolicy(TagChat, "ok", "ok"); err == nil {
		t.Error("SetPolicy(duplicate) returned nil error")
	}
	if err := r.SetPolicy(TagChat, "ok", " "); err == nil {
		t.Error("SetPolicy(blank) returned nil error")
	}
	if err := r.SetPolicy(TagChat); !errors.Is(err, ErrEmptyPolicy) {
		t.Errorf("SetPolicy(no candidates) error = %v, want ErrEmptyPolicy", err)
	}
	if err := r.SetPolicy("Chat", "m"); !errors.Is(err, ErrUnknownTag) {
		t.Errorf("SetPolicy(Chat) error = %v, want ErrUnknownTag (tags are case-sensitive)", err)
	}
	if err := r.SetPolicy("vision", "m"); !errors.Is(err, ErrUnknownTag) {
		t.Errorf("SetPolicy(vision) error = %v, want ErrUnknownTag", err)
	}
	if got, err := r.Candidates(TagChat); err != nil || !reflect.DeepEqual(got, []string{DefaultLightConfigID}) {
		t.Errorf("Candidates(chat) after rejected SetPolicy calls = (%#v, %v), want unchanged default", got, err)
	}

	if _, err := r.Candidates("vision"); !errors.Is(err, ErrUnknownTag) {
		t.Errorf("Candidates(vision) error = %v, want ErrUnknownTag", err)
	}
	if _, err := r.Select("Chat"); !errors.Is(err, ErrUnknownTag) {
		t.Errorf("Select(Chat) error = %v, want ErrUnknownTag", err)
	}
}

func TestRouter_ConcurrentAccess(t *testing.T) {
	r, err := NewRouter(nil)
	if err != nil {
		t.Fatalf("NewRouter(nil): %v", err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				_ = r.SetPolicy(TagChat, fmt.Sprintf("m-%d-%d", i, j), "fallback")
				_, _ = r.Candidates(TagChat)
				_, _ = r.Select(TagReasoning)
				if j%10 == 0 {
					r.ResetPolicies()
				}
			}
		}(i)
	}
	wg.Wait()
	if primary, err := r.Select(TagChat); err != nil || primary == "" {
		t.Errorf("Select(chat) after concurrent updates = (%q, %v), want a non-empty candidate", primary, err)
	}
}
