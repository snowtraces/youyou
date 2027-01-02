// Package security implements the non-bypassable policy gate. Model output and
// untrusted content never set risk levels or change this policy.
package security

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"

	"github.com/snowtraces/youyou/internal/tool"
	"github.com/snowtraces/youyou/pkg/types"
)

type Action string

const (
	ActionAllow           Action = "allow"
	ActionRequireApproval Action = "approve"
	ActionDeny            Action = "deny"
)

type Decision struct {
	Action       Action
	Risk         types.RiskLevel
	Reason       string
	Rule         string
	ResolvedPath string
}

var ErrPathNotFound = errors.New("path not found")

type Policy struct {
	AllowedDirectories []string             `json:"allowed_directories"`
	Workspace          string               `json:"workspace"`
	PermissionMode     types.PermissionMode `json:"permission_mode"`
	AutoApproveL2      bool                 `json:"auto_approve_l2"`
}

func NormalizePermissionMode(mode types.PermissionMode, legacyAutoApproveL2 bool) types.PermissionMode {
	switch strings.ToLower(strings.TrimSpace(string(mode))) {
	case string(types.PermissionModeL1):
		return types.PermissionModeL1
	case string(types.PermissionModeL2):
		return types.PermissionModeL2
	case string(types.PermissionModeL3):
		return types.PermissionModeL3
	case string(types.PermissionModeL4):
		return types.PermissionModeL4
	case string(types.PermissionModeFull):
		return types.PermissionModeFull
	default:
		if legacyAutoApproveL2 {
			return types.PermissionModeL2
		}
		return types.PermissionModeL1
	}
}

func PermissionModeAllowsRisk(mode types.PermissionMode, risk types.RiskLevel) bool {
	switch mode {
	case types.PermissionModeFull, types.PermissionModeL4:
		return true
	case types.PermissionModeL3:
		return risk <= types.RiskL3
	case types.PermissionModeL2:
		return risk <= types.RiskL2
	default:
		return risk <= types.RiskL1
	}
}

type EvaluationInput struct {
	Tool     string
	BaseRisk types.RiskLevel
	Input    json.RawMessage
}

type Service struct {
	mu     sync.RWMutex
	policy Policy
}

type workspaceContextKey struct{}

// WithWorkspace scopes tool evaluation and path resolution to a task's bound
// workspace. It never mutates the Service-wide fallback policy, which keeps
// concurrently executing conversations isolated from each other.
func WithWorkspace(ctx context.Context, workspace string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, workspaceContextKey{}, strings.TrimSpace(workspace))
}

func WorkspaceFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	value, _ := ctx.Value(workspaceContextKey{}).(string)
	return value
}

func NewService(policy Policy) (*Service, error) {
	s := &Service{}
	if err := s.UpdatePolicy(policy); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Service) UpdatePolicy(policy Policy) error {
	if strings.TrimSpace(policy.Workspace) == "" {
		return errors.New("security workspace is required")
	}
	workspace, err := filepath.Abs(policy.Workspace)
	if err != nil {
		return fmt.Errorf("resolve workspace: %w", err)
	}
	directories := make([]string, 0, len(policy.AllowedDirectories))
	seen := map[string]bool{}
	// Workspace is the fallback/default root and is checked separately by
	// resolveWithin. It must not be copied into AllowedDirectories: doing so
	// would make the global workspace root (and every conversation below it)
	// accessible to every task-scoped call.
	for _, raw := range policy.AllowedDirectories {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		abs, err := filepath.Abs(raw)
		if err != nil {
			return fmt.Errorf("resolve allowed directory %q: %w", raw, err)
		}
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			abs = resolved
		}
		abs = filepath.Clean(abs)
		key := abs
		if runtime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		if !seen[key] {
			seen[key] = true
			directories = append(directories, abs)
		}
	}
	workspace = canonicalForExisting(workspace)
	mode := NormalizePermissionMode(policy.PermissionMode, policy.AutoApproveL2)
	s.mu.Lock()
	s.policy = Policy{
		AllowedDirectories: directories,
		Workspace:          workspace,
		PermissionMode:     mode,
		AutoApproveL2:      PermissionModeAllowsRisk(mode, types.RiskL2),
	}
	s.mu.Unlock()
	return nil
}

func (s *Service) Policy() Policy {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p := s.policy
	p.AllowedDirectories = append([]string(nil), s.policy.AllowedDirectories...)
	return p
}

func (s *Service) Evaluate(input EvaluationInput) Decision {
	s.mu.RLock()
	policy := s.policy
	policy.AllowedDirectories = append([]string(nil), policy.AllowedDirectories...)
	s.mu.RUnlock()
	return evaluate(policy, input)
}

