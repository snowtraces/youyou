package main

import (
	"context"
	"embed"
	"fmt"
	"io"
	"io/fs"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/snowtraces/youyou/internal/api"
	"github.com/snowtraces/youyou/internal/app"
	"github.com/snowtraces/youyou/internal/cli"
	"github.com/snowtraces/youyou/pkg/events"
	"github.com/snowtraces/youyou/pkg/types"
	"github.com/wailsapp/wails/v3/pkg/application"
	wailsevents "github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"
)

//go:embed all:frontend/dist
var embeddedFrontend embed.FS

//go:embed build/appicon.png
var trayIcon []byte

func main() {
	command, err := cli.Parse(os.Args[1:])
	if err != nil {
		cli.PrepareConsole()
		fmt.Fprintln(os.Stderr, "YOUYOU:", err)
		fmt.Fprint(os.Stderr, cli.Usage(filepath.Base(os.Args[0])))
		os.Exit(2)
	}
	if command.Mode == cli.ModeDesktop {
		childStarted, launchErr := cli.PrepareDesktopLaunch()
		if launchErr != nil {
			fmt.Fprintln(os.Stderr, "YOUYOU:", launchErr)
			os.Exit(1)
		}
		if childStarted {
			return
		}
		if err := runDesktop(); err != nil {
			log.Fatal(err)
		}
		return
	}
	cli.PrepareConsole()
	switch command.Mode {
	case cli.ModeHelp:
		fmt.Fprint(os.Stdout, cli.Usage(filepath.Base(os.Args[0])))
		return
	case cli.ModeVersion:
		fmt.Fprintf(os.Stdout, "呦呦 YOUYOU %s\n", app.Version)
		return
	case cli.ModeAgent:
		if err := cli.RunAgent(context.Background()); err != nil {
			fmt.Fprintln(os.Stderr, "YOUYOU agent:", err)
			os.Exit(1)
		}
		return
	case cli.ModeBackup, cli.ModeRestore, cli.ModeIntegrity:
		dataDir, dataErr := app.DefaultDataDir()
		if dataErr != nil {
			fmt.Fprintln(os.Stderr, "YOUYOU:", dataErr)
			os.Exit(1)
		}
		args := append([]string{string(command.Mode)}, command.Args...)
		if err := cli.RunDataTool(dataDir, args, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "YOUYOU:", err)
			os.Exit(1)
		}
		return
	default:
		fmt.Fprintf(os.Stderr, "YOUYOU: unsupported mode %q\n", command.Mode)
		os.Exit(2)
	}
}

