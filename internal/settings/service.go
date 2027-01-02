// Package settings loads and validates application settings, then applies the
// security relevant subset to the non-bypassable Security Service.
package settings

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/snowtraces/youyou/internal/security"
	"github.com/snowtraces/youyou/internal/storage"
	"github.com/snowtraces/youyou/pkg/types"
)

const storageKey = "app_settings"

// storedSettings keeps the legacy default_workspace field readable only for
// migration. Older versions implicitly prepended it to allowed_directories.
type storedSettings struct {
	types.AppSettings
	LegacyDefaultWorkspace string `json:"default_workspace,omitempty"`
}

type Service struct {
	store         *storage.Store
	security      *security.Service
	workspaceRoot string
	onCUAMode     func(mode types.CUAPermissionMode)
}

func NewService(store *storage.Store, sec *security.Service, workspaceRoot string) *Service {
	return &Service{store: store, security: sec, workspaceRoot: workspaceRoot}
}

// SetCUAModeHandler registers a callback invoked whenever settings update
// cua_permission_mode so the shared CUA/browser gate stays in sync.
func (s *Service) SetCUAModeHandler(fn func(mode types.CUAPermissionMode)) {
	s.onCUAMode = fn
}

func (s *Service) Defaults() types.AppSettings {
	memoryAuto := true
	return types.AppSettings{
		// L2 covers ordinary local writes/builds within the user's workspace.
		// L3/L4 require approval unless permission_mode is raised; high-risk
		// commands always require explicit approval.
		AllowedDirectories: []string{},
		PermissionMode:     types.PermissionModeL2,
		CUAPermissionMode:  types.CUAPermissionConversation,
		AutoApproveL2:      true,
		MaxConcurrentTasks: 2,
		MaxTaskSteps:       20,
		ASRProvider:        "sensevoice",
		ASRTimeoutSeconds:  120,
		WorkspaceRoot:      s.workspaceRoot,
		Theme:              "dark",
		MemoryAutoConsolidate: &memoryAuto,
	}
}

func (s *Service) Get() (types.AppSettings, error) {
	settings := s.Defaults()
	var stored storedSettings
	found, err := s.store.GetSetting(storageKey, &stored)
	if err != nil {
		return settings, err
	}
	if !found {
		return settings, nil
	}
	settings = stored.AppSettings
	if settings.MemoryAutoConsolidate == nil {
		// Legacy settings files predate proactive memory; default to enabled.
		enabled := true
		settings.MemoryAutoConsolidate = &enabled
	}
	if settings.ASRProvider == "" {
		settings.ASRProvider = "sensevoice"
	}
	if settings.ASRTimeoutSeconds <= 0 {
		settings.ASRTimeoutSeconds = 120
	}
	if settings.MaxConcurrentTasks <= 0 {
		settings.MaxConcurrentTasks = 2
	}
	if settings.MaxTaskSteps <= 0 {
		settings.MaxTaskSteps = 20
	}
	if settings.Theme == "" {
		settings.Theme = "dark"
	}
	settings.PermissionMode = security.NormalizePermissionMode(settings.PermissionMode, settings.AutoApproveL2)
	settings.AutoApproveL2 = security.PermissionModeAllowsRisk(settings.PermissionMode, types.RiskL2)
	settings.CUAPermissionMode = normalizeCUAPermissionMode(settings.CUAPermissionMode)
	// The workspace root is derived at startup, never trusted from an older
	// stored settings snapshot. Conversations bind their own folders below it or
	// select another existing folder.
	settings.WorkspaceRoot = s.workspaceRoot
	if legacy := strings.TrimSpace(stored.LegacyDefaultWorkspace); legacy != "" {
		kept := make([]string, 0, len(settings.AllowedDirectories))
		for _, directory := range settings.AllowedDirectories {
			if !sameDirectory(directory, legacy) {
				kept = append(kept, directory)
			}
		}
		if len(kept) != len(settings.AllowedDirectories) {
			settings.AllowedDirectories = kept
			persisted := settings
			persisted.WorkspaceRoot = s.workspaceRoot
			if err := s.store.SetSetting(storageKey, persisted); err != nil {
				return settings, err
			}
		}
	}
	return settings, nil
}

