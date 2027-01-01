package websearch

import (
	"net/http"
	"net/url"
	"strings"
)

// NewProxyFunc returns a proxy selector for HTTP transports. When rawProxy is
// empty it falls back to http.ProxyFromEnvironment; otherwise it routes
// matching requests through rawProxy while honoring comma-separated noProxy
// entries (exact host, host:port, suffix like ".example.com", or "*").
func NewProxyFunc(rawProxy, noProxy string) func(*http.Request) (*url.URL, error) {
	trimmed := strings.TrimSpace(rawProxy)
	if trimmed == "" {
		return http.ProxyFromEnvironment
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Hostname() == "" {
		return http.ProxyFromEnvironment
	}
	rules := parseNoProxy(noProxy)
	return func(req *http.Request) (*url.URL, error) {
		if req == nil || req.URL == nil {
			return nil, nil
		}
		if shouldBypassProxy(req.URL, rules) {
			return nil, nil
		}
		return parsed, nil
	}
}

func parseNoProxy(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	rules := make([]string, 0, len(parts))
	for _, part := range parts {
		item := strings.ToLower(strings.TrimSpace(part))
		if item != "" {
			rules = append(rules, item)
		}
	}
	return rules
}

func shouldBypassProxy(target *url.URL, rules []string) bool {
	if len(rules) == 0 || target == nil {
		return false
	}
	host := strings.ToLower(target.Hostname())
	hostPort := strings.ToLower(target.Host)
	for _, rule := range rules {
		if rule == "*" {
			return true
		}
		if rule == host || rule == hostPort {
			return true
		}
		if strings.HasPrefix(rule, ".") && (host == strings.TrimPrefix(rule, ".") || strings.HasSuffix(host, rule)) {
			return true
		}
		if strings.HasSuffix(host, "."+rule) {
			return true
		}
	}
	return false
}
