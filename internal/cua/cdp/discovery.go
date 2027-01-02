package cdp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const defaultDiscoveryTimeout = 5 * time.Second

// DiscoveryOptions configures HTTP discovery calls (/json/version, /json/list).
type DiscoveryOptions struct {
	HTTPClient *http.Client
	Headers    http.Header
	Timeout    time.Duration
}

func (o DiscoveryOptions) client() *http.Client {
	if o.HTTPClient != nil {
		return o.HTTPClient
	}
	timeout := o.Timeout
	if timeout <= 0 {
		timeout = defaultDiscoveryTimeout
	}
	return &http.Client{Timeout: timeout}
}

// FetchVersion queries <endpoint.BaseURL>/json/version.
func FetchVersion(ctx context.Context, ep Endpoint, opts DiscoveryOptions) (*VersionInfo, error) {
	if ep.BaseURL == "" {
		return nil, fmt.Errorf("%w: 当前端点不支持 HTTP 版本发现", ErrInvalidEndpoint)
	}
	var info VersionInfo
	if err := getJSON(ctx, ep.BaseURL+"/json/version", opts, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// ListTargets queries <endpoint.BaseURL>/json/list (falling back to /json) and
// classifies each target as browser, electron, node, or other.
func ListTargets(ctx context.Context, ep Endpoint, opts DiscoveryOptions) ([]TargetInfo, error) {
	if ep.BaseURL == "" {
		return nil, fmt.Errorf("%w: 当前端点不支持 HTTP 目标发现", ErrInvalidEndpoint)
	}
	var version *VersionInfo
	if v, err := FetchVersion(ctx, ep, opts); err == nil {
		version = v
	}

	var targets []TargetInfo
	err := getJSON(ctx, ep.BaseURL+"/json/list", opts, &targets)
	if err != nil {
		if err2 := getJSON(ctx, ep.BaseURL+"/json", opts, &targets); err2 != nil {
			return nil, fmt.Errorf("读取 CDP 目标列表失败: %w", err)
		}
	}

	for i := range targets {
		targets[i].Kind = ClassifyTarget(targets[i], version)
	}
	return targets, nil
}

// ClassifyTarget infers whether a target belongs to Browser, Electron, Node.js,
// or an auxiliary target type (worker/iframe/etc.).
func ClassifyTarget(t TargetInfo, version *VersionInfo) TargetKind {
	typ := strings.ToLower(strings.TrimSpace(t.Type))
	urlLower := strings.ToLower(t.URL)
	titleLower := strings.ToLower(t.Title)
	browserLower := ""
	uaLower := ""
	if version != nil {
		browserLower = strings.ToLower(version.Browser)
		uaLower = strings.ToLower(version.UserAgent)
	}

	if typ == "node" || strings.HasPrefix(browserLower, "node.js/") ||
		(strings.Contains(strings.ToLower(t.DevToolsFrontendURL), "node.html")) ||
		strings.Contains(titleLower, "node[") {
		return TargetNode
	}

	switch typ {
	case "service_worker", "worker", "shared_worker", "iframe", "background_page":
		return TargetOther
	}

	if strings.Contains(uaLower, "electron/") ||
		strings.Contains(browserLower, "electron/") ||
		typ == "webview" ||
		strings.HasPrefix(urlLower, "vscode-file://") ||
		strings.HasPrefix(urlLower, "app://") {
		return TargetElectron
	}

	switch typ {
	case "page", "app", "browser":
		return TargetBrowser
	default:
		return TargetOther
	}
}

func getJSON(ctx context.Context, rawURL string, opts DiscoveryOptions, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	for k, vals := range opts.Headers {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	resp, err := opts.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		msg := strings.TrimSpace(string(body))
		if msg == "" {
			msg = resp.Status
		}
		return fmt.Errorf("CDP HTTP %d: %s", resp.StatusCode, msg)
	}

	return json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out)
}
