package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	previewCacheDirName      = ".preview"
	previewCacheIndexName    = "index.json"
	previewCacheIndexVersion = 2
	maxWorkspacePreviewCache = 64
)

type previewCacheIndex struct {
	Version int                          `json:"version"`
	Entries map[string]previewCacheEntry `json:"entries"`
}

type previewCacheEntry struct {
	TaskID          string `json:"task_id,omitempty"`
	File            string `json:"file"`
	SourcePath      string `json:"source_path"`
	SourceModTimeNS int64  `json:"source_mod_time_ns"`
	SourceSize      int64  `json:"source_size"`
	PNGSize         int64  `json:"png_size"`
	Width           int    `json:"width,omitempty"`
	Height          int    `json:"height,omitempty"`
	CreatedAt       int64  `json:"created_at"`
}

var previewCacheMu sync.Mutex

func previewCacheDir(workspace string) string {
	return filepath.Join(filepath.Clean(strings.TrimSpace(workspace)), previewCacheDirName)
}

func previewCacheFileKey(workspace, resolvedPath string) string {
	absPath := filepath.Clean(resolvedPath)
	ws := strings.TrimSpace(workspace)
	if ws != "" {
		if absWS, err := filepath.Abs(filepath.Clean(ws)); err == nil {
			if resolvedWS, err := filepath.EvalSymlinks(absWS); err == nil {
				absWS = resolvedWS
			}
			if rel, err := filepath.Rel(absWS, absPath); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				key := filepath.ToSlash(rel)
				if runtime.GOOS == "windows" {
					key = strings.ToLower(key)
				}
				return key
			}
		}
	}
	key := filepath.ToSlash(absPath)
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	return key
}

func previewCacheKey(workspace, taskID, resolvedPath string) string {
	fileKey := previewCacheFileKey(workspace, resolvedPath)
	tid := strings.TrimSpace(taskID)
	if tid == "" {
		return fileKey
	}
	return tid + "|" + fileKey
}

func isFileReferencedByOtherEntry(entries map[string]previewCacheEntry, excludeKey, fileName string) bool {
	for k, v := range entries {
		if k != excludeKey && v.File == fileName {
			return true
		}
	}
	return false
}

func previewCacheFileName(key string, modTimeNS, size int64) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%d", key, modTimeNS, size)))
	return hex.EncodeToString(sum[:8]) + ".png"
}

func loadPreviewCacheIndex(indexPath string) *previewCacheIndex {
	data, err := os.ReadFile(indexPath)
	if err != nil {
		return &previewCacheIndex{
			Version: previewCacheIndexVersion,
			Entries: make(map[string]previewCacheEntry),
		}
	}
	var idx previewCacheIndex
	if err := json.Unmarshal(data, &idx); err != nil {
		slog.Warn("preview cache index corrupted; rebuilding", "path", indexPath, "error", err)
		return &previewCacheIndex{
			Version: previewCacheIndexVersion,
			Entries: make(map[string]previewCacheEntry),
		}
	}
	if idx.Entries == nil {
		idx.Entries = make(map[string]previewCacheEntry)
	}
	if idx.Version == 0 {
		idx.Version = previewCacheIndexVersion
	}
	return &idx
}