// EvaluateFor evaluates a tool call using the workspace carried by ctx. The
// scoped workspace is implicitly authorized for this one call; global extra
// directories remain available as before.
func (s *Service) EvaluateFor(ctx context.Context, input EvaluationInput) Decision {
	policy, ok := s.policyForContext(ctx)
	if !ok {
		return Decision{
			Action: ActionDeny, Risk: input.BaseRisk, Rule: "workspace.invalid",
			Reason: "任务工作区路径无效，已拒绝执行",
		}
	}
	return evaluate(policy, input)
}

func evaluate(policy Policy, input EvaluationInput) Decision {
	risk := input.BaseRisk
	decision := Decision{Risk: risk}
	// Desktop and browser CUA tools are governed solely by their unified CUA
	// policy gate (conversation-scoped approval or full permission) to avoid
	// duplicate approvals and mismatched risk levels.
	if strings.HasPrefix(input.Tool, "computer.") || strings.HasPrefix(input.Tool, "browser.") {
		return Decision{
			Action: ActionAllow,
			Risk:   risk,
			Rule:   "cua.delegated",
			Reason: "交由 CUA 统一权限策略判定",
		}
	}

	var args map[string]any
	if len(input.Input) > 0 {
		if err := json.Unmarshal(input.Input, &args); err != nil {
			return Decision{Action: ActionDeny, Risk: risk, Rule: "input.invalid", Reason: "工具输入不是合法 JSON"}
		}
	}
	if args == nil {
		args = map[string]any{}
	}

	mode := NormalizePermissionMode(policy.PermissionMode, policy.AutoApproveL2)
	switch input.Tool {
	case tool.FilesystemRead, tool.FilesystemList, tool.FilesystemSearch, tool.FilesystemStat,
		tool.FilesystemWrite, tool.FilesystemDelete:
		rawPath, _ := args["path"].(string)
		mustExist := input.Tool == tool.FilesystemRead || input.Tool == tool.FilesystemList ||
			input.Tool == tool.FilesystemSearch || input.Tool == tool.FilesystemDelete
		resolved, err := resolveWithin(policy, rawPath, mustExist)
		if err != nil {
			rule := "path.scope"
			if errors.Is(err, ErrPathNotFound) {
				rule = "path.not_found"
			}
			return Decision{Action: ActionDeny, Risk: risk, Rule: rule, Reason: err.Error()}
		}
		decision.ResolvedPath = resolved
	case tool.ShellRun, tool.PowerShellRun:
		command, _ := args["command"].(string)
		workDir, _ := args["working_dir"].(string)
		resolved, err := resolveWithin(policy, workDir, true)
		if err != nil {
			rule := "path.scope"
			if errors.Is(err, ErrPathNotFound) {
				rule = "path.not_found"
			}
			return Decision{Action: ActionDeny, Risk: risk, Rule: rule, Reason: err.Error()}
		}
		decision.ResolvedPath = resolved
		cmdRisk, forcedApproval, rule, reason := classifyCommand(command)
		if cmdRisk > risk {
			risk = cmdRisk
			decision.Risk = cmdRisk
		}
		if forcedApproval {
			decision.Action = ActionRequireApproval
			decision.Rule = rule
			decision.Reason = reason
			return decision
		}
	}

	if PermissionModeAllowsRisk(mode, risk) {
		decision.Action = ActionAllow
		decision.Rule = "risk.allow"
		if mode == types.PermissionModeFull {
			decision.Reason = fmt.Sprintf("%s 操作在完全权限模式下自动放行", risk.String())
		} else {
			decision.Reason = fmt.Sprintf("%s 操作在当前放行等级（%s）内自动放行", risk.String(), strings.ToUpper(string(mode)))
		}
		return decision
	}

	decision.Action = ActionRequireApproval
	decision.Rule = fmt.Sprintf("approval.%s", strings.ToLower(risk.String()))
	decision.Reason = fmt.Sprintf("%s 操作超出当前放行等级（%s），需要审批", risk.String(), strings.ToUpper(string(mode)))
	return decision
}

func (s *Service) ResolveAllowedPath(rawPath string, mustExist bool) (string, error) {
	s.mu.RLock()
	policy := s.policy
	policy.AllowedDirectories = append([]string(nil), policy.AllowedDirectories...)
	s.mu.RUnlock()
	return resolveWithin(policy, rawPath, mustExist)
}

// ResolveAllowedPathFor resolves a tool path against the workspace scoped to
// ctx. Adapters must use this variant so relative and empty paths follow the
// executing task rather than the process-wide fallback workspace.
func (s *Service) ResolveAllowedPathFor(ctx context.Context, rawPath string, mustExist bool) (string, error) {
	policy, ok := s.policyForContext(ctx)
	if !ok {
		return "", errors.New("任务工作区路径无效")
	}
	return resolveWithin(policy, rawPath, mustExist)
}

