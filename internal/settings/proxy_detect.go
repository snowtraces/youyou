package settings

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/snowtraces/youyou/pkg/types"
)

type proxyProbeCandidate struct {
	Port   int
	Scheme string
	Label  string
}

var commonLocalProxyCandidates = []proxyProbeCandidate{
	{Port: 7897, Scheme: "http", Label: "Clash Verge Rev (HTTP)"},
	{Port: 7890, Scheme: "http", Label: "Clash / Clash for Windows (HTTP)"},
	{Port: 7891, Scheme: "socks5", Label: "Clash (SOCKS5)"},
	{Port: 10809, Scheme: "http", Label: "v2rayN (HTTP)"},
	{Port: 10808, Scheme: "socks5", Label: "v2rayN (SOCKS5)"},
	{Port: 1080, Scheme: "socks5", Label: "Shadowsocks / SOCKS5"},
	{Port: 2080, Scheme: "http", Label: "NekoBox / Sing-box (HTTP)"},
	{Port: 2081, Scheme: "socks5", Label: "NekoBox (SOCKS5)"},
	{Port: 1087, Scheme: "http", Label: "ShadowsocksX-NG (HTTP)"},
	{Port: 6152, Scheme: "http", Label: "Surge (HTTP)"},
	{Port: 8888, Scheme: "http", Label: "Charles / Fiddler (HTTP)"},
	{Port: 8080, Scheme: "http", Label: "常见本地 HTTP 代理"},
}

// DetectLocalProxies probes environment variables, OS proxy settings, and
// common local proxy software ports on 127.0.0.1.
func DetectLocalProxies() []types.DetectedProxy {
	return detectLocalProxies(commonLocalProxyCandidates, 180*time.Millisecond, detectSystemProxies, detectProcessProxies)
}

func detectLocalProxies(
	candidates []proxyProbeCandidate,
	timeout time.Duration,
	systemProbe func() []types.DetectedProxy,
	processProbe func() []types.DetectedProxy,
) []types.DetectedProxy {
	results := make([]types.DetectedProxy, 0, 4)
	seen := make(map[string]bool)
	add := func(item types.DetectedProxy) {
		norm, err := validateProxy(item.URL)
		if err != nil || norm == "" {
			return
		}
		key := strings.ToLower(norm)
		if seen[key] {
			return
		}
		seen[key] = true
		item.URL = norm
		if item.Scheme == "" {
			if parsed, parseErr := url.Parse(norm); parseErr == nil {
				item.Scheme = strings.ToLower(parsed.Scheme)
			}
		}
		results = append(results, item)
	}

	// 1. OS system proxy (Windows Internet Settings on Windows; empty elsewhere).
	if systemProbe != nil {
		for _, sysItem := range systemProbe() {
			add(sysItem)
		}
	}

	// 2. Environment variables.
	for _, envKey := range []string{"HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY", "https_proxy", "http_proxy", "all_proxy"} {
		raw := strings.TrimSpace(os.Getenv(envKey))
		if raw == "" {
			continue
		}
		add(types.DetectedProxy{
			URL:    raw,
			Label:  fmt.Sprintf("环境变量 %s", envKey),
			Source: "env",
		})
	}

	// 3. Running proxy processes and their actual listening ports (catches custom
	// ports and avoids false positives from unrelated servers on 8080/8888).
	var processItems []types.DetectedProxy
	if processProbe != nil {
		processItems = processProbe()
	}
	for _, procItem := range processItems {
		add(procItem)
	}
	if len(processItems) > 0 {
		return results
	}

	// 4. Fallback: concurrent TCP port probe on loopback when process
	// inspection is unavailable or found no matching proxy process.
	found := make([]*types.DetectedProxy, len(candidates))
	var wg sync.WaitGroup
	for i, c := range candidates {
		wg.Add(1)
		go func(idx int, cand proxyProbeCandidate) {
			defer wg.Done()
			addr := fmt.Sprintf("127.0.0.1:%d", cand.Port)
			conn, err := net.DialTimeout("tcp", addr, timeout)
			if err != nil {
				return
			}
			_ = conn.Close()
			item := types.DetectedProxy{
				URL:    fmt.Sprintf("%s://%s", cand.Scheme, addr),
				Label:  cand.Label,
				Source: "port",
				Scheme: cand.Scheme,
			}
			found[idx] = &item
		}(i, c)
	}
	wg.Wait()
	for _, item := range found {
		if item != nil {
			add(*item)
		}
	}
	return results
}

func parseWindowsProxyServer(raw string) []types.DetectedProxy {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if !strings.Contains(raw, "=") {
		target := raw
		if !strings.Contains(target, "://") {
			target = "http://" + target
		}
		return []types.DetectedProxy{{
			URL:    target,
			Label:  "系统代理",
			Source: "system",
		}}
	}
	var out []types.DetectedProxy
	for _, part := range strings.Split(raw, ";") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		kind := strings.ToLower(strings.TrimSpace(kv[0]))
		val := strings.TrimSpace(kv[1])
		if val == "" {
			continue
		}
		scheme := "http"
		switch kind {
		case "socks", "socks5":
			scheme = "socks5"
		case "https":
			scheme = "http"
		case "http":
			scheme = "http"
		default:
			continue
		}
		if !strings.Contains(val, "://") {
			val = scheme + "://" + val
		}
		out = append(out, types.DetectedProxy{
			URL:    val,
			Label:  fmt.Sprintf("系统代理 (%s)", strings.ToUpper(kind)),
			Source: "system",
			Scheme: scheme,
		})
	}
	return out
}

var knownProxyProcessKeywords = []string{
	"clash", "verge", "mihomo", "flclash", "stash", "nyanpasu",
	"v2ray", "xray", "sing-box", "singbox", "nekobox", "nekoray", "hiddify",
	"shadowsocks", "ss-local", "trojan", "naive",
	"surge", "proxifier", "fiddler", "charles", "mitmproxy", "privoxy", "gost", "hysteria",
}

func matchProxyProcess(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return false
	}
	for _, kw := range knownProxyProcessKeywords {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func inferProxyScheme(processName string, port int) string {
	switch port {
	case 1080, 1081, 10808, 7891, 2081:
		return "socks5"
	}
	lower := strings.ToLower(processName)
	if strings.Contains(lower, "socks") && !strings.Contains(lower, "shadowsocks") {
		return "socks5"
	}
	return "http"
}

// parseProcessListeners parses lines formatted as "ProcessName|PID|Port"
// produced by the OS listener query and returns matching proxy candidates.
func parseProcessListeners(output string) []types.DetectedProxy {
	var out []types.DetectedProxy
	seen := make(map[int]bool)
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Split(line, "|")
		if len(parts) != 3 {
			continue
		}
		procName := strings.TrimSpace(parts[0])
		pid := strings.TrimSpace(parts[1])
		if !matchProxyProcess(procName) {
			continue
		}
		var port int
		if _, err := fmt.Sscanf(strings.TrimSpace(parts[2]), "%d", &port); err != nil || port <= 0 || port > 65535 {
			continue
		}
		if seen[port] {
			continue
		}
		seen[port] = true
		scheme := inferProxyScheme(procName, port)
		out = append(out, types.DetectedProxy{
			URL:    fmt.Sprintf("%s://127.0.0.1:%d", scheme, port),
			Label:  fmt.Sprintf("%s (PID %s · :%d)", procName, pid, port),
			Source: "process",
			Scheme: scheme,
		})
	}
	return out
}
