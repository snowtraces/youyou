package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/snowtraces/youyou/internal/cua/browserpolicy"
	"github.com/snowtraces/youyou/internal/cua/cdp"
	"github.com/snowtraces/youyou/internal/cua/policy"
)

const (
	// LocalLaunchEndpoint is the canonical policy endpoint key used when
	// launching a local Chromium browser instance managed by Manager.
	LocalLaunchEndpoint = "local-launch"

	defaultMaxNodes     = 200
	maxConsoleEntries   = 200
	maxNetworkFailures  = 100
	defaultCallTimeout  = 15 * time.Second
)

// Manager manages CDP sessions across Browser, Electron, and Node.js targets.
type Manager struct {
	gate *browserpolicy.Gate

	mu       sync.RWMutex
	counter  int
	sessions map[string]*sessionState
}

type sessionState struct {
	info        SessionInfo
	client      cdp.Client
	cdpSessID   string // non-empty when attached with flatten:true
	sub         *cdp.Subscription
	proc        *exec.Cmd
	tempDir     string
	stopCollect chan struct{}
	closeOnce   sync.Once

	mu       sync.RWMutex
	refs     map[string]SnapshotNode
	console  []ConsoleEntry
	netFails []NetworkFailure
}

// NewManager creates a new browser/Electron/Node session Manager.
func NewManager(gate *browserpolicy.Gate) *Manager {
	if gate == nil {
		gate = browserpolicy.NewGate(nil, browserpolicy.Hooks{})
	}
	return &Manager{
		gate:     gate,
		sessions: make(map[string]*sessionState),
	}
}

// Gate returns the underlying browserpolicy.Gate.
func (m *Manager) Gate() *browserpolicy.Gate {
	return m.gate
}

// ListTargets discovers targets at a local or remote CDP / V8 Inspector endpoint.
func (m *Manager) ListTargets(ctx context.Context, rawEndpoint string) (cdp.Endpoint, []cdp.TargetInfo, error) {
	ep, err := cdp.NormalizeEndpoint(rawEndpoint)
	if err != nil {
		return cdp.Endpoint{}, nil, err
	}
	dec := m.gate.Submit(ctx, browserpolicy.Operation{
		Kind: browserpolicy.OpListTargets,
		Target: browserpolicy.Target{
			Endpoint:   ep.BaseURL,
			IsLoopback: ep.IsLoopback,
		},
	})
	if dec.Action != policy.ActionAllow {
		return ep, nil, &PolicyBlockedError{Decision: dec}
	}
	targets, err := cdp.ListTargets(ctx, ep, cdp.DiscoveryOptions{})
	if err != nil {
		return ep, nil, err
	}
	return ep, targets, nil
}

// Attach connects to an existing Browser, Electron, or Node.js debugging target.
func (m *Manager) Attach(ctx context.Context, taskID, rawEndpoint, targetID string, dailyProfile bool) (SessionInfo, error) {
	ep, err := cdp.NormalizeEndpoint(rawEndpoint)
	if err != nil {
		return SessionInfo{}, err
	}
	target := browserpolicy.Target{
		Endpoint:   ep.BaseURL,
		IsLoopback: ep.IsLoopback,
		TargetID:   strings.TrimSpace(targetID),
		DailyProf:  dailyProfile,
	}
	if err := m.authorize(ctx, taskID, browserpolicy.OpAttach, target, "", ""); err != nil {
		return SessionInfo{}, err
	}

	wsURL := ep.WSURL
	var chosen cdp.TargetInfo
	if wsURL == "" {
		targets, err := cdp.ListTargets(ctx, ep, cdp.DiscoveryOptions{})
		if err != nil {
			return SessionInfo{}, err
		}
		picked, ok := pickTarget(targets, targetID)
		if !ok {
			return SessionInfo{}, errors.New("未在调试端点上找到可用目标（page / electron / node）")
		}
		chosen = picked
		wsURL = chosen.WebSocketDebuggerURL
		if wsURL == "" {
			if v, err := cdp.FetchVersion(ctx, ep, cdp.DiscoveryOptions{}); err == nil {
				wsURL = v.WebSocketDebuggerURL
			}
		}
	}
	if wsURL == "" {
		return SessionInfo{}, errors.New("目标缺少 webSocketDebuggerUrl")
	}

	client, err := cdp.Dial(ctx, wsURL, cdp.DialOptions{})
	if err != nil {
		return SessionInfo{}, err
	}

	kind := chosen.Kind
	if kind == "" {
		kind = cdp.TargetBrowser
	}

	return m.registerSession(taskID, ep, chosen, kind, client, "", nil, "", dailyProfile), nil
}