func writeFileAtomic(targetPath string, data []byte) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func isValidCacheFileName(name string) bool {
	if name == "" || strings.ContainsAny(name, `/\`) {
		return false
	}
	return filepath.Base(name) == name && strings.HasSuffix(strings.ToLower(name), ".png")
}

func loadWorkspacePreviewCache(workspace, taskID, resolvedPath string, info os.FileInfo, isTerminal bool) ([]byte, previewCacheEntry, bool) {
	if strings.TrimSpace(workspace) == "" || info == nil {
		return nil, previewCacheEntry{}, false
	}
	previewCacheMu.Lock()
	defer previewCacheMu.Unlock()

	cacheDir := previewCacheDir(workspace)
	indexPath := filepath.Join(cacheDir, previewCacheIndexName)
	idx := loadPreviewCacheIndex(indexPath)
	key := previewCacheKey(workspace, taskID, resolvedPath)
	entry, ok := idx.Entries[key]
	if !ok {
		return nil, previewCacheEntry{}, false
	}
	// Terminal tasks keep their own pinned preview snapshot even if a later
	// conversation turn modified the same file in the workspace.
	if !isTerminal && (entry.SourceModTimeNS != info.ModTime().UnixNano() || entry.SourceSize != info.Size()) {
		return nil, previewCacheEntry{}, false
	}
	if !isValidCacheFileName(entry.File) {
		return nil, previewCacheEntry{}, false
	}
	pngPath := filepath.Join(cacheDir, entry.File)
	pngBytes, err := os.ReadFile(pngPath)
	if err != nil || len(pngBytes) == 0 {
		return nil, previewCacheEntry{}, false
	}
	return pngBytes, entry, true
}

func saveWorkspacePreviewCache(workspace, taskID, resolvedPath string, info os.FileInfo, pngBytes []byte, width, height int) {
	if strings.TrimSpace(workspace) == "" || info == nil || len(pngBytes) == 0 {
		return
	}
	previewCacheMu.Lock()
	defer previewCacheMu.Unlock()

	cacheDir := previewCacheDir(workspace)
	indexPath := filepath.Join(cacheDir, previewCacheIndexName)
	idx := loadPreviewCacheIndex(indexPath)
	key := previewCacheKey(workspace, taskID, resolvedPath)
	modTimeNS := info.ModTime().UnixNano()
	fileName := previewCacheFileName(key, modTimeNS, info.Size())

	// Persist PNG first so the index never references a missing file.
	pngPath := filepath.Join(cacheDir, fileName)
	if err := writeFileAtomic(pngPath, pngBytes); err != nil {
		slog.Warn("write preview cache png failed", "path", pngPath, "error", err)
		return
	}

	if old, existed := idx.Entries[key]; existed && old.File != fileName && isValidCacheFileName(old.File) {
		if !isFileReferencedByOtherEntry(idx.Entries, key, old.File) {
			_ = os.Remove(filepath.Join(cacheDir, old.File))
		}
	}

	idx.Version = previewCacheIndexVersion
	idx.Entries[key] = previewCacheEntry{
		TaskID:          strings.TrimSpace(taskID),
		File:            fileName,
		SourcePath:      resolvedPath,
		SourceModTimeNS: modTimeNS,
		SourceSize:      info.Size(),
		PNGSize:         int64(len(pngBytes)),
		Width:           width,
		Height:          height,
		CreatedAt:       time.Now().UnixMilli(),
	}

	// Evict oldest entries when exceeding maxWorkspacePreviewCache.
	if len(idx.Entries) > maxWorkspacePreviewCache {
		type kv struct {
			key       string
			createdAt int64
			file      string
		}
		items := make([]kv, 0, len(idx.Entries))
		for k, v := range idx.Entries {
			items = append(items, kv{key: k, createdAt: v.CreatedAt, file: v.File})
		}
		sort.Slice(items, func(i, j int) bool {
			return items[i].createdAt < items[j].createdAt
		})
		toRemove := len(items) - maxWorkspacePreviewCache
		for i := 0; i < toRemove; i++ {
			evicted := items[i]
			delete(idx.Entries, evicted.key)
			if isValidCacheFileName(evicted.file) && !isFileReferencedByOtherEntry(idx.Entries, "", evicted.file) {
				_ = os.Remove(filepath.Join(cacheDir, evicted.file))
			}
		}
	}

	encoded, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		slog.Warn("marshal preview cache index failed", "path", indexPath, "error", err)
		return
	}
	if err := writeFileAtomic(indexPath, encoded); err != nil {
		slog.Warn("write preview cache index failed", "path", indexPath, "error", err)
	}
}
