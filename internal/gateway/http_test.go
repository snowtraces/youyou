package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/snowtraces/youyou/internal/app"
	"github.com/snowtraces/youyou/internal/credential"
	"github.com/snowtraces/youyou/pkg/types"
)

const testToken = "0123456789abcdef0123456789abcdef"

func gatewayServer(t *testing.T) (*httptest.Server, *app.Core, string) {
	t.Helper()
	root := t.TempDir()
	workspaceRoot := filepath.Join(root, "workspaces")
	core, err := app.New(app.Config{
		DataDir: filepath.Join(root, "data"), WorkspaceRoot: workspaceRoot,
		Credentials: credential.NewMemoryStore(), Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := core.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	handler, err := New(core, testToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(func() {
		server.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = core.Stop(ctx)
	})
	return server, core, core.Cfg.WorkspaceRoot
}

func gatewayConversation(t *testing.T, server *httptest.Server) (string, string) {
	t.Helper()
	status, body := request(t, http.MethodPost, server.URL+"/api/conversations", testToken, map[string]any{"title": "网关会话"})
	if status != http.StatusCreated || body["ok"] != true {
		t.Fatalf("create conversation = %d %+v", status, body)
	}
	data := body["data"].(map[string]any)
	return data["id"].(string), data["workspace"].(string)
}

func request(t *testing.T, method, url, token string, body any) (int, map[string]any) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var decoded map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&decoded)
	return resp.StatusCode, decoded
}

func TestGatewayRequiresBearerToken(t *testing.T) {
	server, _, _ := gatewayServer(t)
	status, body := request(t, http.MethodGet, server.URL+"/api/health", "", nil)
	if status != http.StatusUnauthorized || body["ok"] != false {
		t.Fatalf("unauthorized response = %d %+v", status, body)
	}
	status, body = request(t, http.MethodGet, server.URL+"/api/health", testToken, nil)
	if status != http.StatusOK || body["ok"] != true {
		t.Fatalf("authorized health = %d %+v", status, body)
	}
}

func TestGatewayMessageMemoryAndTaskFlow(t *testing.T) {
	server, _, workspaceRoot := gatewayServer(t)
	conversationID, workspacePath := gatewayConversation(t, server)
	if workspacePath != filepath.Join(workspaceRoot, conversationID) {
		t.Fatalf("workspace = %q, want default under %q", workspacePath, workspaceRoot)
	}
	if err := os.WriteFile(filepath.Join(workspacePath, "api-note.txt"), []byte("gateway file content"), 0o600); err != nil {
		t.Fatal(err)
	}
	status, body := request(t, http.MethodPost, server.URL+"/api/messages", testToken, types.MessageInput{ConversationID: conversationID, Content: "读取文件 api-note.txt"})
	if status != http.StatusAccepted || body["ok"] != true {
		t.Fatalf("send message = %d %+v", status, body)
	}
	data := body["data"].(map[string]any)
	taskObj := data["task"].(map[string]any)
	taskID := taskObj["id"].(string)
	deadline := time.Now().Add(4 * time.Second)
	var statusValue string
	for time.Now().Before(deadline) {
		code, detail := request(t, http.MethodGet, server.URL+"/api/tasks/"+taskID, testToken, nil)
		if code != http.StatusOK {
			t.Fatalf("get task = %d %+v", code, detail)
		}
		taskMap := detail["data"].(map[string]any)["task"].(map[string]any)
		statusValue = taskMap["status"].(string)
		if statusValue == string(types.TaskCompleted) || statusValue == string(types.TaskFailed) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if statusValue != string(types.TaskCompleted) {
		t.Fatalf("task final status = %s", statusValue)
	}
	status, body = request(t, http.MethodPost, server.URL+"/api/messages", testToken, types.MessageInput{Content: "记住：网关记忆测试内容"})
	if status != http.StatusAccepted {
		t.Fatalf("remember message = %d %+v", status, body)
	}
	// Poll the task and memories; this also exercises task completion through the
	// same Agent Runtime used by the desktop.
	deadline = time.Now().Add(4 * time.Second)
	found := false
	for time.Now().Before(deadline) {
		_, memBody := request(t, http.MethodGet, server.URL+"/api/memories?query=网关记忆", testToken, nil)
		list, _ := memBody["data"].([]any)
		if len(list) > 0 && strings.Contains(memBodyJSON(list[0]), "网关记忆测试内容") {
			found = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !found {
		t.Fatal("memory created via gateway not searchable")
	}
	// Task listing filters.
	code, tasksBody := request(t, http.MethodGet, server.URL+"/api/tasks?status=COMPLETED&limit=20", testToken, nil)
	if code != http.StatusOK || len(tasksBody["data"].([]any)) < 1 {
		t.Fatalf("list completed tasks = %d %+v", code, tasksBody)
	}
}

func memBodyJSON(value any) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}

func TestGatewayWebSocketStreamsTaskEvents(t *testing.T) {
	server, _, _ := gatewayServer(t)
	conversationID, workspacePath := gatewayConversation(t, server)
	if err := os.WriteFile(filepath.Join(workspacePath, "ws-note.txt"), []byte("ws file"), 0o600); err != nil {
		t.Fatal(err)
	}
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/ws?token=" + testToken
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	// Trigger a task after the subscription is established.
	status, body := request(t, http.MethodPost, server.URL+"/api/messages", testToken, types.MessageInput{ConversationID: conversationID, Content: "读取文件 ws-note.txt"})
	if status != http.StatusAccepted {
		t.Fatalf("send message = %d %+v", status, body)
	}
	sawCreated, sawCompleted := false, false
	for !sawCompleted {
		_, raw, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("websocket read: %v (created=%v completed=%v)", err, sawCreated, sawCompleted)
		}
		var ev struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(raw, &ev); err != nil {
			t.Fatalf("bad event frame: %v", err)
		}
		if ev.Type == "task.created" {
			sawCreated = true
		}
		if ev.Type == "task.completed" {
			sawCompleted = true
		}
	}
	if !sawCreated {
		t.Fatal("task.created event missing from websocket stream")
	}
}

func TestGatewayConversationWorkspaceRoutes(t *testing.T) {
	server, _, workspaceRoot := gatewayServer(t)
	conversationID, defaultWorkspace := gatewayConversation(t, server)
	selectedRaw := t.TempDir()
	selected, err := filepath.EvalSymlinks(selectedRaw)
	if err != nil {
		t.Fatal(err)
	}
	selected = filepath.Clean(selected)
	status, body := request(t, http.MethodPut, server.URL+"/api/conversations/"+conversationID+"/workspace", testToken, map[string]any{"workspace": selected})
	if status != http.StatusOK || body["ok"] != true {
		t.Fatalf("set workspace = %d %+v", status, body)
	}
	updated := body["data"].(map[string]any)
	if updated["workspace"] != selected || updated["workspace_is_default"] != false {
		t.Fatalf("updated conversation = %+v", updated)
	}
	status, body = request(t, http.MethodGet, server.URL+"/api/conversations/"+conversationID, testToken, nil)
	if status != http.StatusOK || body["data"].(map[string]any)["workspace"] != selected {
		t.Fatalf("get conversation = %d %+v", status, body)
	}
	status, body = request(t, http.MethodDelete, server.URL+"/api/conversations/"+conversationID+"/workspace", testToken, nil)
	if status != http.StatusOK || body["ok"] != true {
		t.Fatalf("reset workspace = %d %+v", status, body)
	}
	reset := body["data"].(map[string]any)
	if reset["workspace"] != defaultWorkspace || reset["workspace_is_default"] != true {
		t.Fatalf("reset conversation = %+v (root=%s)", reset, workspaceRoot)
	}
}
