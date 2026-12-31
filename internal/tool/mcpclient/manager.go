// Package mcpclient adapts external MCP servers (stdio transport) into the
// unified Tool Registry. Every discovered tool is wrapped with a local risk
// level and still passes through the Task Engine's schema and approval gates;
// MCP servers never automatically receive full local permissions.
package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/snowtraces/youyou/internal/tool"
	"github.com/snowtraces/youyou/pkg/types"
)

type ServerConfig struct {
	Name      string            `json:"name"`
	Command   string            `json:"command"`
	Args      []string          `json:"args,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	Enabled   *bool             `json:"enabled,omitempty"`
	RiskLevel int               `json:"risk_level,omitempty"`
}

type fileConfig struct {
	Servers []ServerConfig `json:"servers"`
}

var serverNameRE = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,32}$`)

func LoadConfigFile(path string) ([]ServerConfig, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []ServerConfig{}, nil
		}
		return nil, err
	}
	var cfg fileConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("decode MCP config: %w", err)
	}
	for i := range cfg.Servers {
		if err := validateServerConfig(&cfg.Servers[i]); err != nil {
			return nil, fmt.Errorf("MCP server %d: %w", i+1, err)
		}
	}
	return cfg.Servers, nil
}

func validateServerConfig(cfg *ServerConfig) error {
	cfg.Name = strings.TrimSpace(cfg.Name)
	cfg.Command = strings.TrimSpace(cfg.Command)
	if !serverNameRE.MatchString(cfg.Name) {
		return errors.New("name must match [a-zA-Z0-9_-] and be at most 32 characters")
	}
	if cfg.Command == "" {
		return errors.New("command is required")
	}
	if cfg.RiskLevel == 0 {
		cfg.RiskLevel = int(types.RiskL2)
	}
	if cfg.RiskLevel < 0 || cfg.RiskLevel > 4 {
		return errors.New("risk_level must be 0..4")
	}
	return nil
}

func DefaultConfigPath(dataDir string) string {
	return filepath.Join(dataDir, "mcp.json")
}

type Manager struct {
	registry *tool.Registry
	configs  []ServerConfig
	logger   *slog.Logger
	mu       sync.Mutex
	clients  []*Client
}

func NewManager(registry *tool.Registry, configs []ServerConfig, logger *slog.Logger) *Manager {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	valid := make([]ServerConfig, 0, len(configs))
	for _, cfg := range configs {
		copied := cfg
		if copied.Enabled != nil && !*copied.Enabled {
			continue
		}
		if err := validateServerConfig(&copied); err == nil {
			valid = append(valid, copied)
		}
	}
	return &Manager{registry: registry, configs: valid, logger: logger}
}

// Start launches every enabled server, discovers its tools and registers them.
// A broken server is logged and skipped; other servers and the core runtime
// continue to work.
func (m *Manager) Start(ctx context.Context) error {
	var errs []error
	for _, cfg := range m.configs {
		client, err := NewClient(ctx, cfg)
		if err != nil {
			m.logger.Warn("MCP server failed to start", "server", cfg.Name, "error", err)
			errs = append(errs, fmt.Errorf("%s: %w", cfg.Name, err))
			continue
		}
		remoteTools, err := client.ListTools(ctx)
		if err != nil {
			_ = client.Close()
			m.logger.Warn("MCP tools/list failed", "server", cfg.Name, "error", err)
			errs = append(errs, fmt.Errorf("%s: %w", cfg.Name, err))
			continue
		}
		registered := 0
		for _, remote := range remoteTools {
			wrapper, err := newRemoteTool(client, cfg, remote)
			if err != nil {
				m.logger.Warn("skip invalid MCP tool", "server", cfg.Name, "tool", remote.Name, "error", err)
				continue
			}
			if err := m.registry.Register(wrapper); err != nil {
				m.logger.Warn("register MCP tool failed", "server", cfg.Name, "tool", remote.Name, "error", err)
				continue
			}
			registered++
		}
		m.mu.Lock()
		m.clients = append(m.clients, client)
		m.mu.Unlock()
		m.logger.Info("MCP server connected", "server", cfg.Name, "tools", registered)
	}
	return errors.Join(errs...)
}

func (m *Manager) Close() error {
	m.mu.Lock()
	clients := append([]*Client(nil), m.clients...)
	m.clients = nil
	m.mu.Unlock()
	var errs []error
	for _, client := range clients {
		if err := client.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
