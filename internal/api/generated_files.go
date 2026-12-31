package api

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/snowtraces/youyou/internal/security"
	"github.com/snowtraces/youyou/pkg/types"
)

var finalArtifactExtensions = map[string]struct{}{
	".docx": {}, ".gif": {}, ".jpeg": {}, ".jpg": {}, ".mp3": {}, ".mp4": {},
	".mov": {}, ".pdf": {}, ".png": {}, ".pptx": {}, ".svg": {}, ".wav": {},
	".webp": {}, ".xlsx": {}, ".zip": {},
}

func taskGeneratedFiles(detail *types.TaskDetail, policy security.Policy) ([]string, error) {
	recorded := make(map[string]string)
	artifacts := make(map[string]string)
	for _, execution := range detail.Executions {
		path := executionGeneratedPath(execution)
		if path == "" {
			continue
		}
		addGeneratedPath(recorded, path)
		if isFinalArtifact(path) {
			addGeneratedPath(artifacts, path)
		}
	}

	if detail.Task.CreatedAt > 0 && strings.TrimSpace(detail.Task.Workspace) != "" {
		root, err := filepath.EvalSymlinks(detail.Task.Workspace)
		if err != nil {
			if !os.IsNotExist(err) {
				return nil, err
			}
		} else {
			root, err = filepath.Abs(root)
			if err != nil {
				return nil, err
			}
			allowedRoots := append([]string{policy.Workspace}, policy.AllowedDirectories...)
			if !withinOrEqualAnyPath(root, allowedRoots) {
				return sortedGeneratedPaths(recorded), nil
			}
			err = filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				if path == root {
					return nil
				}
				if entry.IsDir() {
					if strings.HasPrefix(entry.Name(), ".") {
						return filepath.SkipDir
					}
					return nil
				}
				if !entry.Type().IsRegular() || !isFinalArtifact(path) {
					return nil
				}
				info, err := entry.Info()
				if err != nil {
					return err
				}
				if info.ModTime().UnixMilli() >= detail.Task.CreatedAt {
					addGeneratedPath(artifacts, path)
				}
				return nil
			})
			if err != nil {
				return nil, err
			}
		}
	}

	if len(artifacts) > 0 {
		return sortedGeneratedPaths(artifacts), nil
	}
	return sortedGeneratedPaths(recorded), nil
}

func addGeneratedPath(paths map[string]string, path string) {
	cleaned := filepath.Clean(strings.TrimSpace(path))
	if cleaned == "." || cleaned == "" {
		return
	}
	key := cleaned
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	paths[key] = cleaned
}

func sortedGeneratedPaths(paths map[string]string) []string {
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		out = append(out, path)
	}
	sort.Strings(out)
	return out
}

func isFinalArtifact(path string) bool {
	_, ok := finalArtifactExtensions[strings.ToLower(filepath.Ext(path))]
	return ok
}

func withinOrEqualAnyPath(path string, roots []string) bool {
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		absRoot, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		if resolvedRoot, err := filepath.EvalSymlinks(absRoot); err == nil {
			absRoot = resolvedRoot
		}
		rel, err := filepath.Rel(filepath.Clean(absRoot), filepath.Clean(path))
		if err == nil && (rel == "." || rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))) {
			return true
		}
	}
	return false
}
