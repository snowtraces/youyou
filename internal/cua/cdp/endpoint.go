package cdp

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// NormalizeEndpoint parses a local or remote debugging endpoint string.
// Supported forms include:
//   - bare port: "9222" -> "http://127.0.0.1:9222"
//   - host:port: "localhost:9222", "192.168.1.20:9222" -> "http://<host:port>"
//   - HTTP(S) discovery URL: "http://host:port", "https://host:port"
//   - WS(S) direct URL: "ws://host:port/devtools/browser/...", "wss://..."
//
// Remote endpoints are intentionally allowed at the transport layer; callers
// should inspect Endpoint.IsLoopback for policy and auditing decisions.
func NormalizeEndpoint(raw string) (Endpoint, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return Endpoint{}, fmt.Errorf("%w: 地址为空", ErrInvalidEndpoint)
	}

	candidate := trimmed
	if !strings.Contains(candidate, "://") {
		if port, err := strconv.Atoi(candidate); err == nil && port > 0 && port <= 65535 {
			candidate = fmt.Sprintf("http://127.0.0.1:%d", port)
		} else {
			candidate = "http://" + candidate
		}
	}

	u, err := url.Parse(candidate)
	if err != nil {
		return Endpoint{}, fmt.Errorf("%w: %v", ErrInvalidEndpoint, err)
	}
	if u.Host == "" {
		return Endpoint{}, fmt.Errorf("%w: 缺少主机名", ErrInvalidEndpoint)
	}

	scheme := strings.ToLower(u.Scheme)
	ep := Endpoint{
		Raw:        trimmed,
		Scheme:     scheme,
		Host:       u.Host,
		IsLoopback: isLoopbackHost(u.Hostname()),
	}

	switch scheme {
	case "http", "https":
		u.RawQuery = ""
		u.Fragment = ""
		base := strings.TrimRight(u.String(), "/")
		// Strip common discovery suffixes if the caller pasted a full JSON path.
		for _, suffix := range []string{"/json/version", "/json/list", "/json"} {
			if strings.HasSuffix(strings.ToLower(base), suffix) {
				base = strings.TrimRight(base[:len(base)-len(suffix)], "/")
				break
			}
		}
		ep.BaseURL = base
	case "ws", "wss":
		ep.WSURL = u.String()
		httpScheme := "http"
		if scheme == "wss" {
			httpScheme = "https"
		}
		ep.BaseURL = httpScheme + "://" + u.Host
	default:
		return Endpoint{}, fmt.Errorf("%w: 不支持的协议 %q", ErrInvalidEndpoint, scheme)
	}

	return ep, nil
}

func isLoopbackHost(host string) bool {
	h := strings.TrimSpace(strings.ToLower(host))
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}
