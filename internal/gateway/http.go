// Package gateway provides the authenticated HTTP + WebSocket API used by the
// standalone YOUYOU Agent runtime and by future remote clients. The desktop
// window talks to Go through Wails bindings; this gateway deliberately reuses
// the same API Service.
package gateway

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/snowtraces/youyou/internal/api"
	"github.com/snowtraces/youyou/internal/app"
	"github.com/snowtraces/youyou/internal/storage"
	"github.com/snowtraces/youyou/pkg/types"
)

const maxRequestBody = 64 << 20

type Handler struct {
	core   *app.Core
	svc    *api.Service
	token  string
	logger *slog.Logger
	mux    *http.ServeMux
}

func New(core *app.Core, token string, logger *slog.Logger) (*Handler, error) {
	if core == nil {
		return nil, errors.New("gateway core is required")
	}
	if len(token) < 16 {
		return nil, errors.New("gateway token must be at least 16 characters")
	}
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	h := &Handler{core: core, svc: api.NewService(core), token: token, logger: logger, mux: http.NewServeMux()}
	h.routes()
	return h, nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !h.authorized(r) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	h.mux.ServeHTTP(w, r)
}

func (h *Handler) authorized(r *http.Request) bool {
	token := ""
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		token = strings.TrimSpace(auth[len("Bearer "):])
	}
	if token == "" {
		token = strings.TrimSpace(r.Header.Get("X-Youyou-Token"))
	}
	if token == "" && r.URL.Path == "/api/ws" {
		token = r.URL.Query().Get("token")
	}
	if len(token) != len(h.token) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(token), []byte(h.token)) == 1
}

func (h *Handler) routes() {
	h.mux.HandleFunc("GET /api/health", h.handleHealth)
	h.mux.HandleFunc("GET /api/dashboard", h.handleDashboard)
	h.mux.HandleFunc("GET /api/conversations", h.handleListConversations)
	h.mux.HandleFunc("POST /api/conversations", h.handleCreateConversation)
	h.mux.HandleFunc("GET /api/conversations/{id}", h.handleGetConversation)
	h.mux.HandleFunc("DELETE /api/conversations/{id}", h.handleDeleteConversation)
	h.mux.HandleFunc("PUT /api/conversations/{id}/workspace", h.handleSetConversationWorkspace)
	h.mux.HandleFunc("DELETE /api/conversations/{id}/workspace", h.handleResetConversationWorkspace)
	h.mux.HandleFunc("GET /api/conversations/{id}/messages", h.handleListMessages)
	h.mux.HandleFunc("POST /api/messages", h.handleSendMessage)
	h.mux.HandleFunc("GET /api/tasks", h.handleListTasks)
	h.mux.HandleFunc("POST /api/tasks", h.handleCreateTask)
	h.mux.HandleFunc("GET /api/tasks/{id}", h.handleGetTask)
	h.mux.HandleFunc("POST /api/tasks/{id}/cancel", h.handleCancelTask)
	h.mux.HandleFunc("POST /api/tasks/{id}/pause", h.handlePauseTask)
	h.mux.HandleFunc("POST /api/tasks/{id}/resume", h.handleResumeTask)
	h.mux.HandleFunc("GET /api/approvals", h.handleListApprovals)
	h.mux.HandleFunc("POST /api/approvals/{id}/decision", h.handleDecideApproval)
	h.mux.HandleFunc("GET /api/memories", h.handleListMemories)
	h.mux.HandleFunc("POST /api/memories", h.handleCreateMemory)
	h.mux.HandleFunc("PUT /api/memories", h.handleUpdateMemory)
	h.mux.HandleFunc("DELETE /api/memories/{id}", h.handleDeleteMemory)
	h.mux.HandleFunc("GET /api/schedules", h.handleListSchedules)
	h.mux.HandleFunc("POST /api/schedules", h.handleSaveSchedule)
	h.mux.HandleFunc("DELETE /api/schedules/{id}", h.handleDeleteSchedule)
	h.mux.HandleFunc("POST /api/schedules/{id}/enabled", h.handleEnableSchedule)
	h.mux.HandleFunc("GET /api/schedules/{id}/runs", h.handleScheduleRuns)
	h.mux.HandleFunc("POST /api/schedules/{id}/run", h.handleRunScheduleNow)
	h.mux.HandleFunc("GET /api/tools", h.handleListTools)
	h.mux.HandleFunc("POST /api/tools/{name}/enabled", h.handleEnableTool)
	h.mux.HandleFunc("GET /api/models", h.handleListModels)
	h.mux.HandleFunc("POST /api/models", h.handleSaveModel)
	h.mux.HandleFunc("DELETE /api/models/{id}", h.handleDeleteModel)
	h.mux.HandleFunc("POST /api/models/{id}/default", h.handleDefaultModel)
	h.mux.HandleFunc("POST /api/models/{id}/test", h.handleTestModel)
	h.mux.HandleFunc("GET /api/settings", h.handleGetSettings)
	h.mux.HandleFunc("PUT /api/settings", h.handleSaveSettings)
	h.mux.HandleFunc("GET /api/notifications", h.handleListNotifications)
	h.mux.HandleFunc("POST /api/notifications/{id}/read", h.handleReadNotification)
	h.mux.HandleFunc("GET /api/devices", h.handleListDevices)
	h.mux.HandleFunc("GET /api/voice/status", h.handleVoiceStatus)
	h.mux.HandleFunc("POST /api/voice/prepare", h.handlePrepareVoice)
	h.mux.HandleFunc("POST /api/voice/transcribe", h.handleTranscribe)
	h.mux.HandleFunc("GET /api/ws", h.handleWebSocket)
}

