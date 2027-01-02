// Package app is the composition root for the YOUYOU local runtime. It owns
// storage, tools, security, agent runtime, scheduler and notifications, and has
// no dependency on Wails so it can run inside a standalone agent process too.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/snowtraces/youyou/internal/agent/planner"
	agentruntime "github.com/snowtraces/youyou/internal/agent/runtime"
	event "github.com/snowtraces/youyou/internal/bus"
	"github.com/snowtraces/youyou/internal/credential"
	cuabackend "github.com/snowtraces/youyou/internal/cua/backend"
	"github.com/snowtraces/youyou/internal/cua/browser"
	"github.com/snowtraces/youyou/internal/cua/browserpolicy"
	"github.com/snowtraces/youyou/internal/cua/browsertools"
	"github.com/snowtraces/youyou/internal/cua/cdp"
	cuapolicy "github.com/snowtraces/youyou/internal/cua/policy"
	cuatools "github.com/snowtraces/youyou/internal/cua/tools"
	"github.com/snowtraces/youyou/internal/memory"
	"github.com/snowtraces/youyou/internal/modelconfig"
	"github.com/snowtraces/youyou/internal/notification"
	"github.com/snowtraces/youyou/internal/scheduler"
	"github.com/snowtraces/youyou/internal/security"
	"github.com/snowtraces/youyou/internal/settings"
	"github.com/snowtraces/youyou/internal/storage"
	"github.com/snowtraces/youyou/internal/task"
	"github.com/snowtraces/youyou/internal/tool"
	"github.com/snowtraces/youyou/internal/tool/external"
	"github.com/snowtraces/youyou/internal/tool/filesystem"
	"github.com/snowtraces/youyou/internal/tool/mcpclient"
	toolrecords "github.com/snowtraces/youyou/internal/tool/records"
	toolschedule "github.com/snowtraces/youyou/internal/tool/schedule"
	shelltool "github.com/snowtraces/youyou/internal/tool/shell"
	"github.com/snowtraces/youyou/internal/tool/websearch"
	"github.com/snowtraces/youyou/internal/voice"
	"github.com/snowtraces/youyou/internal/workspace"
	"github.com/snowtraces/youyou/pkg/events"
	"github.com/snowtraces/youyou/pkg/types"
)

// Version is the application version. Release builds may override it through
// -ldflags "-X github.com/snowtraces/youyou/internal/app.Version=0.2.0".
var Version = "0.2.0"

type Config struct {
	DataDir       string
	WorkspaceRoot string
	Logger        *slog.Logger
	Credentials   credential.Store
}

type Core struct {
	Cfg           Config
	Logger        *slog.Logger
	Store         *storage.Store
	Bus           *event.Bus
	Security      *security.Service
	Registry      *tool.Registry
	Settings      *settings.Service
	Memory        *memory.Service
	MemoryAuto    *memory.Consolidator
	Models        *modelconfig.Service
	Credentials   credential.Store
	Voice         *voice.Manager
	Planner       *planner.Planner
	Engine        *task.Engine
	Chat          *agentruntime.ChatService
	Scheduler     *scheduler.Service
	Notifications *notification.Service
	MCP           *mcpclient.Manager
	CUAGate       *cuapolicy.Gate
	CUABackend    cuabackend.Backend
	CUAShots      *cuatools.ScreenshotStore
	BrowserGate   *browserpolicy.Gate
	BrowserMgr    *browser.Manager

	webSearch      *websearch.Adapter
	webFetcher     *websearch.Fetcher
	mu             sync.Mutex
	started        bool
	closed         bool
	voicePreparing atomic.Bool
	voiceCancelMu  sync.Mutex
	voiceCancel    context.CancelFunc
	startedAt      int64
}

func DefaultDataDir() (string, error) {
	if custom := strings.TrimSpace(os.Getenv("YOUYOU_DATA_DIR")); custom != "" {
		abs, err := filepath.Abs(custom)
		if err != nil {
			return "", err
		}
		return abs, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "YOUYOU"), nil
}