// Launch starts a local Chrome/Edge instance (optionally reusing the user's
// daily profile) and attaches to its initial page target.
func (m *Manager) Launch(ctx context.Context, taskID string, opts LaunchOptions) (SessionInfo, error) {
	target := browserpolicy.Target{
		Endpoint:   LocalLaunchEndpoint,
		IsLoopback: true,
		URL:        strings.TrimSpace(opts.URL),
		DailyProf:  opts.UseDailyProfile,
		TargetKind: cdp.TargetBrowser,
	}
	if err := m.authorize(ctx, taskID, browserpolicy.OpLaunch, target, "", ""); err != nil {
		return SessionInfo{}, err
	}

	exe, userData, err := resolveBrowserExecutable(opts)
	if err != nil {
		return SessionInfo{}, err
	}
	tempDir := ""
	if userData == "" {
		dir, err := os.MkdirTemp("", "youyou-browser-*")
		if err != nil {
			return SessionInfo{}, err
		}
		userData = dir
		tempDir = dir
	}
	port := opts.DebugPort
	if port <= 0 {
		p, err := pickFreePort()
		if err != nil {
			if tempDir != "" {
				_ = os.RemoveAll(tempDir)
			}
			return SessionInfo{}, err
		}
		port = p
	}

	args := []string{
		fmt.Sprintf("--remote-debugging-port=%d", port),
		"--user-data-dir=" + userData,
		"--no-first-run",
		"--no-default-browser-check",
	}
	if opts.Headless {
		args = append(args, "--headless=new")
	}
	if u := strings.TrimSpace(opts.URL); u != "" {
		args = append(args, u)
	} else {
		args = append(args, "about:blank")
	}

	cmd := exec.Command(exe, args...)
	if err := cmd.Start(); err != nil {
		if tempDir != "" {
			_ = os.RemoveAll(tempDir)
		}
		return SessionInfo{}, fmt.Errorf("启动浏览器失败: %w", err)
	}

	ep, _ := cdp.NormalizeEndpoint(fmt.Sprintf("http://127.0.0.1:%d", port))
	var chosen cdp.TargetInfo
	var ready bool
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			_ = cmd.Process.Kill()
			if tempDir != "" {
				_ = os.RemoveAll(tempDir)
			}
			return SessionInfo{}, ctx.Err()
		default:
		}
		targets, err := cdp.ListTargets(ctx, ep, cdp.DiscoveryOptions{Timeout: 1 * time.Second})
		if err == nil {
			if t, ok := pickTarget(targets, ""); ok && t.WebSocketDebuggerURL != "" {
				chosen = t
				ready = true
				break
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	if !ready {
		_ = cmd.Process.Kill()
		if tempDir != "" {
			_ = os.RemoveAll(tempDir)
		}
		return SessionInfo{}, errors.New("等待浏览器调试端口就绪超时（若复用日常 Profile，请先关闭已打开的同浏览器实例或为其开启调试端口）")
	}

	client, err := cdp.Dial(ctx, chosen.WebSocketDebuggerURL, cdp.DialOptions{})
	if err != nil {
		_ = cmd.Process.Kill()
		if tempDir != "" {
			_ = os.RemoveAll(tempDir)
		}
		return SessionInfo{}, err
	}

	info := m.registerSession(taskID, ep, chosen, chosen.Kind, client, "", cmd, tempDir, opts.UseDailyProfile)
	return info, nil
}

// ListSessions returns active sessions, optionally filtered by taskID.
func (m *Manager) ListSessions(taskID string) []SessionInfo {
	tid := strings.TrimSpace(taskID)
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]SessionInfo, 0, len(m.sessions))
	for _, s := range m.sessions {
		info := s.snapshotInfo()
		if tid == "" || info.TaskID == tid {
			out = append(out, info)
		}
	}
	return out
}

