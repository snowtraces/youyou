package modelconfig

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/snowtraces/youyou/internal/credential"
	"github.com/snowtraces/youyou/internal/storage"
	"github.com/snowtraces/youyou/pkg/types"
)

func setup(t *testing.T) (*Service, *credential.MemoryStore) {
	t.Helper()
	store, err := storage.Open(filepath.Join(t.TempDir(), "models.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	creds := credential.NewMemoryStore()
	return NewService(store, creds), creds
}

func input(name, base string) types.ModelConfigInput {
	return types.ModelConfigInput{
		Name: name, Provider: "openai-compatible", BaseURL: base, Model: "test-model",
		Temperature: 0.2, MaxTokens: 512, SupportsTools: true,
	}
}

func TestModelConfigKeepsSecretsOutOfConfig(t *testing.T) {
	svc, creds := setup(t)
	first, err := svc.Save(func() types.ModelConfigInput {
		in := input("local", "http://127.0.0.1:8000/v1")
		return in
	}())
	if err != nil {
		t.Fatal(err)
	}
	if !first.IsDefault || first.HasAPIKey || first.APIKeyRef != "" {
		t.Fatalf("local config = %+v", first)
	}
	if _, err := creds.Get(first.ID); !errors.Is(err, credential.ErrNotFound) {
		t.Fatalf("local config should not create credential: %v", err)
	}
	cloudIn := input("cloud", "https://api.example.com/v1/")
	cloudIn.APIKey = "sk-secret-test"
	cloudIn.IsDefault = true
	cloud, err := svc.Save(cloudIn)
	if err != nil {
		t.Fatal(err)
	}
	if !cloud.HasAPIKey || !cloud.IsDefault || cloud.APIKeyRef != cloud.ID {
		t.Fatalf("cloud config = %+v", cloud)
	}
	key, err := svc.APIKey(cloud)
	if err != nil || key != "sk-secret-test" {
		t.Fatalf("stored API key = %q err=%v", key, err)
	}
	list, err := svc.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("list len = %d", len(list))
	}
	defaults := 0
	for _, cfg := range list {
		if cfg.IsDefault {
			defaults++
		}
	}
	if defaults != 1 {
		t.Fatalf("expected exactly one default, got %d", defaults)
	}
	// Update without a new key must keep the existing credential.
	cloudIn.ID = cloud.ID
	cloudIn.APIKey = ""
	cloudIn.Name = "cloud-renamed"
	updated, err := svc.Save(cloudIn)
	if err != nil || !updated.HasAPIKey || updated.Name != "cloud-renamed" {
		t.Fatalf("update = %+v err=%v", updated, err)
	}
	clearIn := cloudIn
	clearIn.ClearAPIKey = true
	cleared, err := svc.Save(clearIn)
	if err != nil || cleared.HasAPIKey {
		t.Fatalf("clear key failed: %+v err=%v", cleared, err)
	}
	if err := svc.Delete(cloud.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Get(cloud.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("deleted model still exists: %v", err)
	}
}

func TestModelConfigValidation(t *testing.T) {
	svc, _ := setup(t)
	bad := []types.ModelConfigInput{
		{Name: "", Model: "m", BaseURL: "http://127.0.0.1:8000"},
		{Name: "x", Model: "", BaseURL: "http://127.0.0.1:8000"},
		{Name: "x", Model: "m", BaseURL: "not-a-url"},
		{Name: "x", Model: "m", BaseURL: "ftp://example.com"},
		{Name: "x", Model: "m", BaseURL: "http://localhost", Temperature: 3},
		{Name: "x", Model: "m", BaseURL: "http://localhost", MaxTokens: 1},
	}
	for i, in := range bad {
		if _, err := svc.Save(in); err == nil {
			t.Errorf("bad config %d accepted", i)
		}
	}
}