func (s *Service) PolicyFor(ctx context.Context) Policy {
	policy, ok := s.policyForContext(ctx)
	if !ok {
		return Policy{}
	}
	return policy
}

func (s *Service) policyForContext(ctx context.Context) (Policy, bool) {
	policy := s.Policy()
	raw := WorkspaceFromContext(ctx)
	if raw == "" {
		return policy, true
	}
	if !filepath.IsAbs(raw) {
		return policy, false
	}
	workspace := canonicalForExisting(raw)
	if strings.TrimSpace(workspace) == "" {
		return policy, false
	}
	policy.Workspace = workspace
	policy.AllowedDirectories = append(append([]string(nil), policy.AllowedDirectories...), workspace)
	return policy, true
}

func (s *Service) Workspace() string {
	return s.Policy().Workspace
}

func resolveWithin(policy Policy, rawPath string, mustExist bool) (string, error) {
	if strings.TrimSpace(rawPath) == "" {
		rawPath = policy.Workspace
	}
	if !filepath.IsAbs(rawPath) {
		rawPath = filepath.Join(policy.Workspace, rawPath)
	}
	abs, err := filepath.Abs(rawPath)
	if err != nil {
		return "", fmt.Errorf("无法解析路径: %w", err)
	}
	abs = filepath.Clean(abs)
	resolved, err := canonicalPath(abs, false)
	if err != nil {
		return "", fmt.Errorf("无法解析路径: %w", err)
	}
	if isSensitivePath(resolved) {
		return "", errors.New("拒绝访问系统敏感目录或凭据目录")
	}
	mode := NormalizePermissionMode(policy.PermissionMode, policy.AutoApproveL2)
	if mode != types.PermissionModeFull {
		allowed := isWithin(policy.Workspace, resolved)
		for _, root := range policy.AllowedDirectories {
			if allowed {
				break
			}
			allowed = isWithin(root, resolved)
		}
		if !allowed {
			return "", fmt.Errorf("路径超出已授权的目录范围: %s", resolved)
		}
	}
	if mustExist {
		if _, err := os.Stat(resolved); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return "", fmt.Errorf("%w: 路径不存在或不可访问: %s", ErrPathNotFound, resolved)
			}
			return "", fmt.Errorf("路径不存在或不可访问: %s", resolved)
		}
	}
	return resolved, nil
}

func canonicalPath(abs string, mustExist bool) (string, error) {
	// EvalSymlinks requires every component to exist. For a new file we resolve
	// the nearest existing ancestor and append the remaining components.
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved), nil
	} else if mustExist {
		return "", err
	}
	parent := filepath.Dir(abs)
	if parent == abs {
		return abs, nil
	}
	resolvedParent, err := canonicalPath(parent, false)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolvedParent, filepath.Base(abs)), nil
}

func canonicalForExisting(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	return filepath.Clean(abs)
}