func New(cfg Config) (*Core, error) {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	dataDir := strings.TrimSpace(cfg.DataDir)
	if dataDir == "" {
		dir, err := DefaultDataDir()
		if err != nil {
			return nil, fmt.Errorf("resolve data directory: %w", err)
		}
		dataDir = dir
	}
	absData, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(absData, 0o755); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	workspaces, err := workspace.New(strings.TrimSpace(cfg.WorkspaceRoot))
	if err != nil {
		return nil, fmt.Errorf("prepare workspace root: %w", err)
	}
	cfg.WorkspaceRoot = workspaces.Root()
	cfg.DataDir = absData
	cfg.Logger = logger
	if cfg.Credentials == nil {
		cfg.Credentials = credential.NewWindowsStore()
	}
	store, err := storage.Open(filepath.Join(absData, "youyou.db"))
	if err != nil {
		return nil, err
	}
	cleanup := func(cause error) (*Core, error) {
		_ = store.Close()
		return nil, cause
	}
	bus := event.NewBus()
	sec, err := security.NewService(security.Policy{Workspace: cfg.WorkspaceRoot})
	if err != nil {
		return cleanup(err)
	}
	settingsSvc := settings.NewService(store, sec, cfg.WorkspaceRoot)
	appSettings, err := settingsSvc.Get()
	if err != nil {
		return cleanup(fmt.Errorf("load settings: %w", err))
	}
	if err := sec.UpdatePolicy(security.Policy{
		Workspace:          cfg.WorkspaceRoot,
		AllowedDirectories: appSettings.AllowedDirectories,
		PermissionMode:     appSettings.PermissionMode,
		AutoApproveL2:      appSettings.AutoApproveL2,
	}); err != nil {
		return cleanup(fmt.Errorf("apply security policy: %w", err))
	}

	registry := tool.NewRegistry()
	register := func(tools ...tool.Tool) error {
		for _, candidate := range tools {
			if err := registry.Register(candidate); err != nil {
				return err
			}
		}
		return nil
	}
	if err := register(shelltool.NewPowerShell(sec), shelltool.NewShell(sec)); err != nil {
		return cleanup(err)
	}
	fsAdapters := filesystem.NewAll(sec)
	for _, adapter := range fsAdapters {
		if err := register(adapter); err != nil {
			return cleanup(err)
		}
	}
	webSearch := websearch.New()
	webFetcher := websearch.NewFetcher()
	webSearch.SetProxy(appSettings.HTTPProxy, appSettings.NoProxy)
	webFetcher.SetProxy(appSettings.HTTPProxy, appSettings.NoProxy)
	if err := register(webSearch, webFetcher); err != nil {
		return cleanup(err)
	}
	externalCfg := external.Config{}
	if err := register(external.NewCodex(sec, externalCfg), external.NewDSH(sec, externalCfg)); err != nil {
		return cleanup(err)
	}
	logCUAAudit := func(ev cuapolicy.AuditEvent) {
		logger.Info("cua.audit",
			"phase", ev.Phase,
			"task_id", ev.TaskID,
			"kind", ev.Kind,
			"process", ev.Target.ProcessName,
			"hwnd", ev.Target.HWND,
			"action", ev.Decision.Action,
			"rule", ev.Decision.Rule,
			"text_length", ev.TextLength,
			"redacted", ev.Decision.Redacted,
		)
	}
	cuaGate := cuapolicy.NewGate(cuapolicy.Hooks{
		OnSubmit:  logCUAAudit,
		OnPrepare: logCUAAudit,
	})
	cuaGate.SetMode(appSettings.CUAPermissionMode)
	settingsSvc.SetCUAModeHandler(func(mode types.CUAPermissionMode) {
		cuaGate.SetMode(mode)
	})
	cuaBackend := cuabackend.New(cuaGate)
	cuaShots := cuatools.NewScreenshotStore()
	cuaToolList := cuatools.NewAll(cuaBackend, cuaShots)
	for _, adapter := range cuaToolList {
		if err := register(adapter); err != nil {
			return cleanup(err)
		}
		// Safety default: Computer Use tools are registered but disabled until
		// explicitly enabled by the user in Settings / Tools.
		_ = registry.SetEnabled(adapter.Name(), false)
	}
	logBrowserAudit := func(ev browserpolicy.AuditEvent) {
		logger.Info("cua.browser.audit",
			"phase", ev.Phase,
			"task_id", ev.TaskID,
			"kind", ev.Kind,
			"endpoint", ev.Target.Endpoint,
			"is_loopback", ev.Target.IsLoopback,
			"target_kind", ev.Target.TargetKind,
			"action", ev.Decision.Action,
			"rule", ev.Decision.Rule,
			"risk", ev.Decision.Risk.String(),
			"text_summary", ev.TextSummary,
		)
	}
	browserGate := browserpolicy.NewGate(cuaGate, browserpolicy.Hooks{
		OnSubmit:  logBrowserAudit,
		OnPrepare: logBrowserAudit,
	})
	browserMgr := browser.NewManager(browserGate)
	for _, adapter := range browsertools.NewAll(browserMgr, cuaShots) {
		if err := register(adapter); err != nil {
			return cleanup(err)
		}
		// Safety default: browser/Electron/Node CDP tools are registered but
		// disabled until explicitly enabled by the user in Settings / Tools.
		_ = registry.SetEnabled(adapter.Name(), false)
	}
	var mcpManager *mcpclient.Manager
	if mcpConfigs, cfgErr := mcpclient.LoadConfigFile(mcpclient.DefaultConfigPath(absData)); cfgErr != nil {
		logger.Warn("load MCP configuration failed", "error", cfgErr)
	} else if len(mcpConfigs) > 0 {
		startCtx, cancelStart := context.WithTimeout(context.Background(), 20*time.Second)
		mcpManager = mcpclient.NewManager(registry, mcpConfigs, logger)
		if startErr := mcpManager.Start(startCtx); startErr != nil {
			logger.Warn("some MCP servers failed to start", "error", startErr)
		}
		cancelStart()
	}
	if configs, err := store.ListToolConfigs(); err == nil {
		for _, tc := range configs {
			_ = registry.SetEnabled(tc.Name, tc.Enabled)
		}
	}

	memorySvc := memory.NewService(store, bus)
	if err := register(toolrecords.NewMemoryList(memorySvc), toolrecords.NewMemoryRead(memorySvc)); err != nil {
		return cleanup(err)
	}
	modelsSvc := modelconfig.NewService(store, cfg.Credentials)
	projectID := filepath.Base(cfg.WorkspaceRoot)
	memorySvc.ConfigureScopes(projectID, cfg.WorkspaceRoot)
	memoryAuto := memory.NewConsolidator(store, memorySvc, modelsSvc, logger, func() bool {
		current, err := settingsSvc.Get()
		if err != nil {
			return false
		}
		return current.MemoryAutoConsolidate == nil || *current.MemoryAutoConsolidate
	})
	plannerSvc := planner.New(modelsSvc, memorySvc, registry, projectID, cfg.WorkspaceRoot)
	plannerSvc.SetScreenshotLoader(cuaShots.Get)

	engineCfg := task.DefaultConfig()
	if appSettings.MaxConcurrentTasks > 0 {
		engineCfg.MaxConcurrentTasks = appSettings.MaxConcurrentTasks
	}
	if appSettings.MaxTaskSteps > 0 {
		engineCfg.MaxTaskSteps = appSettings.MaxTaskSteps
	}
	engine := task.NewEngine(store, registry, sec, bus, plannerSvc, logger, engineCfg, workspaces)
	engine.SetApprovalGranter(func(scopeID, toolName string, input json.RawMessage) error {
		if strings.HasPrefix(toolName, "browser.") {
			var args struct {
				Endpoint     string `json:"endpoint"`
				TargetID     string `json:"target_id"`
				URL          string `json:"url"`
				DailyProfile bool   `json:"daily_profile"`
				UseDaily     bool   `json:"use_daily_profile"`
				SessionID    string `json:"session_id"`
			}
			if err := json.Unmarshal(input, &args); err != nil {
				return nil
			}
			endpoint := strings.TrimSpace(args.Endpoint)
			if toolName == tool.BrowserLaunch && endpoint == "" {
				endpoint = browser.LocalLaunchEndpoint
			} else if endpoint != "" {
				if ep, err := cdp.NormalizeEndpoint(endpoint); err == nil && ep.BaseURL != "" {
					endpoint = ep.BaseURL
				}
			}
			target := browserpolicy.Target{
				Endpoint:  endpoint,
				TargetID:  args.TargetID,
				URL:       args.URL,
				DailyProf: args.DailyProfile || args.UseDaily,
			}
			if args.SessionID != "" {
				// Sessions are indexed by task id; check all active sessions
				// matching the approved session id so conversation-scoped
				// approvals still resolve endpoint/URL reliably.
				for _, s := range browserMgr.ListSessions("") {
					if s.SessionID == args.SessionID {
						target.Endpoint = s.Endpoint
						target.TargetID = s.TargetID
						if target.URL == "" {
							target.URL = s.URL
						}
						target.DailyProf = target.DailyProf || s.DailyProf
						break
					}
				}
			}
			browserGate.GrantTarget(scopeID, target)
			return nil
		}
		if !strings.HasPrefix(toolName, "computer.") {
			return nil
		}
		var args struct {
			HWND uint64 `json:"hwnd"`
		}
		if err := json.Unmarshal(input, &args); err != nil || args.HWND == 0 {
			return nil
		}
		wins, err := cuaBackend.ListWindows(context.Background(), cuabackend.WindowFilter{Limit: 100})
		if err != nil {
			return err
		}
		for _, w := range wins {
			if w.HWND == args.HWND {
				_, err := cuaGate.GrantApp(scopeID, w.ToTarget())
				return err
			}
		}
		return nil
	})
	if err := register(toolrecords.NewTaskList(engine)); err != nil {
		return cleanup(err)
	}
	chatSvc := agentruntime.NewChatService(store, engine, bus, workspaces)
	notificationSvc := notification.NewService(store, bus)
	engine.SetNotifier(func(t *types.Task, result *types.TaskResult) {
		title, kind := "任务完成", "success"
		if result != nil {
			switch result.Status {
			case types.TaskFailed:
				title, kind = "任务失败", "error"
			case types.TaskCancelled:
				title, kind = "任务已取消", "info"
			}
		}
		if strings.HasPrefix(t.Source, "schedule:") {
			title = "定时任务 · " + t.Title
		} else {
			title = title + " · " + t.Title
		}
		body := ""
		if result != nil {
			body = result.Content
		}
		if len([]rune(body)) > 240 {
			body = string([]rune(body)[:240]) + "…"
		}
		if body == "" {
			body = title
		}
		if _, err := notificationSvc.Create(title, body, kind, t.ID); err != nil {
			logger.Warn("create terminal notification failed", "task_id", t.ID, "error", err)
		}
		if err := memoryAuto.QueueTask(t); err != nil {
			logger.Warn("queue proactive memory extraction failed", "task_id", t.ID, "error", err)
		}
		// CUA grants are now conversation-scoped (kept across tasks inside the
		// same conversation and revoked on conversation deletion or manually).
		// Tasks without a conversation fall back to task-scoped grants, which
		// can still be cleared immediately on terminal state.
		if strings.TrimSpace(t.ConversationID) == "" {
			if removed := cuaGate.RevokeTask(t.ID); removed > 0 {
				logger.Info("cua.grants.revoked_on_terminal", "task_id", t.ID, "count", removed)
			}
			if removed := browserGate.RevokeTask(t.ID); removed > 0 {
				logger.Info("cua.browser.grants.revoked_on_terminal", "task_id", t.ID, "count", removed)
			}
		}
		if closed := browserMgr.CloseTask(t.ID); closed > 0 {
			logger.Info("cua.browser.sessions.closed_on_terminal", "task_id", t.ID, "count", closed)
		}
		cuaShots.ClearTask(t.ID)
	})

	voiceCfg := voice.Config{
		Mode: voice.Mode(appSettings.ASRProvider), Command: appSettings.ASRCommand,
		Args: append([]string(nil), appSettings.ASRArgs...), TimeoutSeconds: appSettings.ASRTimeoutSeconds,
		DataDir: filepath.Join(absData, "voice"),
	}
	if voiceCfg.Mode == "" {
		voiceCfg.Mode = voice.ModeSenseVoice
	}
	voiceMgr, err := voice.NewManager(voiceCfg)
	if err != nil {
		return cleanup(fmt.Errorf("configure voice provider: %w", err))
	}

	core := &Core{
		Cfg: cfg, Logger: logger, Store: store, Bus: bus, Security: sec, Registry: registry,
		Settings: settingsSvc, Memory: memorySvc, MemoryAuto: memoryAuto, Models: modelsSvc, Credentials: cfg.Credentials,
		Voice: voiceMgr, Planner: plannerSvc, Engine: engine, Chat: chatSvc,
		Notifications: notificationSvc, MCP: mcpManager,
		CUAGate: cuaGate, CUABackend: cuaBackend, CUAShots: cuaShots,
		BrowserGate: browserGate, BrowserMgr: browserMgr,
		startedAt: types.NowMS(),
		webSearch: webSearch, webFetcher: webFetcher,
	}
	core.Scheduler = scheduler.NewService(store, engine, bus, logger)
	for _, adapter := range toolschedule.NewAll(func() *scheduler.Service { return core.Scheduler }) {
		if err := register(adapter); err != nil {
			return cleanup(err)
		}
	}
	return core, nil
}

