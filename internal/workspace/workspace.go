// Package workspace resolves the app-managed workspace root and validates
// folders that a conversation may bind as its workspace.
package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/snowtraces/youyou/internal/security"
)

var ownerIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// Manager owns the root below which default per-conversation/task folders are
// created. Selecting a custom workspace never changes this root.
type Manager struct {
	root string
}

// DefaultRoot returns ~/.youyou/workspace. YOUYOU_WORKSPACE overrides the root
// (useful for portable deployments and tests).
func DefaultRoot() (string, error) {
	if override := strings.TrimSpace(os.Getenv("YOUYOU_WORKSPACE")); override != "" {
		abs, err := filepath.Abs(override)
		if err != nil {
			return "", fmt.Errorf("resolve YOUYOU_WORKSPACE: %w", err)
		}
		return filepath.Clean(abs), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home: %w", err)
	}
	return filepath.Join(home, ".youyou", "workspace"), nil
}

func New(root string) (*Manager, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		resolved, err := DefaultRoot()
		if err != nil {
			return nil, err
		}
		root = resolved
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace root: %w", err)
	}
	abs = filepath.Clean(abs)
	if err := validateRoot(abs); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, fmt.Errorf("create workspace root: %w", err)
	}
	if err := ensureRealDirectory(abs); err != nil {
		return nil, fmt.Errorf("invalid workspace root: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = filepath.Clean(resolved)
	}
	return &Manager{root: abs}, nil
}

func (m *Manager) Root() string {
	if m == nil {
		return ""
	}
	return m.root
}

// Default returns the managed default folder for an owner id (conversation or
// standalone task). It does not touch the filesystem.
func (m *Manager) Default(ownerID string) (string, error) {
	if m == nil || m.root == "" {
		return "", errors.New("workspace manager is unavailable")
	}
	if err := validateOwnerID(ownerID); err != nil {
		return "", err
	}
	return filepath.Join(m.root, ownerID), nil
}

// EnsureDefault creates (when needed) and returns the managed default folder.
// It rejects symlink/junction escapes outside the workspace root.
func (m *Manager) EnsureDefault(ownerID string) (string, error) {
	dir, err := m.Default(ownerID)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create default workspace: %w", err)
	}
	if err := ensureRealDirectory(dir); err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("resolve default workspace: %w", err)
	}
	resolved = filepath.Clean(resolved)
	if resolved == m.root || !isWithinPath(m.root, resolved) || !samePath(dir, resolved) {
		return "", errors.New("默认工作区解析到工作区根目录之外，已拒绝使用")
	}
	return resolved, nil
}

// ValidateBound re-validates a stored workspace binding immediately before
// use (task creation, resume, and every executed step). A custom folder that
// was deleted, moved to a system location, or replaced by a symlink/junction
// is rejected instead of silently authorizing the new target. Managed
// default folders are recreated when missing and must stay directly below the
// managed root.
func (m *Manager) ValidateBound(stored string) (string, error) {
	if m == nil || m.root == "" {
		return "", errors.New("workspace manager is unavailable")
	}
	stored = strings.TrimSpace(stored)
	if stored == "" {
		return "", errors.New("工作区路径为空")
	}
	if !filepath.IsAbs(stored) {
		return "", errors.New("工作区路径必须是绝对路径")
	}
	abs := filepath.Clean(stored)
	if isWithinPath(m.root, abs) {
		if samePath(abs, m.root) || !samePath(filepath.Dir(abs), m.root) {
			return "", errors.New("托管工作区路径无效，已拒绝使用")
		}
		if err := os.MkdirAll(abs, 0o755); err != nil {
			return "", fmt.Errorf("恢复默认工作区失败: %w", err)
		}
		if err := ensureRealDirectory(abs); err != nil {
			return "", err
		}
		resolved, err := filepath.EvalSymlinks(abs)
		if err != nil {
			return "", fmt.Errorf("无法解析默认工作区: %w", err)
		}
		resolved = filepath.Clean(resolved)
		if !samePath(abs, resolved) || !isWithinPath(m.root, resolved) {
			return "", errors.New("工作区目录被符号链接或联接替换，已拒绝使用")
		}
		return resolved, nil
	}
	resolved, err := m.ValidateSelection(abs)
	if err != nil {
		return "", err
	}
	if !samePath(abs, resolved) {
		return "", errors.New("工作区目录被符号链接或联接替换，请重新选择文件夹")
	}
	return resolved, nil
}