type envelope struct {
	OK    bool   `json:"ok"`
	Data  any    `json:"data,omitempty"`
	Error string `json:"error,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeData(w http.ResponseWriter, data any) {
	writeJSON(w, http.StatusOK, envelope{OK: true, Data: data})
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, envelope{OK: false, Error: message})
}

func (h *Handler) fail(w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	if errors.Is(err, storage.ErrNotFound) {
		status = http.StatusNotFound
	} else if errors.Is(err, storage.ErrConflict) {
		status = http.StatusConflict
	}
	writeError(w, status, err.Error())
}

func decodeJSON(w http.ResponseWriter, r *http.Request, target any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(target); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request: "+err.Error())
		return false
	}
	return true
}

func intQuery(r *http.Request, name string, fallback int) int {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return value
}

func (h *Handler) handleHealth(w http.ResponseWriter, _ *http.Request) {
	health := h.core.Health()
	writeData(w, health)
}

func (h *Handler) handleDashboard(w http.ResponseWriter, _ *http.Request) {
	data, err := h.svc.Dashboard()
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handleListConversations(w http.ResponseWriter, r *http.Request) {
	data, err := h.svc.ListConversations(intQuery(r, "limit", 100))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handleCreateConversation(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Title string `json:"title"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	data, err := h.svc.CreateConversation(body.Title)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, envelope{OK: true, Data: data})
}

