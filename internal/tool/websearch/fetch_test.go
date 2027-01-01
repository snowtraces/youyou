package websearch

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/snowtraces/youyou/pkg/types"
)

func fetch(t *testing.T, fetcher *Fetcher, input any) *types.ToolResult {
	t.Helper()
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	result, err := fetcher.Execute(context.Background(), raw)
	if err != nil {
		t.Fatalf("web.fetch returned Go error: %v", err)
	}
	if result == nil {
		t.Fatal("web.fetch returned nil result")
	}
	return result
}

func TestFetcherExtractsReadableTextAndLinks(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/page":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!DOCTYPE html><html><head><title>2024年国民经济和社会发展统计公报</title><style>.hidden{display:none}</style></head><body>
<nav><a href="/menu">导航菜单</a></nav>
<div class="detail"><h1>2024年国民经济和社会发展统计公报</h1>
<p>年末全国人口&nbsp;140828 万人，比上年末减少 139 万人。</p>
<table><tr><th>指标</th><th>数值</th></tr><tr><td>出生人口</td><td>954 万人</td></tr></table>
<a href="/2024">2024年</a> <a href="/2024#top">重复链接</a></div>
<script>window.evil = "should not appear";</script><footer>版权所有</footer></body></html>`))
		case "/2024":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><head><title>inner</title></head><body><p>年度正文内页</p></body></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	fetcher := NewFetcher()
	fetcher.skipHostCheck = true

	result := fetch(t, fetcher, map[string]any{"url": server.URL + "/page"})
	if !result.Success {
		t.Fatalf("fetch failed: %+v", result)
	}
	for _, want := range []string{"140828", "954 万人", "2024年", "年末全国人口", "2024年国民经济和社会发展统计公报"} {
		if !strings.Contains(result.Output, want) {
			t.Fatalf("output missing %q: %s", want, result.Output)
		}
	}
	for _, unwanted := range []string{"导航菜单", "版权所有", "should not appear", "display:none"} {
		if strings.Contains(result.Output, unwanted) {
			t.Fatalf("output should not contain %q: %s", unwanted, result.Output)
		}
	}
	links, _ := result.Data["links"].([]fetchedLink)
	if len(links) != 1 || links[0].URL != server.URL+"/2024" || links[0].Text != "2024年" {
		t.Fatalf("expected one absolute, deduplicated page link, got %+v", result.Data["links"])
	}
	if result.Metadata["untrusted"] != true || result.Metadata["content_kind"] != "web-page-content" {
		t.Fatalf("page content must be marked untrusted: %+v", result.Metadata)
	}
	if result.Data["truncated"] != false || result.Data["title"] != "2024年国民经济和社会发展统计公报" {
		t.Fatalf("unexpected metadata: %+v", result.Data)
	}

	// The link returned by web.fetch can be fetched directly in the next step.
	next := fetch(t, fetcher, map[string]any{"url": links[0].URL})
	if !next.Success || !strings.Contains(next.Output, "年度正文内页") {
		t.Fatalf("follow-up fetch failed: %+v", next)
	}
}

func TestFetcherTruncatesLongContentByRunes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html><body><p>" + strings.Repeat("人口数据", 600) + "</p></body></html>"))
	}))
	defer server.Close()
	fetcher := NewFetcher()
	fetcher.skipHostCheck = true
	result := fetch(t, fetcher, map[string]any{"url": server.URL, "max_chars": 1000})
	if !result.Success || result.Data["truncated"] != true {
		t.Fatalf("expected truncated success: %+v", result)
	}
	content, _ := result.Data["content"].(string)
	if runes := []rune(strings.TrimSuffix(content, "…")); len(runes) != 1000 {
		t.Fatalf("expected 1000 content runes, got %d", len(runes))
	}
	if !strings.Contains(result.Output, "已截断") {
		t.Fatalf("output should announce truncation: %s", result.Output)
	}
}

func TestFetcherReportsStatusTypeAndAddressFailures(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/pdf":
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write([]byte("%PDF-1.7"))
		case "/empty":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<html><body><script>only script</script></body></html>"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	fetcher := NewFetcher()
	fetcher.skipHostCheck = true

	pdf := fetch(t, fetcher, map[string]any{"url": server.URL + "/pdf"})
	if pdf.Success || !strings.Contains(pdf.Error, "暂不支持") {
		t.Fatalf("pdf should be rejected with an explicit reason: %+v", pdf)
	}
	notFound := fetch(t, fetcher, map[string]any{"url": server.URL + "/missing"})
	if notFound.Success || !strings.Contains(notFound.Error, "HTTP 404") {
		t.Fatalf("404 should not look like a successful read: %+v", notFound)
	}
	empty := fetch(t, fetcher, map[string]any{"url": server.URL + "/empty"})
	if empty.Success || !strings.Contains(empty.Error, "没有可提取的正文") {
		t.Fatalf("script-only page should be rejected explicitly: %+v", empty)
	}
	fileURL := fetch(t, fetcher, map[string]any{"url": "file:///C:/Windows/win.ini"})
	if fileURL.Success || !strings.Contains(fileURL.Error, "http(s)") {
		t.Fatalf("non-http scheme should be rejected: %+v", fileURL)
	}

	strict := NewFetcher()
	private := fetch(t, strict, map[string]any{"url": server.URL})
	if private.Success || !strings.Contains(private.Error, "本机或内网") {
		t.Fatalf("loopback target must be rejected by default: %+v", private)
	}
}

func TestFetcherRetries403WithEnhancedHeaders(t *testing.T) {
	var attempts int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if strings.Contains(r.UserAgent(), "YOUYOU/") {
			t.Errorf("User-Agent must not expose bot token: %q", r.UserAgent())
		}
		if r.Header.Get("Referer") == "" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("forbidden"))
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html><head><title>重试成功</title></head><body><p>成功绕过基础请求头限制</p></body></html>"))
	}))
	defer server.Close()

	fetcher := NewFetcher()
	fetcher.skipHostCheck = true
	result := fetch(t, fetcher, map[string]any{"url": server.URL})
	if !result.Success || !strings.Contains(result.Output, "成功绕过基础请求头限制") {
		t.Fatalf("expected 403 retry to succeed, got %+v", result)
	}
	if attempts != 2 {
		t.Fatalf("expected 2 attempts, got %d", attempts)
	}
}

func TestFetcherUsesConfiguredProxy(t *testing.T) {
	var proxyHit bool
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHit = true
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html><head><title>代理页面</title></head><body><p>通过代理读取成功</p></body></html>"))
	}))
	defer proxy.Close()

	proxyURL, err := url.Parse(proxy.URL)
	if err != nil {
		t.Fatal(err)
	}
	fetcher := NewFetcher()
	fetcher.proxyFunc = func(_ *http.Request) (*url.URL, error) {
		return proxyURL, nil
	}
	fetcher.proxyClient = fetcher.newProxyClient()

	result := fetch(t, fetcher, map[string]any{"url": "http://example.com/test"})
	if !proxyHit {
		t.Fatalf("expected request to go through configured proxy")
	}
	if !result.Success || !strings.Contains(result.Output, "通过代理读取成功") {
		t.Fatalf("expected proxy fetch to succeed, got %+v", result)
	}

	// Even with a proxy configured, explicit localhost targets remain blocked.
	local := fetch(t, fetcher, map[string]any{"url": "http://127.0.0.1:8080/secret"})
	if local.Success || !strings.Contains(local.Error, "本机或内网") {
		t.Fatalf("loopback target must stay blocked even via proxy: %+v", local)
	}
}
