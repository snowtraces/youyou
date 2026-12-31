package storage

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/snowtraces/youyou/migrations"
	"github.com/snowtraces/youyou/pkg/types"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestBackupCreatesConsistentSnapshotAndRejectsActiveDatabase(t *testing.T) {
	s := openTestStore(t)
	now := types.NowMS()
	if err := s.CreateTask(&types.Task{ID: "backup-task", Title: "backup", Status: types.TaskPending, Source: "test", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "snapshots", "backup.db")
	if err := s.Backup(dest); err != nil {
		t.Fatalf("Backup: %v", err)
	}
	restored, err := Open(dest)
	if err != nil {
		t.Fatalf("open backup: %v", err)
	}
	task, err := restored.GetTask("backup-task")
	if err != nil || task.Title != "backup" {
		t.Fatalf("backup missing task: %+v err=%v", task, err)
	}
	if err := restored.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Backup(s.Path()); err == nil {
		t.Fatal("backing up over the active database should fail")
	}
	if _, err := os.Stat(dest); err != nil {
		t.Fatalf("snapshot not written: %v", err)
	}
	// Creating a second snapshot over an existing destination must work.
	if err := s.Backup(dest); err != nil {
		t.Fatalf("overwrite backup: %v", err)
	}
}

func TestMigrationV13EnablesAutoApproveL2Once(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "upgrade.db")
	s, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	oldSettings := `{"allowed_directories":["D:\\project\\bin"],"auto_approve_l2":false,"theme":"dark"}`
	if _, err := s.DB().Exec(`INSERT INTO settings(key, value_json, updated_at) VALUES ('app_settings', ?, 1)`, oldSettings); err != nil {
		t.Fatal(err)
	}
	// Simulate an upgraded database that had only the V1.2 migration applied.
	if _, err := s.DB().Exec(`DELETE FROM schema_migrations WHERE version='0002_auto_approve_l2.sql'`); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	s, err = Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	var raw string
	if err := s.DB().QueryRow(`SELECT value_json FROM settings WHERE key='app_settings'`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(raw, `"auto_approve_l2":true`) {
		t.Fatalf("migration did not enable AutoApproveL2: %s", raw)
	}
	// Once the migration is recorded, a later explicit opt-out must persist.
	raw = strings.Replace(raw, `"auto_approve_l2":true`, `"auto_approve_l2":false`, 1)
	if _, err := s.DB().Exec(`UPDATE settings SET value_json=? WHERE key='app_settings'`, raw); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	var after string
	if err := s.DB().QueryRow(`SELECT value_json FROM settings WHERE key='app_settings'`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(after, `"auto_approve_l2":false`) {
		t.Fatalf("migration reran and overrode explicit opt-out: %s", after)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestOpenConfiguresSQLiteAndMigrates(t *testing.T) {
	s := openTestStore(t)
	var journal string
	if err := s.DB().QueryRow("PRAGMA journal_mode").Scan(&journal); err != nil {
		t.Fatal(err)
	}
	if journal != "wal" {
		t.Fatalf("journal_mode = %q, want wal", journal)
	}
	var foreignKeys int
	if err := s.DB().QueryRow("PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
		t.Fatal(err)
	}
	if foreignKeys != 1 {
		t.Fatalf("foreign_keys = %d, want 1", foreignKeys)
	}
	for _, table := range []string{"conversations", "messages", "tasks", "task_steps", "task_events", "task_checkpoints", "tool_executions", "approvals", "memories", "scheduled_jobs", "model_configs", "tool_configs", "agent_sessions", "devices"} {
		var name string
		if err := s.DB().QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&name); err != nil {
			t.Errorf("missing table %s: %v", table, err)
		}
	}
}

func TestWorkspaceBindingMigrationUpgradesLegacyRows(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"0001_init.sql", "0002_auto_approve_l2.sql"} {
		body, readErr := migrations.FS.ReadFile(name)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if _, execErr := db.Exec(string(body)); execErr != nil {
			t.Fatalf("apply legacy migration %s: %v", name, execErr)
		}
	}
	if _, err := db.Exec(`CREATE TABLE schema_migrations (version TEXT PRIMARY KEY, applied_at INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO schema_migrations(version, applied_at) VALUES ('0001_init.sql', 1), ('0002_auto_approve_l2.sql', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO conversations(id, title, pinned, created_at, updated_at) VALUES ('conv-legacy','旧会话',0,1,1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO tasks(id, conversation_id, title, description, status, source, task_type, created_at, updated_at)
		VALUES ('task-legacy','conv-legacy','旧任务','旧任务','COMPLETED','chat','chat',1,1)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	conversation, err := store.GetConversation("conv-legacy")
	if err != nil {
		t.Fatal(err)
	}
	if conversation.Workspace != "" || !conversation.WorkspaceIsDefault {
		t.Fatalf("legacy conversation workspace = %+v, want empty default to be hydrated", conversation)
	}
	if err := store.SetConversationWorkspace(conversation.ID, `D:\Projects\legacy`, true); err != nil {
		t.Fatal(err)
	}
	conversation, err = store.GetConversation(conversation.ID)
	if err != nil || conversation.Workspace != `D:\Projects\legacy` || conversation.WorkspaceIsDefault {
		t.Fatalf("updated legacy conversation = %+v err=%v", conversation, err)
	}
	task, err := store.GetTask("task-legacy")
	if err != nil || task.Workspace != "" {
		t.Fatalf("legacy task workspace = %+v err=%v", task, err)
	}
	if err := store.SetTaskWorkspace(task.ID, `D:\Projects\legacy`); err != nil {
		t.Fatal(err)
	}
	task, err = store.GetTask(task.ID)
	if err != nil || task.Workspace != `D:\Projects\legacy` {
		t.Fatalf("updated legacy task = %+v err=%v", task, err)
	}
}

func TestTaskEventsAreAppendOnly(t *testing.T) {
	s := openTestStore(t)
	now := types.NowMS()
	if err := s.CreateTask(&types.Task{ID: "task-1", Title: "test", Status: types.TaskPending, Source: "test", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendTaskEvent(&types.TaskEvent{ID: "evt-1", TaskID: "task-1", Type: "task.created", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB().Exec("UPDATE task_events SET event_type='tampered' WHERE id='evt-1'"); err == nil {
		t.Fatal("updating task_events unexpectedly succeeded")
	}
	if _, err := s.DB().Exec("DELETE FROM task_events WHERE id='evt-1'"); err == nil {
		t.Fatal("deleting task_events unexpectedly succeeded")
	}
}

func TestListRecentMessagesReturnsLatestInChronologicalOrder(t *testing.T) {
	s := openTestStore(t)
	now := types.NowMS()
	conv := &types.Conversation{ID: "conv-recent", Title: "recent", CreatedAt: now, UpdatedAt: now}
	if err := s.CreateConversation(conv); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 5; i++ {
		m := &types.Message{
			ID:             "m-" + string(rune('0'+i)),
			ConversationID: conv.ID,
			Role:           "user",
			Content:        "msg-" + string(rune('0'+i)),
			CreatedAt:      now + int64(i),
		}
		if err := s.CreateMessage(m); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.ListRecentMessages(conv.ID, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("len = %d, want 3", len(got))
	}
	want := []string{"msg-3", "msg-4", "msg-5"}
	for i, w := range want {
		if got[i].Content != w {
			t.Fatalf("got[%d].Content = %q, want %q", i, got[i].Content, w)
		}
	}
}