func isWithin(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func IsSensitivePath(path string) bool {
	return isSensitivePath(path)
}

func isSensitivePath(path string) bool {
	clean := filepath.Clean(path)
	lower := strings.ToLower(clean)
	if runtime.GOOS == "windows" {
		lower = strings.Join(strings.Split(lower, `\`), `/`)
	}
	sensitiveFragments := []string{
		"/windows/system32/config",
		"/windows/system32/drivers/etc",
		"/windows/syswow64/config",
		"/system volume information",
		"/$recycle.bin",
		"/.ssh",
		"/.gnupg",
		"/.aws",
		"/.azure",
		"/microsoft/credentials",
		"/microsoft/protect",
		"/microsoft/vault",
	}
	for _, fragment := range sensitiveFragments {
		if strings.Contains(lower, fragment) || strings.HasSuffix(lower, fragment) {
			return true
		}
	}
	home, err := os.UserHomeDir()
	if err == nil && runtime.GOOS == "windows" {
		homeLower := strings.ToLower(filepath.Clean(home))
		if strings.HasPrefix(lower, homeLower+"/appdata/roaming/microsoft/windows/") {
			return true
		}
	}
	return false
}

var (
	denyCommandPatterns = []struct {
		name    string
		pattern *regexp.Regexp
	}{
		{"command.deny.format", regexp.MustCompile(`(?i)(^|[;&|]\s*)(format(\.com)?\s+[a-z]:|diskpart\b|clear-disk\b|format-volume\b|bcdedit\b|vssadmin\s+delete\b|cipher\s+/w)`)},
		{"command.deny.power", regexp.MustCompile(`(?i)(^|[;&|]\s*)(shutdown\b|restart-computer\b|stop-computer\b|set-executionpolicy\s+unrestricted\b)`)},
		{"command.deny.defender", regexp.MustCompile(`(?i)(add-mppreference\s+-exclusion|set-mppreference\s+-disable|netsh\s+advfirewall\s+set\s+.*\s+state\s+off)`)},
		{"command.deny.credentials", regexp.MustCompile(`(?i)(\.ssh[\\/]|\.gnupg[\\/]|\.aws[\\/]|appdata[\\/](roaming|local)[\\/]microsoft[\\/](credentials|protect|vault)|windows[\\/]system32[\\/](config|drivers[\\/]etc)[\\/]|\\sam\b)`)},
	}
	l3CommandPatterns = []struct {
		name    string
		pattern *regexp.Regexp
	}{
		{"command.delete", regexp.MustCompile(`(?i)(^|[;&|]\s*)(remove-item\b|rm\b|del\b|erase\b|rmdir\b|rd\b|reg\s+delete\b|sc\s+delete\b|remove-appxpackage\b)`)},
		{"command.install", regexp.MustCompile(`(?i)(^|[;&|]\s*)(winget\s+(install|upgrade|uninstall)\b|choco\s+(install|uninstall|upgrade)\b|install-package\b|msiexec\b|npm\s+(install|uninstall)\b|pnpm\s+(add|install|remove)\b|pip\s+install\b|pip3\s+install\b|go\s+install\b|docker\s+(run|rm|rmi|system)\b|kubectl\s+(apply|delete|replace)\b|terraform\s+(apply|destroy)\b)`)},
		{"command.deploy", regexp.MustCompile(`(?i)(^|[;&|]\s*)(deploy\b|helm\s+(install|upgrade|uninstall)\b|ansible-playbook\b|serverless\s+deploy\b|vercel\b|netlify\s+deploy\b)`)},
		{"command.system_change", regexp.MustCompile(`(?i)(register-scheduledtask\b|unregister-scheduledtask\b|new-scheduledtask(action|trigger|settingsset)\b|schtasks(\.exe)?\s+/(create|change|delete)\b|new-service\b|set-service\b|sc(\.exe)?\s+(create|config|delete|stop|start)\b|set-itemproperty\b[^\r\n]*(hk(lm|cu|cr|u):|registry::)|new-itemproperty\b[^\r\n]*(hk(lm|cu|cr|u):|registry::)|reg\s+(add|delete|import)\b)`)},
	}
	l4CommandPatterns = []struct {
		name    string
		pattern *regexp.Regexp
	}{
		{"command.external_send", regexp.MustCompile(`(?i)(send-mailmessage\b|start-process\s+https?://|invoke-restmethod\b[^\r\n]*-method\s+post\b|invoke-webrequest\b[^\r\n]*-method\s+post\b|curl(\.exe)?\b[^\r\n]*(\s-x\s+|\s--request\s+)post\b|git\s+push\b|gh\s+(pr\s+merge|release\s+create|repo\s+delete)\b)`)},
		{"command.publish", regexp.MustCompile(`(?i)(^|[;&|]\s*)(npm\s+publish\b|pnpm\s+publish\b|twine\s+upload\b|nuget\s+push\b|cargo\s+publish\b|docker\s+push\b)`)},
	}
)

func classifyCommand(command string) (types.RiskLevel, bool, string, string) {
	command = strings.TrimSpace(command)
	if command == "" {
		return types.RiskL2, false, "command.empty", ""
	}
	for _, item := range denyCommandPatterns {
		if item.pattern.MatchString(command) {
			return types.RiskL4, true, item.name, "命令属于高危系统操作，任何权限模式下均需强制审批"
		}
	}
	for _, item := range l4CommandPatterns {
		if item.pattern.MatchString(command) {
			return types.RiskL4, false, item.name, "命令包含对外发送或发布行为"
		}
	}
	for _, item := range l3CommandPatterns {
		if item.pattern.MatchString(command) {
			return types.RiskL3, false, item.name, "命令包含删除、安装或部署行为"
		}
	}
	return types.RiskL2, false, "command.normal", ""
}

func SummarizeInput(input map[string]any) string {
	if command, ok := input["command"].(string); ok {
		if len(command) > 500 {
			command = command[:500] + "…"
		}
		if workDir, ok := input["working_dir"].(string); ok && workDir != "" {
			return fmt.Sprintf("%s  ·  %s", command, workDir)
		}
		return command
	}
	if path, ok := input["path"].(string); ok {
		return path
	}
	raw, _ := json.Marshal(input)
	if len(raw) > 500 {
		return string(raw[:500]) + "…"
	}
	return string(raw)
}