func (h *Handler) handleGetConversation(w http.ResponseWriter, r *http.Request) {
	data, err := h.svc.GetConversation(r.PathValue("id"))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handleSetConversationWorkspace(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Workspace string `json:"workspace"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	data, err := h.svc.SetConversationWorkspace(r.PathValue("id"), body.Workspace)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handleResetConversationWorkspace(w http.ResponseWriter, r *http.Request) {
	data, err := h.svc.ResetConversationWorkspace(r.PathValue("id"))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handleDeleteConversation(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.DeleteConversation(r.PathValue("id")); err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, map[string]any{"deleted": true})
}

func (h *Handler) handleListMessages(w http.ResponseWriter, r *http.Request) {
	data, err := h.svc.ListMessages(r.PathValue("id"), intQuery(r, "limit", 500))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handleSendMessage(w http.ResponseWriter, r *http.Request) {
	var input types.MessageInput
	if !decodeJSON(w, r, &input) {
		return
	}
	data, err := h.svc.SendMessage(input)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, envelope{OK: true, Data: data})
}

func (h *Handler) handleListTasks(w http.ResponseWriter, r *http.Request) {
	data, err := h.svc.ListTasks(intQuery(r, "limit", 100), r.URL.Query().Get("status"), r.URL.Query().Get("conversation_id"))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handleCreateTask(w http.ResponseWriter, r *http.Request) {
	var input types.TaskCreateInput
	if !decodeJSON(w, r, &input) {
		return
	}
	data, err := h.svc.CreateTask(input)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, envelope{OK: true, Data: data})
}

func (h *Handler) handleGetTask(w http.ResponseWriter, r *http.Request) {
	data, err := h.svc.GetTaskDetail(r.PathValue("id"))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handleCancelTask(w http.ResponseWriter, r *http.Request) {
	data, err := h.svc.CancelTask(r.PathValue("id"))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handlePauseTask(w http.ResponseWriter, r *http.Request) {
	data, err := h.svc.PauseTask(r.PathValue("id"))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handleResumeTask(w http.ResponseWriter, r *http.Request) {
	data, err := h.svc.ResumeTask(r.PathValue("id"))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handleListApprovals(w http.ResponseWriter, r *http.Request) {
	data, err := h.svc.ListApprovals(r.URL.Query().Get("status"), intQuery(r, "limit", 100))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handleDecideApproval(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Approved bool   `json:"approved"`
		Reason   string `json:"reason"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	data, err := h.svc.DecideApproval(types.ApprovalDecision{ApprovalID: r.PathValue("id"), Approved: body.Approved, Reason: body.Reason})
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handleListMemories(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filter := types.MemoryFilter{
		Query: q.Get("query"), MemoryType: types.MemoryType(q.Get("memory_type")),
		ScopeID: q.Get("scope_id"), Status: q.Get("status"), Limit: intQuery(r, "limit", 50),
	}
	data, err := h.svc.ListMemories(filter)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handleCreateMemory(w http.ResponseWriter, r *http.Request) {
	var input types.MemoryInput
	if !decodeJSON(w, r, &input) {
		return
	}
	data, err := h.svc.CreateMemory(input)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, envelope{OK: true, Data: data})
}

func (h *Handler) handleUpdateMemory(w http.ResponseWriter, r *http.Request) {
	var input types.MemoryInput
	if !decodeJSON(w, r, &input) {
		return
	}
	data, err := h.svc.UpdateMemory(input)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handleDeleteMemory(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.DeleteMemory(r.PathValue("id")); err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, map[string]any{"deleted": true})
}

func (h *Handler) handleListSchedules(w http.ResponseWriter, _ *http.Request) {
	data, err := h.svc.ListSchedules()
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handleSaveSchedule(w http.ResponseWriter, r *http.Request) {
	var input types.ScheduleInput
	if !decodeJSON(w, r, &input) {
		return
	}
	data, err := h.svc.SaveSchedule(input)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handleDeleteSchedule(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.DeleteSchedule(r.PathValue("id")); err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, map[string]any{"deleted": true})
}

func (h *Handler) handleEnableSchedule(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	data, err := h.svc.SetScheduleEnabled(r.PathValue("id"), body.Enabled)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handleScheduleRuns(w http.ResponseWriter, r *http.Request) {
	data, err := h.svc.ListScheduleRuns(r.PathValue("id"), intQuery(r, "limit", 50))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handleRunScheduleNow(w http.ResponseWriter, r *http.Request) {
	data, err := h.svc.RunScheduleNow(r.PathValue("id"))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handleListTools(w http.ResponseWriter, _ *http.Request) {
	data, err := h.svc.ListTools()
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handleEnableTool(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	data, err := h.svc.SetToolEnabled(r.PathValue("name"), body.Enabled)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handleListModels(w http.ResponseWriter, _ *http.Request) {
	data, err := h.svc.ListModels()
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handleSaveModel(w http.ResponseWriter, r *http.Request) {
	var input types.ModelConfigInput
	if !decodeJSON(w, r, &input) {
		return
	}
	data, err := h.svc.SaveModel(input)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handleDeleteModel(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.DeleteModel(r.PathValue("id")); err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, map[string]any{"deleted": true})
}

func (h *Handler) handleDefaultModel(w http.ResponseWriter, r *http.Request) {
	data, err := h.svc.SetDefaultModel(r.PathValue("id"))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handleTestModel(w http.ResponseWriter, r *http.Request) {
	data, err := h.svc.TestModel(r.PathValue("id"))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, map[string]any{"reply": data})
}

func (h *Handler) handleGetSettings(w http.ResponseWriter, _ *http.Request) {
	data, err := h.svc.GetSettings()
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handleSaveSettings(w http.ResponseWriter, r *http.Request) {
	var input types.AppSettings
	if !decodeJSON(w, r, &input) {
		return
	}
	data, err := h.svc.SaveSettings(input)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handleListNotifications(w http.ResponseWriter, r *http.Request) {
	data, err := h.svc.ListNotifications(intQuery(r, "limit", 50))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handleReadNotification(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.MarkNotificationRead(r.PathValue("id")); err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, map[string]any{"read": true})
}

func (h *Handler) handleListDevices(w http.ResponseWriter, _ *http.Request) {
	data, err := h.svc.ListDevices()
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handleVoiceStatus(w http.ResponseWriter, _ *http.Request) {
	data, err := h.svc.VoiceStatus()
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, data)
}

func (h *Handler) handlePrepareVoice(w http.ResponseWriter, _ *http.Request) {
	started, err := h.svc.PrepareVoice()
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, map[string]any{"started": started})
}

func (h *Handler) handleTranscribe(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AudioBase64 string `json:"audio_base64"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	text, err := h.svc.TranscribeAudio(body.AudioBase64)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeData(w, map[string]any{"text": text})
}

func (h *Handler) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		h.logger.Warn("websocket accept failed", "error", err)
		return
	}
	defer conn.CloseNow()
	ch, cancel := h.core.Bus.Subscribe(256)
	defer cancel()
	conn.SetReadLimit(1024)
	ctx := r.Context()
	// Drain client control frames in the background; we do not accept commands
	// over this event socket.
	go func() {
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				return
			}
		}
	}()
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ping.C:
			pingCtx, pingCancel := context.WithTimeout(ctx, 5*time.Second)
			err := conn.Ping(pingCtx)
			pingCancel()
			if err != nil {
				return
			}
		case ev, ok := <-ch:
			if !ok {
				return
			}
			payload, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			writeCtx, writeCancel := context.WithTimeout(ctx, 5*time.Second)
			err = conn.Write(writeCtx, websocket.MessageText, payload)
			writeCancel()
			if err != nil {
				return
			}
		}
	}
}
