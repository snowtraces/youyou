// Package filesystem implements scoped read, write, search and delete tools.
// Every operation re-checks the Security Service path boundary so a tool can
// never be invoked outside the configured roots, even without the task engine.
package filesystem

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/snowtraces/youyou/internal/security"
	"github.com/snowtraces/youyou/internal/tool"
	"github.com/snowtraces/youyou/pkg/types"
)

type Adapter struct {
	name     string
	security *security.Service
}

func NewAll(sec *security.Service) []*Adapter {
	names := []string{
		tool.FilesystemRead, tool.FilesystemList, tool.FilesystemSearch, tool.FilesystemStat,
		tool.FilesystemWrite, tool.FilesystemDelete,
	}
	out := make([]*Adapter, 0, len(names))
	for _, name := range names {
		out = append(out, &Adapter{name: name, security: sec})
	}
	return out
}

func (a *Adapter) Name() string { return a.name }

func (a *Adapter) Description() string {
	switch a.name {
	case tool.FilesystemRead:
		return "Read a UTF-8 text file inside an authorised directory. Supports a byte limit and reports truncation."
	case tool.FilesystemList:
		return "List files and directories inside an authorised directory, optionally recursively."
	case tool.FilesystemSearch:
		return "Search file names and UTF-8 text contents for a literal keyword inside authorised directories. Returns path, line number and a text preview."
	case tool.FilesystemStat:
		return "Read metadata for a file or directory inside an authorised directory."
	case tool.FilesystemWrite:
		return "Create or replace a UTF-8 text file atomically inside an authorised directory. This is an L2 write and may require approval."
	case tool.FilesystemDelete:
		return "Delete a file or directory inside an authorised directory. This is an L3 destructive operation and always requires approval."
	default:
		return "Scoped filesystem operation"
	}
}

func (a *Adapter) RiskLevel() types.RiskLevel {
	switch a.name {
	case tool.FilesystemWrite:
		return types.RiskL2
	case tool.FilesystemDelete:
		return types.RiskL3
	default:
		return types.RiskL0
	}
}

func (a *Adapter) Timeout() time.Duration {
	if a.name == tool.FilesystemSearch || a.name == tool.FilesystemList {
		return 60 * time.Second
	}
	return 30 * time.Second
}

func (a *Adapter) Idempotent() bool {
	switch a.name {
	case tool.FilesystemRead, tool.FilesystemList, tool.FilesystemSearch, tool.FilesystemStat:
		return true
	default:
		return false
	}
}

func (a *Adapter) InputSchema() map[string]any {
	switch a.name {
	case tool.FilesystemRead:
		return objectSchema(map[string]any{
			"path":      pathProp(),
			"max_bytes": map[string]any{"type": "integer", "minimum": 1, "maximum": 2097152},
		}, []any{"path"})
	case tool.FilesystemList:
		return objectSchema(map[string]any{
			"path":           pathProp(),
			"recursive":      map[string]any{"type": "boolean"},
			"include_hidden": map[string]any{"type": "boolean"},
			"max_entries":    map[string]any{"type": "integer", "minimum": 1, "maximum": 5000},
		}, []any{"path"})
	case tool.FilesystemSearch:
		return objectSchema(map[string]any{
			"path":           pathProp(),
			"query":          map[string]any{"type": "string", "minLength": 1, "maxLength": 500},
			"file_pattern":   map[string]any{"type": "string", "maxLength": 200},
			"case_sensitive": map[string]any{"type": "boolean"},
			"include_hidden": map[string]any{"type": "boolean"},
			"max_results":    map[string]any{"type": "integer", "minimum": 1, "maximum": 500},
			"max_file_bytes": map[string]any{"type": "integer", "minimum": 1, "maximum": 4194304},
		}, []any{"path", "query"})
	case tool.FilesystemStat:
		return objectSchema(map[string]any{"path": pathProp()}, []any{"path"})
	case tool.FilesystemWrite:
		return objectSchema(map[string]any{
			"path":        pathProp(),
			"content":     map[string]any{"type": "string", "maxLength": 5000000},
			"create_dirs": map[string]any{"type": "boolean"},
		}, []any{"path", "content"})
	case tool.FilesystemDelete:
		return objectSchema(map[string]any{
			"path":      pathProp(),
			"recursive": map[string]any{"type": "boolean"},
		}, []any{"path"})
	default:
		return objectSchema(map[string]any{}, []any{})
	}
}