func (c *Core) Start(ctx context.Context) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errors.New("core is closed")
	}
	if c.started {
		c.mu.Unlock()
		return nil
	}
	c.started = true
	c.mu.Unlock()
	if err := c.Engine.Start(ctx); err != nil {
		return err
	}
	if c.MemoryAuto != nil {
		c.MemoryAuto.Start(ctx)
	}
	if err := c.Scheduler.Start(ctx); err != nil {
		stopCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if c.MemoryAuto != nil {
			c.MemoryAuto.Stop(stopCtx)
		}
		_ = c.Engine.Stop(stopCtx)
		return err
	}
	return nil
}

func (c *Core) Stop(ctx context.Context) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.started = false
	c.mu.Unlock()
	c.voiceCancelMu.Lock()
	if c.voiceCancel != nil {
		c.voiceCancel()
		c.voiceCancel = nil
	}
	c.voiceCancelMu.Unlock()
	var errs []error
	if c.MemoryAuto != nil {
		c.MemoryAuto.Stop(ctx)
	}
	if c.BrowserMgr != nil {
		c.BrowserMgr.Close()
	}
	if c.Scheduler != nil {
		if err := c.Scheduler.Stop(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if c.Engine != nil {
		if err := c.Engine.Stop(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if c.MCP != nil {
		if err := c.MCP.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if c.Store != nil {
		if err := c.Store.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (c *Core) VoiceConfigFromSettings(s types.AppSettings) voice.Config {
	return voice.Config{
		Mode: voice.Mode(s.ASRProvider), Command: s.ASRCommand, Args: append([]string(nil), s.ASRArgs...),
		TimeoutSeconds: s.ASRTimeoutSeconds, DataDir: filepath.Join(c.Cfg.DataDir, "voice"),
	}
}

func (c *Core) UpdateSettings(input types.AppSettings) (types.AppSettings, error) {
	oldVoice := c.Voice.Config()
	newVoice := c.VoiceConfigFromSettings(input)
	if err := c.Voice.UpdateConfig(newVoice); err != nil {
		return types.AppSettings{}, err
	}
	updated, err := c.Settings.Update(input)
	if err != nil {
		_ = c.Voice.UpdateConfig(oldVoice)
		return types.AppSettings{}, err
	}
	if c.webSearch != nil {
		c.webSearch.SetProxy(updated.HTTPProxy, updated.NoProxy)
	}
	if c.webFetcher != nil {
		c.webFetcher.SetProxy(updated.HTTPProxy, updated.NoProxy)
	}
	if c.MemoryAuto != nil {
		c.MemoryAuto.Wake()
	}
	return updated, nil
}

// PrepareVoiceAsync starts the verified model/runtime download in the
// background. Progress and completion are published on the event bus.
func (c *Core) PrepareVoiceAsync() bool {
	if !c.voicePreparing.CompareAndSwap(false, true) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	c.voiceCancelMu.Lock()
	c.voiceCancel = cancel
	c.voiceCancelMu.Unlock()
	go func() {
		defer c.voicePreparing.Store(false)
		defer cancel()
		err := c.Voice.Prepare(ctx, func(progress voice.Progress) {
			c.Bus.Publish(events.New(events.TypeVoiceProgress, "", "", map[string]any{"progress": progress}))
		})
		payload := map[string]any{"status": c.Voice.Status()}
		if err != nil {
			payload["error"] = err.Error()
		}
		c.Bus.Publish(events.New(events.TypeVoiceAssets, "", "", payload))
	}()
	return true
}

func (c *Core) TranscribeWAV(ctx context.Context, wav []byte) (string, error) {
	if len(wav) == 0 {
		return "", errors.New("录音数据为空")
	}
	if len(wav) > 32*1024*1024 {
		return "", errors.New("录音过长，请分段输入")
	}
	return c.Voice.TranscribeWAV(ctx, wav)
}

// CUAStatus reports the current Computer Use runtime status, permission mode,
// kill switch state, and active conversation-scoped desktop + browser grants.
type CUAStatus struct {
	Enabled       bool                     `json:"enabled"`
	Mode          types.CUAPermissionMode  `json:"mode"`
	EmergencyStop cuapolicy.EmergencyState `json:"emergency_stop"`
	Grants        []cuapolicy.Grant        `json:"grants"`
	BrowserGrants []browserpolicy.Grant    `json:"browser_grants"`
}

func (c *Core) CUAStatus() CUAStatus {
	enabled := c.Registry != nil && (c.Registry.IsEnabled(tool.ComputerListWindows) || c.Registry.IsEnabled(tool.BrowserListTargets))
	mode := types.CUAPermissionConversation
	var estop cuapolicy.EmergencyState
	var grants []cuapolicy.Grant
	var browserGrants []browserpolicy.Grant
	if c.CUAGate != nil {
		mode = c.CUAGate.Mode()
		estop = c.CUAGate.EmergencyStop()
		grants = c.CUAGate.ListGrants("")
	}
	if c.BrowserGate != nil {
		browserGrants = c.BrowserGate.ListGrants("")
	}
	if grants == nil {
		grants = []cuapolicy.Grant{}
	}
	if browserGrants == nil {
		browserGrants = []browserpolicy.Grant{}
	}
	return CUAStatus{
		Enabled:       enabled,
		Mode:          mode,
		EmergencyStop: estop,
		Grants:        grants,
		BrowserGrants: browserGrants,
	}
}

func (c *Core) SetCUAEmergencyStop(active bool, reason string) cuapolicy.EmergencyState {
	if c.CUAGate == nil {
		return cuapolicy.EmergencyState{}
	}
	state := c.CUAGate.SetEmergencyStop(active, reason)
	c.Bus.Publish(events.New(events.TypeCUAStop, "", "", map[string]any{
		"active": state.Active,
		"reason": state.Reason,
	}))
	return state
}

func (c *Core) GrantCUAApp(taskID string, target cuapolicy.Target) (cuapolicy.Grant, error) {
	if c.CUAGate == nil {
		return cuapolicy.Grant{}, errors.New("CUA 策略服务未初始化")
	}
	grant, err := c.CUAGate.GrantApp(taskID, target)
	if err != nil {
		return cuapolicy.Grant{}, err
	}
	c.Bus.Publish(events.New(events.TypeCUAGrant, taskID, "", map[string]any{
		"scope":        grant.Scope,
		"process_name": grant.ProcessName,
		"window_title": grant.WindowTitle,
	}))
	return grant, nil
}

func (c *Core) RevokeCUAGrant(scopeID, scope string) bool {
	ok := false
	if c.CUAGate != nil && c.CUAGate.RevokeGrant(scopeID, scope) {
		ok = true
	}
	if c.BrowserGate != nil && c.BrowserGate.RevokeGrant(scopeID, scope) {
		ok = true
	}
	if ok {
		c.Bus.Publish(events.New(events.TypeCUAGrantRevoked, scopeID, "", map[string]any{"scope": scope}))
	}
	return ok
}

// RevokeCUAConversation clears all desktop and browser CUA grants owned by a conversation.
func (c *Core) RevokeCUAConversation(conversationID string) {
	id := strings.TrimSpace(conversationID)
	if id == "" {
		return
	}
	removed := 0
	if c.CUAGate != nil {
		removed += c.CUAGate.RevokeTask(id)
	}
	if c.BrowserGate != nil {
		removed += c.BrowserGate.RevokeTask(id)
	}
	if removed > 0 {
		c.Bus.Publish(events.New(events.TypeCUAGrantRevoked, "", id, map[string]any{"conversation_id": id, "count": removed}))
	}
}

func (c *Core) Health() types.HealthStatus {
	pending, _ := c.Engine.ListApprovals(string(types.ApprovalPending), 500)
	models, _ := c.Models.List()
	voiceReady := false
	voiceStatus := c.Voice.Status()
	switch voiceStatus.Mode {
	case voice.ModeDisabled:
		voiceReady = false
	case voice.ModeCommand:
		voiceReady = true
	default:
		voiceReady = voiceStatus.ModelReady && voiceStatus.RuntimeReady
	}
	status := "running"
	if c.closed {
		status = "stopped"
	}
	return types.HealthStatus{
		Version: Version, Status: status, DatabasePath: c.Store.Path(), DataDirectory: c.Cfg.DataDir,
		ActiveTasks: c.Engine.ActiveCount(), PendingApprovals: len(pending), ToolsRegistered: len(c.Registry.List()),
		ModelConfigured: len(models) > 0, ASRConfigured: voiceReady, StartedAt: c.startedAt,
	}
}