// ValidateSelection validates and canonicalizes a user-selected workspace
// folder. It must be an existing directory outside the managed root (including
// its ancestors, so the root cannot be exposed via a parent selection).
func (m *Manager) ValidateSelection(raw string) (string, error) {
	if m == nil || m.root == "" {
		return "", errors.New("workspace manager is unavailable")
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("请选择工作区文件夹")
	}
	expanded, err := expandHome(raw)
	if err != nil {
		return "", fmt.Errorf("无法解析文件夹路径: %w", err)
	}
	if !filepath.IsAbs(expanded) {
		return "", errors.New("工作区文件夹必须是绝对路径")
	}
	abs := filepath.Clean(expanded)
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("工作区文件夹不存在或不可访问: %s", abs)
	}
	if !info.IsDir() {
		return "", errors.New("工作区必须是一个文件夹")
	}
	if err := ensureRealDirectory(abs); err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("无法解析工作区文件夹: %w", err)
	}
	resolved = filepath.Clean(resolved)
	if err := validateRoot(resolved); err != nil {
		return "", err
	}
	if isWithinPath(m.root, resolved) {
		return "", errors.New("不能选择工作区根目录或其子目录；请使用默认工作区，或选择其他项目文件夹")
	}
	if isWithinPath(resolved, m.root) {
		return "", errors.New("不能选择工作区根目录的父目录；请选择一个独立的项目文件夹")
	}
	return resolved, nil
}

func validateRoot(path string) error {
	if isVolumeRoot(path) {
		return errors.New("不能将磁盘根目录作为工作区")
	}
	if isSystemLocation(path) {
		return errors.New("不能将系统目录作为工作区")
	}
	if security.IsSensitivePath(path) {
		return errors.New("不能将系统敏感目录或凭据目录作为工作区")
	}
	return nil
}

func validateOwnerID(id string) error {
	if !ownerIDPattern.MatchString(id) {
		return errors.New("会话标识不能用作工作区目录名")
	}
	name := strings.ToUpper(id)
	if dot := strings.IndexByte(name, '.'); dot >= 0 {
		name = name[:dot]
	}
	switch name {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return errors.New("会话标识不能用作工作区目录名")
	}
	return nil
}

// ensureRealDirectory rejects directory symlinks and NTFS junctions. Go's
// filepath.EvalSymlinks does not follow junctions on Windows, so checking the
// final component with Lstat is required to prevent a previously safe binding
// from silently pointing at another location.
func ensureRealDirectory(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("工作区文件夹不存在或不可访问: %s", path)
	}
	if info.Mode()&os.ModeSymlink != 0 || info.Mode()&os.ModeIrregular != 0 {
		return errors.New("不能使用符号链接或联接目录作为工作区，请选择实际文件夹")
	}
	if !info.IsDir() {
		return errors.New("工作区必须是一个文件夹")
	}
	return nil
}

func expandHome(raw string) (string, error) {
	if raw != "~" && !strings.HasPrefix(raw, "~/") && !strings.HasPrefix(raw, `~\`) {
		return raw, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if raw == "~" {
		return home, nil
	}
	return filepath.Join(home, raw[2:]), nil
}

func isVolumeRoot(path string) bool {
	clean := filepath.Clean(path)
	volumeRoot := filepath.Clean(filepath.VolumeName(clean) + string(filepath.Separator))
	return strings.EqualFold(clean, volumeRoot)
}

func isSystemLocation(path string) bool {
	clean := filepath.Clean(path)
	volumeRoot := filepath.Clean(filepath.VolumeName(clean) + string(filepath.Separator))
	if strings.EqualFold(clean, volumeRoot) {
		return true
	}
	for _, envName := range []string{"SystemRoot", "ProgramFiles", "ProgramFiles(x86)", "ProgramData"} {
		root := strings.TrimSpace(os.Getenv(envName))
		if root == "" {
			continue
		}
		if abs, err := filepath.Abs(root); err == nil && isWithinPath(filepath.Clean(abs), clean) {
			return true
		}
	}
	return false
}

func isWithinPath(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

func samePath(a, b string) bool {
	a = filepath.Clean(a)
	b = filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}
