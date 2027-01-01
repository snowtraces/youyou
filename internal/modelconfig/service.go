// Package modelconfig manages model configurations and resolves secrets from
// the credential store. Plaintext API keys are never returned or persisted in
// SQLite; API surfaces only see HasAPIKey.
package modelconfig

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/snowtraces/youyou/internal/credential"
	"github.com/snowtraces/youyou/internal/model"
	"github.com/snowtraces/youyou/internal/storage"
	"github.com/snowtraces/youyou/pkg/types"
)

var ErrNoModel = errors.New("no model configured")

type Service struct {
	store *storage.Store
	creds credential.Store
}

func NewService(store *storage.Store, creds credential.Store) *Service {
	return &Service{store: store, creds: creds}
}

func validateInput(input *types.ModelConfigInput) error {
	input.Name = strings.TrimSpace(input.Name)
	input.BaseURL = strings.TrimSpace(input.BaseURL)
	input.Model = strings.TrimSpace(input.Model)
	if input.Name == "" {
		return errors.New("模型配置名称不能为空")
	}
	if input.Model == "" {
		return errors.New("模型名称不能为空")
	}
	if input.Provider == "" {
		input.Provider = "openai-compatible"
	}
	if input.Provider != "openai-compatible" {
		return fmt.Errorf("当前只支持 openai-compatible 模型提供方，不支持 %q", input.Provider)
	}
	u, err := url.Parse(input.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("Base URL 必须是合法的 http(s) 地址")
	}
	if input.Temperature < 0 || input.Temperature > 2 {
		return errors.New("temperature 必须在 0 到 2 之间")
	}
	if input.MaxTokens == 0 {
		input.MaxTokens = 2048
	}
	if input.MaxTokens < 16 || input.MaxTokens > 200000 {
		return errors.New("max tokens 必须在 16 到 200000 之间")
	}
	return nil
}

func (s *Service) hasKey(ref string) bool {
	if ref == "" {
		return false
	}
	_, err := s.creds.Get(ref)
	return err == nil
}

func (s *Service) List() ([]types.ModelConfig, error) {
	list, err := s.store.ListModelConfigs()
	if err != nil {
		return nil, err
	}
	for i := range list {
		list[i].HasAPIKey = s.hasKey(list[i].APIKeyRef)
	}
	return list, nil
}

// DefaultModel returns the configured default model, falling back to the
// oldest configuration when none is marked default. Background consumers such
// as the memory consolidator use the same model the user chose for chat.
func (s *Service) DefaultModel() (*types.ModelConfig, error) {
	list, err := s.List()
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, ErrNoModel
	}
	for i := range list {
		if list[i].IsDefault {
			return &list[i], nil
		}
	}
	return &list[0], nil
}

func (s *Service) Get(id string) (*types.ModelConfig, error) {
	cfg, err := s.store.GetModelConfig(id)
	if err != nil {
		return nil, err
	}
	cfg.HasAPIKey = s.hasKey(cfg.APIKeyRef)
	return cfg, nil
}

func (s *Service) Save(input types.ModelConfigInput) (*types.ModelConfig, error) {
	if err := validateInput(&input); err != nil {
		return nil, err
	}
	now := types.NowMS()
	existing, err := s.store.GetModelConfig(input.ID)
	isNew := false
	if errors.Is(err, storage.ErrNotFound) || input.ID == "" {
		isNew = true
		id := strings.TrimSpace(input.ID)
		if id == "" {
			id = types.NewID("model")
		}
		existing = &types.ModelConfig{ID: id, CreatedAt: now}
	} else if err != nil {
		return nil, err
	}
	existing.Name = input.Name
	existing.Provider = input.Provider
	existing.BaseURL = input.BaseURL
	existing.Model = input.Model
	existing.SupportsTools = input.SupportsTools
	existing.Temperature = input.Temperature
	existing.MaxTokens = input.MaxTokens
	existing.UpdatedAt = now
	if isNew && existing.APIKeyRef == "" {
		existing.APIKeyRef = existing.ID
	}
	if input.APIKey != "" {
		if err := s.creds.Set(existing.APIKeyRef, input.APIKey); err != nil {
			return nil, err
		}
	} else if input.ClearAPIKey && existing.APIKeyRef != "" {
		if err := s.creds.Delete(existing.APIKeyRef); err != nil {
			return nil, err
		}
	}
	if isNew {
		all, _ := s.store.ListModelConfigs()
		existing.IsDefault = input.IsDefault || len(all) == 0
		if input.APIKey == "" {
			existing.APIKeyRef = ""
		}
		if err := s.store.CreateModelConfig(existing); err != nil {
			return nil, err
		}
	} else {
		existing.IsDefault = input.IsDefault
		if err := s.store.UpdateModelConfig(existing); err != nil {
			return nil, err
		}
	}
	existing.HasAPIKey = s.hasKey(existing.APIKeyRef)
	return existing, nil
}

func (s *Service) Delete(id string) error {
	cfg, err := s.store.GetModelConfig(id)
	if err != nil {
		return err
	}
	if cfg.APIKeyRef != "" {
		if err := s.creds.Delete(cfg.APIKeyRef); err != nil {
			return err
		}
	}
	return s.store.DeleteModelConfig(id)
}

func (s *Service) SetDefault(id string) (*types.ModelConfig, error) {
	cfg, err := s.store.GetModelConfig(id)
	if err != nil {
		return nil, err
	}
	cfg.IsDefault = true
	cfg.UpdatedAt = types.NowMS()
	if err := s.store.UpdateModelConfig(cfg); err != nil {
		return nil, err
	}
	cfg.HasAPIKey = s.hasKey(cfg.APIKeyRef)
	return cfg, nil
}

func (s *Service) APIKey(cfg *types.ModelConfig) (string, error) {
	if cfg == nil || cfg.APIKeyRef == "" {
		return "", nil
	}
	key, err := s.creds.Get(cfg.APIKeyRef)
	if errors.Is(err, credential.ErrNotFound) {
		return "", nil
	}
	return key, err
}

// Provider builds a replaceable model client from a stored configuration.
func (s *Service) Provider(cfg *types.ModelConfig) (model.Provider, error) {
	if cfg == nil {
		return nil, errors.New("model config is nil")
	}
	key, err := s.APIKey(cfg)
	if err != nil {
		return nil, err
	}
	return model.NewOpenAIClient(model.OpenAIConfig{
		BaseURL: cfg.BaseURL, APIKey: key, Model: cfg.Model, Timeout: 180 * time.Second,
	})
}
