package filesystem

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/snowtraces/youyou/internal/security"
	"github.com/snowtraces/youyou/pkg/types"
)

func setup(t *testing.T) (map[string]*Adapter, string, *security.Service) {
	t.Helper()
	root := t.TempDir()
	sec, err := security.NewService(security.Policy{Workspace: root})
	if err != nil {
		t.Fatal(err)
	}
	adapters := map[string]*Adapter{}
	for _, adapter := range NewAll(sec) {
		adapters[adapter.Name()] = adapter
	}
	return adapters, root, sec
}

func call(t *testing.T, adapter *Adapter, input any) *types.ToolResult {
	t.Helper()
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	res, err := adapter.Execute(context.Background(), raw)
	if err != nil {
		t.Fatalf("%s returned Go error: %v", adapter.Name(), err)
	}
	return res
}

func TestWriteReadListSearchDelete(t *testing.T) {
	adapters, root, _ := setup(t)
	file := filepath.Join(root, "docs", "note.txt")
	written := call(t, adapters["filesystem.write"], map[string]any{"path": file, "content": "Alpha\nhello YOUYOU\n中文内容\n"})
	if !written.Success {
		t.Fatalf("write failed: %+v", written)
	}
	read := call(t, adapters["filesystem.read"], map[string]any{"path": file})
	if !read.Success || read.Output != "Alpha\nhello YOUYOU\n中文内容\n" {
		t.Fatalf("read mismatch: %+v", read)
	}
	limited := call(t, adapters["filesystem.read"], map[string]any{"path": file, "max_bytes": 5})
	if !limited.Success || limited.Data["truncated"] != true || !strings.Contains(limited.Output, "截断") {
		t.Fatalf("expected truncated read: %+v", limited)
	}
	listed := call(t, adapters["filesystem.list"], map[string]any{"path": root, "recursive": true})
	if !listed.Success || !strings.Contains(listed.Output, "docs/note.txt") && !strings.Contains(listed.Output, `docs\note.txt`) {
		t.Fatalf("list output unexpected: %+v", listed)
	}
	searched := call(t, adapters["filesystem.search"], map[string]any{"path": root, "query": "YOUYOU"})
	if !searched.Success || len(searched.Data["matches"].([]searchMatch)) != 1 {
		t.Fatalf("search mismatch: %+v", searched)
	}
	if !strings.Contains(searched.Output, "hello YOUYOU") {
		t.Fatalf("search output unexpected: %q", searched.Output)
	}
	chinese := call(t, adapters["filesystem.search"], map[string]any{"path": root, "query": "中文"})
	if !chinese.Success || !strings.Contains(chinese.Output, "中文内容") {
		t.Fatalf("unicode search failed: %+v", chinese)
	}
	stat := call(t, adapters["filesystem.stat"], map[string]any{"path": file})
	if !stat.Success || stat.Data["type"] != "file" {
		t.Fatalf("stat failed: %+v", stat)
	}
	deleted := call(t, adapters["filesystem.delete"], map[string]any{"path": file})
	if !deleted.Success {
		t.Fatalf("delete failed: %+v", deleted)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("file should be deleted, stat error=%v", err)
	}
}

func TestScopeAndProtectedRootsAreEnforced(t *testing.T) {
	adapters, root, _ := setup(t)
	outside := filepath.Join(filepath.Dir(root), "outside-target.txt")
	if res := call(t, adapters["filesystem.write"], map[string]any{"path": outside, "content": "no"}); res.Success {
		t.Fatalf("outside write should be denied: %+v", res)
	}
	traversal := filepath.Join(root, "..", "outside-target.txt")
	if res := call(t, adapters["filesystem.read"], map[string]any{"path": traversal}); res.Success {
		t.Fatalf("traversal read should be denied: %+v", res)
	}
	if res := call(t, adapters["filesystem.delete"], map[string]any{"path": root, "recursive": true}); res.Success {
		t.Fatalf("deleting workspace root must be denied: %+v", res)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("root must still exist: %v", err)
	}
}

func TestSearchDoesNotReportEmptyScopeAsNoMatch(t *testing.T) {
	adapters, root, _ := setup(t)
	empty := filepath.Join(root, "raw", "gongbao")
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	noFiles := call(t, adapters["filesystem.search"], map[string]any{"path": empty, "query": "年末全国人口"})
	if noFiles.Success || !strings.Contains(noFiles.Error, "未扫描任何文件") {
		t.Fatalf("empty directory must not be reported as a successful no-match search: %+v", noFiles)
	}
	if noFiles.Data["files_scanned"] != 0 {
		t.Fatalf("expected files_scanned=0: %+v", noFiles.Data)
	}

	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("只有普通文本\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	noMatch := call(t, adapters["filesystem.search"], map[string]any{"path": root, "query": "不存在的关键词"})
	if !noMatch.Success || !strings.Contains(noMatch.Output, "已扫描 1 个文件") || !strings.Contains(noMatch.Output, "未找到匹配项") {
		t.Fatalf("a real no-match scan should say how many files were inspected: %+v", noMatch)
	}
}

func TestBinaryReadIsRejected(t *testing.T) {
	adapters, root, _ := setup(t)
	file := filepath.Join(root, "binary.dat")
	if err := os.WriteFile(file, []byte{0x00, 0x01, 0xff, 0x10}, 0o600); err != nil {
		t.Fatal(err)
	}
	if res := call(t, adapters["filesystem.read"], map[string]any{"path": file}); res.Success || !strings.Contains(res.Error, "二进制") {
		t.Fatalf("binary read should fail cleanly: %+v", res)
	}
}

func TestSymlinkEscapeIsRejected(t *testing.T) {
	adapters, root, _ := setup(t)
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link.txt")
	if err := os.Symlink(secret, link); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	if res := call(t, adapters["filesystem.read"], map[string]any{"path": link}); res.Success {
		t.Fatalf("symlink escape should be rejected: %+v", res)
	}
}

func TestPowerShellScriptWriteIncludesUTF8BOM(t *testing.T) {
	adapters, root, _ := setup(t)
	file := filepath.Join(root, "scripts", "briefing.ps1")
	content := "Write-Output '中文脚本内容'\n"
	res := call(t, adapters["filesystem.write"], map[string]any{"path": file, "content": content})
	if !res.Success {
		t.Fatalf("write ps1 failed: %+v", res)
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) < 3 || raw[0] != 0xEF || raw[1] != 0xBB || raw[2] != 0xBF {
		t.Fatalf("ps1 missing UTF-8 BOM: % X", raw[:min(len(raw), 6)])
	}
	if !strings.Contains(string(raw), "中文脚本内容") {
		t.Fatalf("ps1 content not written correctly: %q", string(raw))
	}
	// Rewriting must not accumulate BOM bytes.
	res = call(t, adapters["filesystem.write"], map[string]any{"path": file, "content": content})
	if !res.Success {
		t.Fatalf("rewrite ps1 failed: %+v", res)
	}
	raw, _ = os.ReadFile(file)
	if strings.HasPrefix(string(raw[3:]), "\uFEFF") {
		t.Fatal("ps1 received a duplicate BOM")
	}
}