func objectSchema(properties map[string]any, required []any) map[string]any {
	return map[string]any{
		"type":                 "object",
		"properties":           properties,
		"required":             required,
		"additionalProperties": false,
	}
}

func pathProp() map[string]any {
	return map[string]any{"type": "string", "minLength": 1, "maxLength": 4096}
}

func (a *Adapter) OutputSchema() map[string]any { return map[string]any{"type": "object"} }

func (a *Adapter) Execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return &types.ToolResult{Success: false, Error: "操作已取消"}, nil
	}
	switch a.name {
	case tool.FilesystemRead:
		return a.read(ctx, raw)
	case tool.FilesystemList:
		return a.list(ctx, raw)
	case tool.FilesystemSearch:
		return a.search(ctx, raw)
	case tool.FilesystemStat:
		return a.stat(ctx, raw)
	case tool.FilesystemWrite:
		return a.write(ctx, raw)
	case tool.FilesystemDelete:
		return a.delete(ctx, raw)
	default:
		return &types.ToolResult{Success: false, Error: "未知文件系统操作"}, nil
	}
}

func (a *Adapter) resolve(ctx context.Context, rawPath string, mustExist bool) (string, error) {
	return a.security.ResolveAllowedPathFor(ctx, rawPath, mustExist)
}

func failure(err error) *types.ToolResult {
	return &types.ToolResult{Success: false, Error: err.Error()}
}

