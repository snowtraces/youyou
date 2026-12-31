package credential

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestMemoryStoreLifecycle(t *testing.T) {
	store := NewMemoryStore()
	if _, err := store.Get("missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing credential error = %v", err)
	}
	if err := store.Set("model-a", "secret-value"); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Get("model-a"); err != nil || got != "secret-value" {
		t.Fatalf("Get = %q, %v", got, err)
	}
	if err := store.Delete("model-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get("model-a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted credential error = %v", err)
	}
}

func TestWindowsCredentialManagerRoundTrip(t *testing.T) {
	store := NewWindowsStore()
	ref := fmt.Sprintf("test-%d", time.Now().UnixNano())
	if err := store.Set(ref, "youyou-test-secret"); err != nil {
		t.Skipf("Windows Credential Manager unavailable in this session: %v", err)
	}
	t.Cleanup(func() { _ = store.Delete(ref) })
	value, err := store.Get(ref)
	if err != nil {
		t.Fatalf("Get after Set: %v", err)
	}
	if value != "youyou-test-secret" {
		t.Fatalf("credential value mismatch")
	}
	if err := store.Delete(ref); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := store.Get(ref); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after Delete error = %v", err)
	}
}
