package memory

import (
	"path/filepath"
	"strings"
	"testing"

	event "github.com/snowtraces/youyou/internal/bus"
	"github.com/snowtraces/youyou/internal/storage"
	"github.com/snowtraces/youyou/pkg/types"
)

func testService(t *testing.T) *Service {
	t.Helper()
	store, err := storage.Open(filepath.Join(t.TempDir(), "memory.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return NewService(store, event.NewBus())
}

func TestMemoryCRUDSearchAndSourceTracking(t *testing.T) {
	s := testService(t)
	created, err := s.Create(types.MemoryInput{
		MemoryType: types.MemoryUser, Title: "开发环境", Content: "我的主要开发环境是 Windows，后端主要使用 Java 和 Go。",
		SourceType: "conversation", SourceID: "conv-1", Importance: 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.SourceType != "conversation" || created.SourceID != "conv-1" || created.CreatedAt == 0 {
		t.Fatalf("source tracking missing: %+v", created)
	}
	results, err := s.Search(types.MemoryFilter{Query: "Java"})
	if err != nil || len(results) != 1 || results[0].ID != created.ID {
		t.Fatalf("english fts search: %+v err=%v", results, err)
	}
	results, err = s.Search(types.MemoryFilter{Query: "开发环境"})
	if err != nil || len(results) != 1 {
		t.Fatalf("chinese search: %+v err=%v", results, err)
	}
	updated, err := s.Update(types.MemoryInput{
		ID: created.ID, MemoryType: types.MemoryUser, Title: "开发环境", Content: "Windows + Java + Go + Rust",
		SourceType: "conversation", Importance: 4, Status: "active",
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Importance != 4 || updated.SourceID != "conv-1" || !strings.Contains(updated.Content, "Rust") {
		t.Fatalf("update lost fields: %+v", updated)
	}
	results, _ = s.Search(types.MemoryFilter{Query: "Rust"})
	if len(results) != 1 {
		t.Fatalf("fts did not reindex updated memory: %+v", results)
	}
	if err := s.Delete(created.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(created.ID); err == nil {
		t.Fatal("deleted memory still exists")
	}
}

func TestMemoryValidationAndExpiry(t *testing.T) {
	s := testService(t)
	if _, err := s.Create(types.MemoryInput{MemoryType: types.MemoryUser, Title: "x", Content: "y", SourceType: "manual"}); err != nil {
		t.Fatal(err)
	}
	badCases := []types.MemoryInput{
		{MemoryType: "bogus", Title: "x", Content: "y", SourceType: "manual"},
		{MemoryType: types.MemoryUser, Title: "", Content: "y", SourceType: "manual"},
		{MemoryType: types.MemoryUser, Title: "x", Content: "y", SourceType: ""},
		{MemoryType: types.MemoryUser, Title: "x", Content: "y", SourceType: "manual", Importance: 9},
	}
	for i, input := range badCases {
		if _, err := s.Create(input); err == nil {
			t.Errorf("bad case %d unexpectedly succeeded", i)
		}
	}
	expired, err := s.Create(types.MemoryInput{MemoryType: types.MemoryUser, Title: "过期", Content: "旧信息", SourceType: "manual", ValidUntil: types.NowMS() + 80})
	if err != nil {
		t.Fatal(err)
	}
	active, err := s.Create(types.MemoryInput{MemoryType: types.MemoryUser, Title: "长期", Content: "长期有效信息", SourceType: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	// Directly age the record to avoid sleeping tests.
	record, _ := s.Get(expired.ID)
	record.ValidUntil = types.NowMS() - 1
	if err := s.store.UpdateMemory(record); err != nil {
		t.Fatal(err)
	}
	results, _ := s.Search(types.MemoryFilter{Query: "信息", Status: "active"})
	if len(results) != 1 || results[0].ID != active.ID {
		t.Fatalf("expired memory should not be active: %+v", results)
	}
	all, _ := s.Search(types.MemoryFilter{Query: "信息", Status: "all"})
	if len(all) != 2 {
		t.Fatalf("all statuses should include expired: %+v", all)
	}
}

func TestBuildContextLimitsAndProjectScope(t *testing.T) {
	s := testService(t)
	mustCreate := func(input types.MemoryInput) {
		t.Helper()
		if _, err := s.Create(input); err != nil {
			t.Fatal(err)
		}
	}
	mustCreate(types.MemoryInput{MemoryType: types.MemoryUser, Title: "偏好", Content: "回答使用中文简洁说明", SourceType: "manual", Importance: 5})
	mustCreate(types.MemoryInput{MemoryType: types.MemoryProject, ScopeID: "proj-a", Title: "项目A约束", Content: "项目 A 使用 Go 和 SQLite", SourceType: "manual", Importance: 4})
	mustCreate(types.MemoryInput{MemoryType: types.MemoryProject, ScopeID: "proj-b", Title: "项目B约束", Content: "项目 B 是 Go 前端项目", SourceType: "manual", Importance: 4})
	for _, i := range []int{0, 1, 2} {
		mustCreate(types.MemoryInput{MemoryType: types.MemoryUser, Title: "Go 偏好", Content: "Go 工作流补充信息 " + string(rune('A'+i)), SourceType: "manual", Importance: 2})
	}
	ctx := s.BuildContext("Go", "proj-a", 2, 2000)
	if len(ctx) > 2 {
		t.Fatalf("max items exceeded: %+v", ctx)
	}
	for _, item := range ctx {
		if item.ScopeID == "proj-b" {
			t.Fatalf("other project's memory leaked: %+v", item)
		}
	}
	limited := s.BuildContext("Go", "proj-a", 10, 20)
	if len(limited) > 1 {
		t.Fatalf("char budget not enforced: %+v", limited)
	}
}