func (a *Adapter) read(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	var in struct {
		Path     string `json:"path"`
		MaxBytes int    `json:"max_bytes"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return failure(err), nil
	}
	if in.MaxBytes <= 0 {
		in.MaxBytes = 256 * 1024
	}
	resolved, err := a.resolve(ctx, in.Path, true)
	if err != nil {
		return failure(err), nil
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return failure(err), nil
	}
	if info.IsDir() {
		return &types.ToolResult{Success: false, Error: "目标路径是目录，不是文件"}, nil
	}
	f, err := os.Open(resolved)
	if err != nil {
		return failure(err), nil
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(in.MaxBytes)+1))
	if err != nil {
		return failure(err), nil
	}
	truncated := len(data) > in.MaxBytes
	if truncated {
		data = data[:in.MaxBytes]
	}
	if !utf8.Valid(data) || (len(data) > 0 && strings.ContainsRune(string(data), '\x00')) {
		return &types.ToolResult{Success: false, Error: "检测到二进制内容，filesystem.read 只支持 UTF-8 文本文件"}, nil
	}
	output := string(data)
	if truncated {
		output += fmt.Sprintf("\n…（文件超过 %d 字节，已截断）", in.MaxBytes)
	}
	return &types.ToolResult{
		Success: true,
		Output:  output,
		Data: map[string]any{
			"path":      resolved,
			"size":      info.Size(),
			"truncated": truncated,
			"content":   string(data),
		},
		Metadata: map[string]any{"untrusted": true, "content_kind": "file-content", "modified_at": info.ModTime().UnixMilli()},
	}, nil
}

type listEntry struct {
	Name         string `json:"name"`
	Path         string `json:"path"`
	RelativePath string `json:"relative_path"`
	Type         string `json:"type"`
	Size         int64  `json:"size,omitempty"`
	ModifiedAt   int64  `json:"modified_at,omitempty"`
}

func (a *Adapter) list(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	var in struct {
		Path          string `json:"path"`
		Recursive     bool   `json:"recursive"`
		IncludeHidden bool   `json:"include_hidden"`
		MaxEntries    int    `json:"max_entries"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return failure(err), nil
	}
	if in.MaxEntries <= 0 {
		in.MaxEntries = 500
	}
	resolved, err := a.resolve(ctx, in.Path, true)
	if err != nil {
		return failure(err), nil
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return failure(err), nil
	}
	if !info.IsDir() {
		return &types.ToolResult{Success: false, Error: "目标路径不是目录"}, nil
	}
	entries := make([]listEntry, 0)
	truncated := false
	add := func(p string, d os.DirEntry) error {
		rel, _ := filepath.Rel(resolved, p)
		entryInfo, err := d.Info()
		if err != nil {
			return nil
		}
		kind := "file"
		if d.IsDir() {
			kind = "directory"
		} else if entryInfo.Mode()&os.ModeSymlink != 0 {
			kind = "symlink"
		}
		entries = append(entries, listEntry{
			Name: d.Name(), Path: p, RelativePath: filepath.ToSlash(rel), Type: kind,
			Size: entryInfo.Size(), ModifiedAt: entryInfo.ModTime().UnixMilli(),
		})
		if len(entries) >= in.MaxEntries {
			truncated = true
			return filepath.SkipAll
		}
		return nil
	}
	if in.Recursive {
		err = filepath.WalkDir(resolved, func(p string, d os.DirEntry, walkErr error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if walkErr != nil {
				return nil
			}
			if p == resolved {
				return nil
			}
			if !in.IncludeHidden && strings.HasPrefix(d.Name(), ".") {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			return add(p, d)
		})
	} else {
		var dirEntries []os.DirEntry
		dirEntries, err = os.ReadDir(resolved)
		if err == nil {
			sort.Slice(dirEntries, func(i, j int) bool {
				di, _ := dirEntries[i].Info()
				dj, _ := dirEntries[j].Info()
				if di.IsDir() != dj.IsDir() {
					return di.IsDir()
				}
				return strings.ToLower(dirEntries[i].Name()) < strings.ToLower(dirEntries[j].Name())
			})
			for _, d := range dirEntries {
				if !in.IncludeHidden && strings.HasPrefix(d.Name(), ".") {
					continue
				}
				if err = add(filepath.Join(resolved, d.Name()), d); err != nil {
					break
				}
			}
		}
	}
	if err != nil && !errors.Is(err, filepath.SkipAll) {
		if ctx.Err() != nil {
			return &types.ToolResult{Success: false, Error: "操作已取消"}, nil
		}
		return failure(err), nil
	}
	lines := make([]string, 0, len(entries))
	for _, entry := range entries {
		lines = append(lines, fmt.Sprintf("%s\t%s", entry.Type, entry.RelativePath))
	}
	return &types.ToolResult{
		Success:  true,
		Output:   strings.Join(lines, "\n"),
		Data:     map[string]any{"path": resolved, "entries": entries, "truncated": truncated},
		Metadata: map[string]any{"untrusted": true, "content_kind": "directory-listing"},
	}, nil
}

type searchMatch struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

func (a *Adapter) search(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	var in struct {
		Path          string `json:"path"`
		Query         string `json:"query"`
		FilePattern   string `json:"file_pattern"`
		CaseSensitive bool   `json:"case_sensitive"`
		IncludeHidden bool   `json:"include_hidden"`
		MaxResults    int    `json:"max_results"`
		MaxFileBytes  int    `json:"max_file_bytes"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return failure(err), nil
	}
	if in.MaxResults <= 0 {
		in.MaxResults = 50
	}
	if in.MaxFileBytes <= 0 {
		in.MaxFileBytes = 1024 * 1024
	}
	if in.FilePattern != "" {
		if _, err := path.Match(in.FilePattern, "probe.txt"); err != nil {
			return &types.ToolResult{Success: false, Error: "无效的 file_pattern 通配符: " + err.Error()}, nil
		}
	}
	resolved, err := a.resolve(ctx, in.Path, true)
	if err != nil {
		return failure(err), nil
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return failure(err), nil
	}
	needle := in.Query
	if !in.CaseSensitive {
		needle = strings.ToLower(needle)
	}
	matches := make([]searchMatch, 0)
	filesScanned := 0
	truncated := false
	inspect := func(p string, d os.DirEntry) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !in.IncludeHidden && strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		if in.FilePattern != "" {
			if ok, _ := path.Match(in.FilePattern, d.Name()); !ok {
				// A file may still contain the query; pattern only filters files.
				return nil
			}
		}
		if strings.HasPrefix(d.Name(), ".") && !in.IncludeHidden {
			return nil
		}
		fileInfo, err := os.Stat(p)
		if err != nil || !fileInfo.Mode().IsRegular() || fileInfo.Size() > int64(in.MaxFileBytes) {
			return nil
		}
		filesScanned++
		f, err := os.Open(p)
		if err != nil {
			return nil
		}
		defer f.Close()
		reader := bufio.NewReader(f)
		lineNo := 0
		for {
			lineBytes, readErr := reader.ReadBytes('\n')
			if len(lineBytes) == 0 && readErr != nil {
				break
			}
			lineNo++
			text := strings.TrimRight(string(lineBytes), "\r\n")
			haystack := text
			if !in.CaseSensitive {
				haystack = strings.ToLower(haystack)
			}
			if strings.Contains(haystack, needle) {
				if len(text) > 400 {
					text = text[:400] + "…"
				}
				matches = append(matches, searchMatch{Path: p, Line: lineNo, Text: text})
				if len(matches) >= in.MaxResults {
					truncated = true
					return filepath.SkipAll
				}
			}
			if readErr != nil {
				break
			}
		}
		return nil
	}
	if info.IsDir() {
		err = filepath.WalkDir(resolved, func(p string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			if p == resolved {
				return nil
			}
			if d.IsDir() {
				if !in.IncludeHidden && strings.HasPrefix(d.Name(), ".") {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			if in.FilePattern != "" {
				if ok, _ := path.Match(in.FilePattern, d.Name()); !ok {
					return nil
				}
			}
			return inspect(p, d)
		})
	} else if info.Mode().IsRegular() {
		err = inspect(resolved, fileEntry{FileInfo: info, name: filepath.Base(resolved)})
	} else {
		return &types.ToolResult{Success: false, Error: "仅支持搜索普通文件或目录"}, nil
	}
	if err != nil && !errors.Is(err, filepath.SkipAll) {
		if ctx.Err() != nil {
			return &types.ToolResult{Success: false, Error: "操作已取消"}, nil
		}
		return failure(err), nil
	}
	lines := make([]string, 0, len(matches))
	for _, match := range matches {
		lines = append(lines, fmt.Sprintf("%s:%d: %s", match.Path, match.Line, match.Text))
	}
	if len(lines) == 0 {
		if filesScanned == 0 {
			// "No files were inspected" is not evidence that a keyword is
			// absent. Treating it as a successful search previously let an
			// empty raw/download directory masquerade as "no match" and drove
			// the planner to keep writing templates instead of fixing the
			// missing source data.
			return &types.ToolResult{
				Success: false,
				Error:   "未扫描任何文件（files_scanned=0）：目标目录为空、文件被筛选条件排除或超过大小限制；这不等于内容中不存在该关键词。请先列出目录确认文件存在，或调整筛选条件后重试。",
				Data:    map[string]any{"matches": matches, "truncated": truncated, "files_scanned": filesScanned},
				Metadata: map[string]any{
					"untrusted": true, "content_kind": "search-results",
				},
			}, nil
		}
		lines = []string{fmt.Sprintf("已扫描 %d 个文件，未找到匹配项", filesScanned)}
	}
	return &types.ToolResult{
		Success:  true,
		Output:   strings.Join(lines, "\n"),
		Data:     map[string]any{"matches": matches, "truncated": truncated, "files_scanned": filesScanned},
		Metadata: map[string]any{"untrusted": true, "content_kind": "search-results"},
	}, nil
}

// fileEntry adapts os.FileInfo to os.DirEntry for single-file search.
type fileEntry struct {
	os.FileInfo
	name string
}

func (f fileEntry) Name() string               { return f.name }
func (f fileEntry) Type() os.FileMode          { return f.Mode().Type() }
func (f fileEntry) Info() (os.FileInfo, error) { return f.FileInfo, nil }

func (a *Adapter) stat(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	var in struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return failure(err), nil
	}
	resolved, err := a.resolve(ctx, in.Path, true)
	if err != nil {
		return failure(err), nil
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return failure(err), nil
	}
	kind := "file"
	if info.IsDir() {
		kind = "directory"
	}
	data := map[string]any{
		"path": resolved, "name": info.Name(), "type": kind, "size": info.Size(),
		"modified_at": info.ModTime().UnixMilli(), "read_only": info.Mode().Perm()&0o200 == 0,
	}
	output := fmt.Sprintf("%s\n类型: %s\n大小: %d bytes\n修改时间: %s", resolved, kind, info.Size(), info.ModTime().Format(time.RFC3339))
	return &types.ToolResult{Success: true, Output: output, Data: data,
		Metadata: map[string]any{"untrusted": true, "content_kind": "file-metadata"}}, nil
}

func (a *Adapter) write(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	var in struct {
		Path       string `json:"path"`
		Content    string `json:"content"`
		CreateDirs *bool  `json:"create_dirs"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return failure(err), nil
	}
	createDirs := true
	if in.CreateDirs != nil {
		createDirs = *in.CreateDirs
	}
	resolved, err := a.resolve(ctx, in.Path, false)
	if err != nil {
		return failure(err), nil
	}
	if a.isProtectedRoot(ctx, resolved) {
		return &types.ToolResult{Success: false, Error: "不能将授权根目录本身作为文件写入"}, nil
	}
	content := in.Content
	// Windows PowerShell 5.1 treats BOM-less UTF-8 .ps1 files as ANSI, which
	// breaks Chinese strings and regular expressions. Add UTF-8 BOM for
	// PowerShell script modules so generated scripts stay portable.
	if isPowerShellScript(resolved) && !strings.HasPrefix(content, "\uFEFF") {
		content = "\uFEFF" + content
	}
	if info, statErr := os.Stat(resolved); statErr == nil && info.IsDir() {
		return &types.ToolResult{Success: false, Error: "目标路径是目录，不能作为文件写入"}, nil
	}
	parent := filepath.Dir(resolved)
	if _, statErr := os.Stat(parent); errors.Is(statErr, os.ErrNotExist) {
		if !createDirs {
			return &types.ToolResult{Success: false, Error: "父目录不存在，且 create_dirs=false"}, nil
		}
		if err := os.MkdirAll(parent, 0o755); err != nil {
			return failure(err), nil
		}
	} else if statErr != nil {
		return failure(statErr), nil
	}
	var previous []byte
	existed := false
	if data, readErr := os.ReadFile(resolved); readErr == nil {
		existed = true
		previous = data
	}
	mode := os.FileMode(0o644)
	if info, statErr := os.Stat(resolved); statErr == nil {
		mode = info.Mode().Perm()
	}
	temp, err := os.CreateTemp(parent, ".youyou-write-*")
	if err != nil {
		return failure(err), nil
	}
	tempPath := temp.Name()
	cleanup := func() {
		_ = temp.Close()
		_ = os.Remove(tempPath)
	}
	if _, err := temp.WriteString(content); err != nil {
		cleanup()
		return failure(err), nil
	}
	if err := temp.Sync(); err != nil {
		cleanup()
		return failure(err), nil
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempPath)
		return failure(err), nil
	}
	if err := os.Chmod(tempPath, mode); err != nil {
		_ = os.Remove(tempPath)
		return failure(err), nil
	}
	if err := os.Rename(tempPath, resolved); err != nil {
		_ = os.Remove(tempPath)
		return failure(err), nil
	}
	sum := sha256.Sum256([]byte(content))
	info, _ := os.Stat(resolved)
	size := int64(len(content))
	if info != nil {
		size = info.Size()
	}
	change := "created"
	if existed {
		change = "modified"
	}
	_ = previous
	return &types.ToolResult{
		Success: true,
		Output:  fmt.Sprintf("%s %s（%d bytes）", change, resolved, size),
		Data: map[string]any{
			"path": resolved, "bytes_written": size, "created": !existed, "changed": change,
			"sha256": hex.EncodeToString(sum[:]),
		},
		Metadata: map[string]any{"untrusted": true, "content_kind": "write-result"},
	}, nil
}

