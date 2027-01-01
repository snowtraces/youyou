package websearch

import (
	"context"
	"io"
	"math/rand"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type browserProfile struct {
	userAgent string
	secCHUA   string
	platform  string
}

// Keep UA and Client Hints mutually consistent within a single session.
var browserProfiles = []browserProfile{
	{
		userAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
		secCHUA:   `"Google Chrome";v="131", "Chromium";v="131", "Not_A Brand";v="24"`,
		platform:  `"Windows"`,
	},
	{
		userAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0",
		secCHUA:   `"Microsoft Edge";v="131", "Chromium";v="131", "Not_A Brand";v="24"`,
		platform:  `"Windows"`,
	},
	{
		userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
		secCHUA:   `"Google Chrome";v="131", "Chromium";v="131", "Not_A Brand";v="24"`,
		platform:  `"macOS"`,
	},
}

const (
	sessionWarmupTimeout = 2500 * time.Millisecond
	sessionWarmupMaxRead = 128 << 10
)

func pickBrowserProfile() browserProfile {
	return browserProfiles[rand.Intn(len(browserProfiles))]
}

func newBrowserTransport(proxyFn func(*http.Request) (*url.URL, error)) *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if proxyFn != nil {
		transport.Proxy = proxyFn
	}
	transport.ForceAttemptHTTP2 = true
	transport.MaxIdleConns = 32
	transport.MaxIdleConnsPerHost = 8
	transport.IdleConnTimeout = 90 * time.Second
	transport.TLSHandshakeTimeout = 10 * time.Second
	return transport
}

func (a *Adapter) browserProfile() browserProfile {
	a.mu.RLock()
	profile := a.profile
	a.mu.RUnlock()
	if profile.userAgent == "" {
		return browserProfiles[0]
	}
	return profile
}

func applyProfileHeaders(request *http.Request, profile browserProfile, accept, referer, query string) {
	if profile.userAgent == "" {
		profile = browserProfiles[0]
	}
	request.Header.Set("User-Agent", profile.userAgent)
	request.Header.Set("Accept", accept)
	if hasCJK(query) {
		request.Header.Set("Accept-Language", defaultAcceptLangZH)
	} else {
		request.Header.Set("Accept-Language", defaultAcceptLangEN)
	}
	request.Header.Set("Sec-CH-UA", profile.secCHUA)
	request.Header.Set("Sec-CH-UA-Mobile", "?0")
	request.Header.Set("Sec-CH-UA-Platform", profile.platform)
	request.Header.Set("Sec-Fetch-Dest", "document")
	request.Header.Set("Sec-Fetch-Mode", "navigate")
	if referer != "" {
		request.Header.Set("Referer", referer)
		request.Header.Set("Sec-Fetch-Site", "same-origin")
	} else {
		request.Header.Set("Sec-Fetch-Site", "none")
	}
	request.Header.Set("Sec-Fetch-User", "?1")
	request.Header.Set("Upgrade-Insecure-Requests", "1")
	request.Header.Set("Priority", "u=0, i")
	request.Header.Set("Cache-Control", "max-age=0")
}

// warmUpSession visits the engine homepage once per CookieJar so redirects and
// subsequent searches carry initial session cookies (e.g. MUID/SRCHUID).
func (a *Adapter) warmUpSession(ctx context.Context, engine, rawEndpoint, query string) {
	parsed, err := url.Parse(rawEndpoint)
	if err != nil || parsed.Hostname() == "" {
		return
	}
	if !shouldWarmUpEndpoint(parsed) {
		return
	}
	homepage := parsed.Scheme + "://" + parsed.Host + "/"

	a.mu.Lock()
	if a.warmed == nil {
		a.warmed = make(map[string]bool)
	}
	if a.warmed[engine] {
		a.mu.Unlock()
		return
	}
	a.warmed[engine] = true
	profile := a.profile
	client := a.client
	a.mu.Unlock()

	if client == nil {
		return
	}
	warmCtx, cancel := context.WithTimeout(ctx, sessionWarmupTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(warmCtx, http.MethodGet, homepage, nil)
	if err != nil {
		return
	}
	applyProfileHeaders(req, profile, "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8", "", query)
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, sessionWarmupMaxRead))
	_ = resp.Body.Close()
}

func shouldWarmUpEndpoint(u *url.URL) bool {
	if u.Scheme != "https" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host != "" && host != "127.0.0.1" && host != "localhost" && host != "::1"
}