// CloseSession closes one session and releases its resources.
func (m *Manager) CloseSession(sessionID string) bool {
	m.mu.Lock()
	s, ok := m.sessions[sessionID]
	if ok {
		delete(m.sessions, sessionID)
	}
	m.mu.Unlock()
	if !ok {
		return false
	}
	s.close()
	return true
}

// CloseTask closes all sessions owned by taskID.
func (m *Manager) CloseTask(taskID string) int {
	tid := strings.TrimSpace(taskID)
	var victims []*sessionState
	m.mu.Lock()
	for id, s := range m.sessions {
		if s.info.TaskID == tid {
			victims = append(victims, s)
			delete(m.sessions, id)
		}
	}
	m.mu.Unlock()
	for _, s := range victims {
		s.close()
	}
	return len(victims)
}

// Close closes every active session managed by Manager.
func (m *Manager) Close() {
	m.mu.Lock()
	victims := make([]*sessionState, 0, len(m.sessions))
	for _, s := range m.sessions {
		victims = append(victims, s)
	}
	m.sessions = make(map[string]*sessionState)
	m.mu.Unlock()
	for _, s := range victims {
		s.close()
	}
}

// Snapshot reads the bounded Accessibility tree and assigns short refs (r1, r2...).
func (m *Manager) Snapshot(ctx context.Context, taskID, sessionID string, opts SnapshotOptions) (*Snapshot, error) {
	s, err := m.getSession(sessionID)
	if err != nil {
		return nil, err
	}
	info := s.snapshotInfo()
	if err := m.authorize(ctx, taskID, browserpolicy.OpSnapshot, info.toPolicyTarget(), "", ""); err != nil {
		return nil, err
	}
	maxNodes := opts.MaxNodes
	if maxNodes <= 0 {
		maxNodes = defaultMaxNodes
	}
	if maxNodes > 600 {
		maxNodes = 600
	}

	callCtx, cancel := withDefaultTimeout(ctx)
	defer cancel()
	_ = s.client.Call(callCtx, s.cdpSessID, "Accessibility.enable", nil, nil)

	var resp struct {
		Nodes []struct {
			Role             struct{ Value any } `json:"role"`
			Name             struct{ Value any } `json:"name"`
			Value            struct{ Value any } `json:"value"`
			Ignored          bool                `json:"ignored"`
			BackendDOMNodeID int64               `json:"backendDOMNodeId"`
			Properties       []struct {
				Name  string              `json:"name"`
				Value struct{ Value any } `json:"value"`
			} `json:"properties"`
		} `json:"nodes"`
	}
	if err := s.client.Call(callCtx, s.cdpSessID, "Accessibility.getFullAXTree", nil, &resp); err != nil {
		return nil, err
	}

	nodes := make([]SnapshotNode, 0, min(len(resp.Nodes), maxNodes))
	refMap := make(map[string]SnapshotNode, maxNodes)
	truncated := false
	for _, n := range resp.Nodes {
		if n.Ignored {
			continue
		}
		role := fmtString(n.Role.Value)
		name := fmtString(n.Name.Value)
		if role == "" && name == "" {
			continue
		}
		if len(nodes) >= maxNodes {
			truncated = true
			break
		}
		val := fmtString(n.Value.Value)
		isPwd := false
		disabled := false
		for _, prop := range n.Properties {
			switch strings.ToLower(prop.Name) {
			case "password", "ispassword":
				if b, ok := prop.Value.Value.(bool); ok && b {
					isPwd = true
				}
			case "disabled":
				if b, ok := prop.Value.Value.(bool); ok && b {
					disabled = true
				}
			}
		}
		if isPwd {
			val = ""
		}
		ref := fmt.Sprintf("r%d", len(nodes)+1)
		node := SnapshotNode{
			Ref:        ref,
			Role:       role,
			Name:       name,
			Value:      val,
			IsPassword: isPwd,
			Disabled:   disabled,
			BackendID:  n.BackendDOMNodeID,
		}
		nodes = append(nodes, node)
		refMap[ref] = node
	}

	s.mu.Lock()
	s.refs = refMap
	s.mu.Unlock()

	return &Snapshot{
		SessionID:  sessionID,
		URL:        info.URL,
		Title:      info.Title,
		Nodes:      nodes,
		Truncated:  truncated,
		CapturedAt: time.Now().UTC(),
	}, nil
}