func runDesktop() error {
	dataDir, err := app.DefaultDataDir()
	if err != nil {
		return fmt.Errorf("resolve data directory: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(dataDir, "logs"), 0o755); err != nil {
		return fmt.Errorf("create data directory: %w", err)
	}
	logFile, err := os.OpenFile(filepath.Join(dataDir, "logs", "desktop.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("open desktop log: %w", err)
	}
	defer logFile.Close()
	logger := slog.New(slog.NewJSONHandler(io.MultiWriter(logFile, os.Stderr), &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	core, err := app.New(app.Config{DataDir: dataDir, Logger: logger})
	if err != nil {
		return fmt.Errorf("initialise core: %w", err)
	}
	ctx, cancelCore := context.WithCancel(context.Background())
	defer cancelCore()
	if err := core.Start(ctx); err != nil {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = core.Stop(stopCtx)
		stopCancel()
		return fmt.Errorf("start core runtime: %w", err)
	}

	assetFS, err := fs.Sub(embeddedFrontend, "frontend/dist")
	if err != nil {
		return fmt.Errorf("load embedded frontend: %w", err)
	}
	notificationService := notifications.New()

	windowsOptions := application.WindowsOptions{DisableQuitOnLastWindowClosed: true}
	if port := strings.TrimSpace(os.Getenv("YOUYOU_DEBUG_PORT")); port != "" {
		if _, parseErr := strconv.Atoi(port); parseErr != nil {
			return fmt.Errorf("invalid YOUYOU_DEBUG_PORT: %w", parseErr)
		}
		windowsOptions.AdditionalBrowserArgs = []string{"--remote-debugging-port=" + port}
	}

	var mainWindow *application.WebviewWindow
	var wailsApp *application.App
	var showWindow func()
	apiService := api.NewServiceWithDesktopActions(core, func(initialDir string) (string, error) {
		if wailsApp == nil || mainWindow == nil {
			return "", fmt.Errorf("桌面窗口尚未就绪")
		}
		options := &application.OpenFileDialogOptions{
			CanChooseDirectories: true,
			CanChooseFiles:       false,
			CanCreateDirectories: true,
			Title:                "选择工作区文件夹",
			ButtonText:           "选择文件夹",
			Window:               mainWindow,
		}
		if info, statErr := os.Stat(initialDir); statErr == nil && info.IsDir() {
			options.Directory = initialDir
		}
		return wailsApp.Dialog.OpenFileWithOptions(options).PromptForSingleSelection()
	}, api.OpenPath)
	wailsApp = application.New(application.Options{
		Name:        "YOUYOU",
		Description: "呦呦 YOUYOU — 本地 AI Agent 工作台",
		Services: []application.Service{
			application.NewService(apiService),
			application.NewService(notificationService),
		},
		Assets: application.AssetOptions{
			Handler:        application.BundledAssetFileServer(assetFS),
			DisableLogging: true,
		},
		Windows: windowsOptions,
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: "youyou.desktop",
			OnSecondInstanceLaunch: func(application.SecondInstanceData) {
				if showWindow != nil {
					showWindow()
				}
			},
		},
		Logger:   logger,
		LogLevel: slog.LevelWarn,
		ErrorHandler: func(err error) {
			logger.Error("wails runtime error", "error", err)
		},
	})

	mainWindow = wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:                       "main",
		Title:                      "呦呦 YOUYOU",
		Width:                      1440,
		Height:                     900,
		MinWidth:                   960,
		MinHeight:                  640,
		URL:                        "/",
		InitialPosition:            application.WindowCentered,
		BackgroundColour:           application.NewRGB(12, 14, 20),
		DevToolsEnabled:            os.Getenv("YOUYOU_DEVTOOLS") == "1",
		DefaultContextMenuDisabled: true,
	})
	showWindow = func() {
		if mainWindow == nil {
			return
		}
		if mainWindow.IsMinimised() {
			mainWindow.UnMinimise()
		}
		mainWindow.Show()
		mainWindow.Focus()
	}
	notificationService.OnNotificationResponse(func(result notifications.NotificationResult) {
		if result.Error != nil {
			logger.Warn("native notification response error", "error", result.Error)
			showWindow()
			return
		}
		resp := result.Response
		taskID, _ := resp.UserInfo["task_id"].(string)
		taskSource, _ := resp.UserInfo["task_source"].(string)
		taskType, _ := resp.UserInfo["task_type"].(string)
		conversationID, _ := resp.UserInfo["conversation_id"].(string)
		if taskID != "" && (taskSource == "" || taskType == "" || conversationID == "") {
			if task, err := core.Store.GetTask(taskID); err == nil && task != nil {
				if taskSource == "" {
					taskSource = task.Source
				}
				if taskType == "" {
					taskType = task.TaskType
				}
				if conversationID == "" {
					conversationID = task.ConversationID
				}
			}
		}
		logger.Info("native notification activated", "id", resp.ID, "action", resp.ActionIdentifier, "task_id", taskID, "task_source", taskSource, "conversation_id", conversationID)
		showWindow()
		if resp.ID != "" {
			if err := core.Notifications.MarkRead(resp.ID); err != nil {
				logger.Warn("mark notification read failed", "id", resp.ID, "error", err)
			}
		}
		core.Bus.Publish(events.New(events.TypeNotificationClicked, taskID, conversationID, map[string]any{
			"id":              resp.ID,
			"task_id":         taskID,
			"task_source":     taskSource,
			"task_type":       taskType,
			"conversation_id": conversationID,
		}))
	})

	var quitting atomic.Bool
	var quitOnce sync.Once
	quit := func() {
		quitOnce.Do(func() {
			quitting.Store(true)
			cancelCore()
			wailsApp.Quit()
		})
	}
	mainWindow.RegisterHook(wailsevents.Common.WindowClosing, func(e *application.WindowEvent) {
		if quitting.Load() {
			return
		}
		// Closing the chat window hides it; persistent tasks keep running in
		// the background and can be reopened from the tray.
		mainWindow.Hide()
		e.Cancel()
	})

	buildTray(wailsApp, showWindow, quit)
	startEventBridge(wailsApp, core, notificationService, logger)
	wailsApp.OnShutdown(func() {
		quitting.Store(true)
		cancelCore()
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer stopCancel()
		if err := core.Stop(stopCtx); err != nil {
			logger.Error("core shutdown error", "error", err)
		}
	})

	if smoke := strings.TrimSpace(os.Getenv("YOUYOU_SMOKE_MS")); smoke != "" {
		if ms, parseErr := strconv.Atoi(smoke); parseErr == nil && ms > 0 {
			go func() {
				time.Sleep(time.Duration(ms) * time.Millisecond)
				logger.Info("smoke timer elapsed; quitting desktop", "ms", ms)
				quit()
			}()
		}
	}

	logger.Info("YOUYOU desktop starting", "version", app.Version, "data_dir", dataDir)
	if err := wailsApp.Run(); err != nil {
		return fmt.Errorf("wails application exited: %w", err)
	}
	return nil
}

func buildTray(wailsApp *application.App, showWindow, quit func()) {
	tray := wailsApp.SystemTray.New()
	if len(trayIcon) > 0 {
		tray.SetIcon(trayIcon)
	}
	tray.SetTooltip("呦呦 YOUYOU — 本地 AI Agent 工作台")
	menu := wailsApp.NewMenu()
	menu.Add("打开呦呦").OnClick(func(*application.Context) { showWindow() })
	menu.Add("新建对话").OnClick(func(*application.Context) {
		showWindow()
		wailsApp.Event.Emit("youyou:command", map[string]any{"action": "new_conversation"})
	})
	menu.AddSeparator()
	menu.Add("退出").OnClick(func(*application.Context) { quit() })
	tray.SetMenu(menu)
}

func startEventBridge(wailsApp *application.App, core *app.Core, notificationService *notifications.NotificationService, logger *slog.Logger) {
	ch, cancel := core.Bus.Subscribe(512)
	go func() {
		defer cancel()
		for ev := range ch {
			wailsApp.Event.Emit("youyou:event", ev)
			if ev.Type == events.TypeNotificationCreated {
				deliverNativeNotification(notificationService, ev, logger)
			}
		}
	}()
}

func deliverNativeNotification(ns *notifications.NotificationService, ev events.Event, logger *slog.Logger) {
	raw, ok := ev.Payload["notification"]
	if !ok {
		return
	}
	var title, body, id, taskID string
	switch n := raw.(type) {
	case *types.Notification:
		if n == nil {
			return
		}
		title, body, id, taskID = n.Title, n.Body, n.ID, n.TaskID
	case types.Notification:
		title, body, id, taskID = n.Title, n.Body, n.ID, n.TaskID
	case map[string]any:
		title, _ = n["title"].(string)
		body, _ = n["body"].(string)
		id, _ = n["id"].(string)
		taskID, _ = n["task_id"].(string)
	default:
		return
	}
	if taskID == "" {
		taskID = ev.TaskID
	}
	title = strings.TrimSpace(title)
	if title == "" {
		title = "呦呦 YOUYOU"
	}
	body = formatNotificationBody(body, 120)
	if body == "" {
		body = title
	}
	opts := notifications.NotificationOptions{
		ID:    id,
		Title: title,
		Body:  body,
	}
	if taskID != "" {
		opts.Data = map[string]any{"task_id": taskID}
	}
	go func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				logger.Warn("native notification panic", "panic", recovered)
			}
		}()
		logger.Info("sending native notification", "id", id, "task_id", taskID, "title_len", len([]rune(title)), "body_len", len([]rune(body)))
		if err := ns.SendNotification(opts); err != nil {
			logger.Warn("send native notification failed", "error", err, "id", id)
		}
	}()
}

// formatNotificationBody strips lightweight Markdown markers and collapses
// newlines so Windows toast banners show readable summary text instead of raw
// formatting characters or blank lines.
func formatNotificationBody(raw string, maxRunes int) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	parts := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		line = strings.TrimLeft(line, "#")
		line = strings.TrimSpace(line)
		for _, prefix := range []string{"- ", "* ", "• "} {
			if strings.HasPrefix(line, prefix) {
				line = strings.TrimSpace(strings.TrimPrefix(line, prefix))
				break
			}
		}
		line = strings.ReplaceAll(line, "**", "")
		line = strings.ReplaceAll(line, "__", "")
		line = strings.ReplaceAll(line, "`", "")
		if line != "" {
			parts = append(parts, line)
		}
	}
	compact := strings.Join(strings.Fields(strings.Join(parts, " ")), " ")
	runes := []rune(compact)
	if maxRunes > 0 && len(runes) > maxRunes {
		return strings.TrimSpace(string(runes[:maxRunes])) + "…"
	}
	return compact
}