func sameDirectory(a, b string) bool {
	a = canonicalDirectory(a)
	b = canonicalDirectory(b)
	if a == "" || b == "" {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func canonicalDirectory(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	return filepath.Clean(abs)
}

func normalizeDirectories(paths []string) ([]string, error) {
	seen := map[string]bool{}
	out := make([]string, 0, len(paths))
	add := func(raw string) error {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return nil
		}
		abs, err := filepath.Abs(raw)
		if err != nil {
			return fmt.Errorf("无效目录 %q: %w", raw, err)
		}
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			abs = resolved
		}
		abs = filepath.Clean(abs)
		info, err := os.Stat(abs)
		if err != nil || !info.IsDir() {
			return fmt.Errorf("授权目录不存在或不是目录: %s", abs)
		}
		key := abs
		if runtime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		if !seen[key] {
			seen[key] = true
			out = append(out, abs)
		}
		return nil
	}
	for _, path := range paths {
		if err := add(path); err != nil {
			return nil, err
		}
		if len(out) > 20 {
			return nil, errors.New("授权目录数量不能超过 20 个")
		}
	}
	sort.Strings(out)
	return out, nil
}

func validateASR(settings types.AppSettings) error {
	switch settings.ASRProvider {
	case "sensevoice", "command", "disabled":
	default:
		return fmt.Errorf("不支持的 ASR provider %q", settings.ASRProvider)
	}
	if settings.ASRProvider == "command" && strings.TrimSpace(settings.ASRCommand) == "" {
		return errors.New("command ASR 模式必须配置本地命令")
	}
	if settings.ASRTimeoutSeconds < 5 || settings.ASRTimeoutSeconds > 1800 {
		return errors.New("ASR 超时必须在 5 到 1800 秒之间")
	}
	return nil
}

func validateProxy(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Hostname() == "" {
		return "", fmt.Errorf("代理地址无效: %q", raw)
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https", "socks5", "socks5h":
		return parsed.String(), nil
	default:
		return "", fmt.Errorf("不支持的代理协议 %q（仅支持 http、https、socks5、socks5h）", parsed.Scheme)
	}
}

func normalizeCUAPermissionMode(mode types.CUAPermissionMode) types.CUAPermissionMode {
	switch strings.ToLower(strings.TrimSpace(string(mode))) {
	case string(types.CUAPermissionFull):
		return types.CUAPermissionFull
	default:
		return types.CUAPermissionConversation
	}
}

func (s *Service) Update(input types.AppSettings) (types.AppSettings, error) {
	input.AllowedDirectories = append([]string(nil), input.AllowedDirectories...)
	if input.MemoryAutoConsolidate == nil {
		existing, err := s.Get()
		if err != nil {
			return types.AppSettings{}, err
		}
		input.MemoryAutoConsolidate = existing.MemoryAutoConsolidate
	}
	proxyURL, err := validateProxy(input.HTTPProxy)
	if err != nil {
		return types.AppSettings{}, err
	}
	input.HTTPProxy = proxyURL
	input.NoProxy = strings.TrimSpace(input.NoProxy)
	directories, err := normalizeDirectories(input.AllowedDirectories)
	if err != nil {
		return types.AppSettings{}, err
	}
	input.WorkspaceRoot = s.workspaceRoot
	input.AllowedDirectories = directories
	if input.MaxConcurrentTasks < 1 || input.MaxConcurrentTasks > 8 {
		return types.AppSettings{}, errors.New("并发任务数必须在 1 到 8 之间")
	}
	if input.MaxTaskSteps < 1 || input.MaxTaskSteps > 50 {
		return types.AppSettings{}, errors.New("最大步骤数必须在 1 到 50 之间")
	}
	if input.Theme != "dark" && input.Theme != "light" {
		return types.AppSettings{}, errors.New("主题必须为 dark 或 light")
	}
	if err := validateASR(input); err != nil {
		return types.AppSettings{}, err
	}
	input.PermissionMode = security.NormalizePermissionMode(input.PermissionMode, input.AutoApproveL2)
	input.AutoApproveL2 = security.PermissionModeAllowsRisk(input.PermissionMode, types.RiskL2)
	input.CUAPermissionMode = normalizeCUAPermissionMode(input.CUAPermissionMode)
	if err := s.security.UpdatePolicy(security.Policy{
		Workspace:          s.workspaceRoot,
		AllowedDirectories: directories,
		PermissionMode:     input.PermissionMode,
		AutoApproveL2:      input.AutoApproveL2,
	}); err != nil {
		return types.AppSettings{}, err
	}
	if s.onCUAMode != nil {
		s.onCUAMode(input.CUAPermissionMode)
	}
	if err := s.store.SetSetting(storageKey, input); err != nil {
		return types.AppSettings{}, err
	}
	return input, nil
}