// Navigate loads a new URL in the target page.
func (m *Manager) Navigate(ctx context.Context, taskID, sessionID, rawURL string) (string, error) {
	s, err := m.getSession(sessionID)
	if err != nil {
		return "", err
	}
	target := s.snapshotInfo().toPolicyTarget()
	target.URL = strings.TrimSpace(rawURL)
	if err := m.authorize(ctx, taskID, browserpolicy.OpNavigate, target, "", ""); err != nil {
		return "", err
	}

	callCtx, cancel := withDefaultTimeout(ctx)
	defer cancel()
	var res struct {
		FrameID   string `json:"frameId"`
		ErrorText string `json:"errorText"`
	}
	if err := s.client.Call(callCtx, s.cdpSessID, "Page.navigate", map[string]any{"url": target.URL}, &res); err != nil {
		return "", err
	}
	if res.ErrorText != "" {
		return "", fmt.Errorf("导航失败: %s", res.ErrorText)
	}
	s.mu.Lock()
	s.info.URL = target.URL
	s.mu.Unlock()
	return fmt.Sprintf("已导航至 %s", target.URL), nil
}

// ClickRef clicks an element previously returned by Snapshot.
func (m *Manager) ClickRef(ctx context.Context, taskID, sessionID, ref string) (string, error) {
	s, node, err := m.lookupRef(sessionID, ref)
	if err != nil {
		return "", err
	}
	target := s.snapshotInfo().toPolicyTarget()
	target.ControlName = node.Name
	target.IsPassword = node.IsPassword
	if err := m.authorize(ctx, taskID, browserpolicy.OpClick, target, "", ""); err != nil {
		return "", err
	}

	callCtx, cancel := withDefaultTimeout(ctx)
	defer cancel()
	_ = s.client.Call(callCtx, s.cdpSessID, "DOM.scrollIntoViewIfNeeded", map[string]any{"backendNodeId": node.BackendID}, nil)

	var box struct {
		Model struct {
			Content []float64 `json:"content"`
		} `json:"model"`
	}
	if err := s.client.Call(callCtx, s.cdpSessID, "DOM.getBoxModel", map[string]any{"backendNodeId": node.BackendID}, &box); err != nil {
		return "", fmt.Errorf("获取元素位置失败（%s）: %w", ref, err)
	}
	if len(box.Model.Content) < 6 {
		return "", ErrRefStale
	}
	x := (box.Model.Content[0] + box.Model.Content[2] + box.Model.Content[4] + box.Model.Content[6]) / 4
	y := (box.Model.Content[1] + box.Model.Content[3] + box.Model.Content[5] + box.Model.Content[7]) / 4

	for _, evType := range []string{"mousePressed", "mouseReleased"} {
		if err := s.client.Call(callCtx, s.cdpSessID, "Input.dispatchMouseEvent", map[string]any{
			"type":       evType,
			"x":          x,
			"y":          y,
			"button":     "left",
			"clickCount": 1,
		}, nil); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("已点击元素 %s（%s）", ref, node.Name), nil
}

// TypeRef focuses an element ref and types text via Input.insertText.
func (m *Manager) TypeRef(ctx context.Context, taskID, sessionID, ref, text string) (string, error) {
	s, node, err := m.lookupRef(sessionID, ref)
	if err != nil {
		return "", err
	}
	target := s.snapshotInfo().toPolicyTarget()
	target.ControlName = node.Name
	target.IsPassword = node.IsPassword
	if err := m.authorize(ctx, taskID, browserpolicy.OpTypeText, target, text, ""); err != nil {
		return "", err
	}

	callCtx, cancel := withDefaultTimeout(ctx)
	defer cancel()
	if err := s.client.Call(callCtx, s.cdpSessID, "DOM.focus", map[string]any{"backendNodeId": node.BackendID}, nil); err != nil {
		return "", fmt.Errorf("聚焦元素失败（%s）: %w", ref, err)
	}
	if err := s.client.Call(callCtx, s.cdpSessID, "Input.insertText", map[string]any{"text": text}, nil); err != nil {
		return "", err
	}
	return fmt.Sprintf("已向元素 %s 输入文本（%d 字符）", ref, len([]rune(text))), nil
}

// Scroll dispatches a mouse wheel scroll on the target page.
func (m *Manager) Scroll(ctx context.Context, taskID, sessionID string, deltaY int) (string, error) {
	s, err := m.getSession(sessionID)
	if err != nil {
		return "", err
	}
	if err := m.authorize(ctx, taskID, browserpolicy.OpScroll, s.snapshotInfo().toPolicyTarget(), "", ""); err != nil {
		return "", err
	}
	callCtx, cancel := withDefaultTimeout(ctx)
	defer cancel()
	if err := s.client.Call(callCtx, s.cdpSessID, "Input.dispatchMouseEvent", map[string]any{
		"type":   "mouseWheel",
		"x":      200,
		"y":      200,
		"deltaX": 0,
		"deltaY": deltaY,
	}, nil); err != nil {
		return "", err
	}
	return fmt.Sprintf("已滚动页面（deltaY=%d）", deltaY), nil
}

// KeyPress sends a keyboard key down/up event.
func (m *Manager) KeyPress(ctx context.Context, taskID, sessionID, key string) (string, error) {
	s, err := m.getSession(sessionID)
	if err != nil {
		return "", err
	}
	if err := m.authorize(ctx, taskID, browserpolicy.OpKeyPress, s.snapshotInfo().toPolicyTarget(), "", ""); err != nil {
		return "", err
	}
	callCtx, cancel := withDefaultTimeout(ctx)
	defer cancel()
	for _, typ := range []string{"keyDown", "keyUp"} {
		if err := s.client.Call(callCtx, s.cdpSessID, "Input.dispatchKeyEvent", map[string]any{
			"type": typ,
			"key":  key,
		}, nil); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("已发送按键 %s", key), nil
}

// Screenshot captures a PNG screenshot of the target page.
func (m *Manager) Screenshot(ctx context.Context, taskID, sessionID string, fullPage bool) (*ScreenshotResult, error) {
	s, err := m.getSession(sessionID)
	if err != nil {
		return nil, err
	}
	if err := m.authorize(ctx, taskID, browserpolicy.OpScreenshot, s.snapshotInfo().toPolicyTarget(), "", ""); err != nil {
		return nil, err
	}
	callCtx, cancel := withDefaultTimeout(ctx)
	defer cancel()
	var res struct {
		Data string `json:"data"`
	}
	params := map[string]any{"format": "png", "captureBeyondViewport": fullPage}
	if err := s.client.Call(callCtx, s.cdpSessID, "Page.captureScreenshot", params, &res); err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(res.Data)
	if err != nil {
		return nil, fmt.Errorf("解码页面截图失败: %w", err)
	}
	w, h := 0, 0
	if cfg, err := png.DecodeConfig(bytes.NewReader(raw)); err == nil {
		w, h = cfg.Width, cfg.Height
	}
	return &ScreenshotResult{
		PNG:        raw,
		Width:      w,
		Height:     h,
		CapturedAt: time.Now().UTC(),
	}, nil
}

// ConsoleEntries returns recent console logs and runtime exceptions.
func (m *Manager) ConsoleEntries(ctx context.Context, taskID, sessionID string, limit int) ([]ConsoleEntry, error) {
	s, err := m.getSession(sessionID)
	if err != nil {
		return nil, err
	}
	if err := m.authorize(ctx, taskID, browserpolicy.OpConsole, s.snapshotInfo().toPolicyTarget(), "", ""); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit <= 0 || limit > len(s.console) {
		limit = len(s.console)
	}
	out := make([]ConsoleEntry, limit)
	copy(out, s.console[len(s.console)-limit:])
	return out, nil
}

// NetworkFailures returns recent failed network requests.
func (m *Manager) NetworkFailures(ctx context.Context, taskID, sessionID string, limit int) ([]NetworkFailure, error) {
	s, err := m.getSession(sessionID)
	if err != nil {
		return nil, err
	}
	if err := m.authorize(ctx, taskID, browserpolicy.OpNetwork, s.snapshotInfo().toPolicyTarget(), "", ""); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit <= 0 || limit > len(s.netFails) {
		limit = len(s.netFails)
	}
	out := make([]NetworkFailure, limit)
	copy(out, s.netFails[len(s.netFails)-limit:])
	return out, nil
}

// Evaluate runs a JS expression in Browser, Electron, or Node.js V8 Inspector.
// Policy always requires explicit L3/L4 approval before execution.
func (m *Manager) Evaluate(ctx context.Context, taskID, sessionID, expression string, awaitPromise bool) (*EvalResult, error) {
	s, err := m.getSession(sessionID)
	if err != nil {
		return nil, err
	}
	if err := m.authorize(ctx, taskID, browserpolicy.OpEvaluate, s.snapshotInfo().toPolicyTarget(), "", expression); err != nil {
		return nil, err
	}
	callCtx, cancel := withDefaultTimeout(ctx)
	defer cancel()
	var res struct {
		Result struct {
			Type        string `json:"type"`
			Value       any    `json:"value"`
			Description string `json:"description"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := s.client.Call(callCtx, s.cdpSessID, "Runtime.evaluate", map[string]any{
		"expression":    expression,
		"awaitPromise":  awaitPromise,
		"returnByValue": true,
	}, &res); err != nil {
		return nil, err
	}
	out := &EvalResult{
		Type:        res.Result.Type,
		Value:       res.Result.Value,
		Description: res.Result.Description,
	}
	if res.ExceptionDetails != nil {
		out.IsException = true
		out.Exception = res.ExceptionDetails.Text
	}
	return out, nil
}

func (s *sessionState) snapshotInfo() SessionInfo {
	s.mu.RLock()
	info := s.info
	s.mu.RUnlock()
	return info
}

func (m *Manager) authorize(ctx context.Context, taskID string, kind browserpolicy.OperationKind, target browserpolicy.Target, text, expr string) error {
	op := browserpolicy.Operation{
		TaskID:     taskID,
		Kind:       kind,
		Target:     target,
		Text:       text,
		Expression: expr,
	}
	dec := m.gate.Submit(ctx, op)
	if dec.Action != policy.ActionAllow {
		return &PolicyBlockedError{Decision: dec}
	}
	prep := m.gate.Prepare(ctx, op)
	if prep.Action != policy.ActionAllow {
		return &PolicyBlockedError{Decision: prep}
	}
	return nil
}

func (m *Manager) registerSession(taskID string, ep cdp.Endpoint, target cdp.TargetInfo, kind cdp.TargetKind, client cdp.Client, cdpSessID string, proc *exec.Cmd, tempDir string, dailyProf bool) SessionInfo {
	m.mu.Lock()
	m.counter++
	sid := fmt.Sprintf("bs-%d", m.counter)
	info := SessionInfo{
		SessionID:   sid,
		TaskID:      strings.TrimSpace(taskID),
		Endpoint:    ep.BaseURL,
		IsLoopback:  ep.IsLoopback,
		TargetID:    target.ID,
		TargetKind:  kind,
		Title:       target.Title,
		URL:         target.URL,
		DailyProf:   dailyProf,
		ManagedProc: proc != nil,
		CreatedAt:   time.Now().UTC(),
	}
	sub := client.Subscribe(cdpSessID, "*", 128)
	s := &sessionState{
		info:        info,
		client:      client,
		cdpSessID:   cdpSessID,
		sub:         sub,
		proc:        proc,
		tempDir:     tempDir,
		stopCollect: make(chan struct{}),
		refs:        make(map[string]SnapshotNode),
	}
	m.sessions[sid] = s
	m.mu.Unlock()

	// Best-effort enable Runtime / Network / Page domains depending on target kind.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = client.Call(ctx, cdpSessID, "Runtime.enable", nil, nil)
		if kind != cdp.TargetNode {
			_ = client.Call(ctx, cdpSessID, "Page.enable", nil, nil)
			_ = client.Call(ctx, cdpSessID, "Network.enable", nil, nil)
		}
	}()
	go s.collectEvents()
	return info
}

func (s *sessionState) collectEvents() {
	for {
		select {
		case <-s.stopCollect:
			return
		case ev, ok := <-s.sub.Events:
			if !ok {
				return
			}
			s.handleEvent(ev)
		}
	}
}

func (s *sessionState) handleEvent(ev cdp.Event) {
	switch ev.Method {
	case "Runtime.consoleAPICalled":
		var p struct {
			Type string `json:"type"`
			Args []struct {
				Value       any    `json:"value"`
				Description string `json:"description"`
			} `json:"args"`
		}
		if json.Unmarshal(ev.Params, &p) == nil {
			parts := make([]string, 0, len(p.Args))
			for _, a := range p.Args {
				if a.Value != nil {
					parts = append(parts, fmt.Sprint(a.Value))
				} else if a.Description != "" {
					parts = append(parts, a.Description)
				}
			}
			s.pushConsole(ConsoleEntry{
				Level:     p.Type,
				Text:      strings.Join(parts, " "),
				Timestamp: time.Now().UTC(),
			})
		}
	case "Runtime.exceptionThrown":
		var p struct {
			ExceptionDetails struct {
				Text string `json:"text"`
			} `json:"exceptionDetails"`
		}
		if json.Unmarshal(ev.Params, &p) == nil {
			s.pushConsole(ConsoleEntry{
				Level:     "exception",
				Text:      p.ExceptionDetails.Text,
				Timestamp: time.Now().UTC(),
			})
		}
	case "Network.loadingFailed":
		var p struct {
			RequestID string `json:"requestId"`
			ErrorText string `json:"errorText"`
		}
		if json.Unmarshal(ev.Params, &p) == nil {
			s.pushNetFail(NetworkFailure{
				RequestID: p.RequestID,
				ErrorText: p.ErrorText,
				Timestamp: time.Now().UTC(),
			})
		}
	case "Network.responseReceived":
		var p struct {
			RequestID string `json:"requestId"`
			Response  struct {
				URL    string `json:"url"`
				Status int    `json:"status"`
			} `json:"response"`
		}
		if json.Unmarshal(ev.Params, &p) == nil && p.Response.Status >= 400 {
			s.pushNetFail(NetworkFailure{
				RequestID: p.RequestID,
				URL:       p.Response.URL,
				Status:    p.Response.Status,
				Timestamp: time.Now().UTC(),
			})
		}
	}
}

func (s *sessionState) pushConsole(entry ConsoleEntry) {
	s.mu.Lock()
	s.console = append(s.console, entry)
	if len(s.console) > maxConsoleEntries {
		s.console = s.console[len(s.console)-maxConsoleEntries:]
	}
	s.mu.Unlock()
}

func (s *sessionState) pushNetFail(entry NetworkFailure) {
	s.mu.Lock()
	s.netFails = append(s.netFails, entry)
	if len(s.netFails) > maxNetworkFailures {
		s.netFails = s.netFails[len(s.netFails)-maxNetworkFailures:]
	}
	s.mu.Unlock()
}

func (s *sessionState) close() {
	s.closeOnce.Do(func() {
		close(s.stopCollect)
		if s.sub != nil {
			s.sub.Close()
		}
		if s.client != nil {
			_ = s.client.Close()
		}
		if s.proc != nil && s.proc.Process != nil {
			_ = s.proc.Process.Kill()
			_, _ = s.proc.Process.Wait()
		}
		if s.tempDir != "" {
			_ = os.RemoveAll(s.tempDir)
		}
	})
}

func (m *Manager) getSession(sessionID string) (*sessionState, error) {
	m.mu.RLock()
	s, ok := m.sessions[strings.TrimSpace(sessionID)]
	m.mu.RUnlock()
	if !ok {
		return nil, ErrSessionNotFound
	}
	return s, nil
}

func (m *Manager) lookupRef(sessionID, ref string) (*sessionState, SnapshotNode, error) {
	s, err := m.getSession(sessionID)
	if err != nil {
		return nil, SnapshotNode{}, err
	}
	s.mu.RLock()
	node, ok := s.refs[strings.TrimSpace(ref)]
	s.mu.RUnlock()
	if !ok {
		return nil, SnapshotNode{}, ErrRefStale
	}
	return s, node, nil
}

func pickTarget(targets []cdp.TargetInfo, wantedID string) (cdp.TargetInfo, bool) {
	if id := strings.TrimSpace(wantedID); id != "" {
		for _, t := range targets {
			if t.ID == id {
				return t, true
			}
		}
		return cdp.TargetInfo{}, false
	}
	for _, t := range targets {
		if t.Kind == cdp.TargetBrowser || t.Kind == cdp.TargetElectron || t.Kind == cdp.TargetNode {
			return t, true
		}
	}
	if len(targets) > 0 {
		return targets[0], true
	}
	return cdp.TargetInfo{}, false
}

func withDefaultTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		return context.WithTimeout(context.Background(), defaultCallTimeout)
	}
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, defaultCallTimeout)
}

func fmtString(v any) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}