func isPowerShellScript(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".ps1", ".psm1", ".psd1":
		return true
	default:
		return false
	}
}

func (a *Adapter) delete(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	var in struct {
		Path      string `json:"path"`
		Recursive bool   `json:"recursive"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return failure(err), nil
	}
	resolved, err := a.resolve(ctx, in.Path, true)
	if err != nil {
		return failure(err), nil
	}
	if a.isProtectedRoot(ctx, resolved) {
		return &types.ToolResult{Success: false, Error: "拒绝删除授权根目录或工作区根目录"}, nil
	}
	info, err := os.Lstat(resolved)
	if err != nil {
		return failure(err), nil
	}
	kind := "file"
	if info.IsDir() {
		kind = "directory"
		if in.Recursive {
			err = os.RemoveAll(resolved)
		} else {
			err = os.Remove(resolved)
		}
	} else {
		err = os.Remove(resolved)
	}
	if err != nil {
		return failure(err), nil
	}
	return &types.ToolResult{
		Success:  true,
		Output:   fmt.Sprintf("deleted %s (%s)", resolved, kind),
		Data:     map[string]any{"path": resolved, "kind": kind, "recursive": in.Recursive},
		Metadata: map[string]any{"untrusted": true, "content_kind": "delete-result"},
	}, nil
}

func (a *Adapter) isProtectedRoot(ctx context.Context, resolved string) bool {
	policy := a.security.PolicyFor(ctx)
	candidates := append([]string{policy.Workspace}, policy.AllowedDirectories...)
	for _, candidate := range candidates {
		if samePath(candidate, resolved) {
			return true
		}
	}
	return false
}

func samePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}
