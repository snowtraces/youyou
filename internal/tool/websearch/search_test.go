package websearch

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func TestSearchUsesBingRSS(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") != "golang" || r.URL.Query().Get("format") != "rss" {
			t.Fatalf("unexpected search query: %s", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`<rss><channel><item><title>Go &amp; More — golang guide</title><link>https://example.com/go</link><description>Fast &amp; reliable</description></item></channel></rss>`))
	}))
	defer server.Close()
	adapter := &Adapter{
		client:       server.Client(),
		bingEndpoint: server.URL,
		ddgEndpoint:  server.URL,
	}

	result, err := adapter.Execute(context.Background(), json.RawMessage(`{"query":"golang","engine":"bing","max_results":3}`))
	if err != nil {
		t.Fatal(err)
	}
	if !result.Success || !strings.Contains(result.Output, "Go & More") || !strings.Contains(result.Output, "https://example.com/go") {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestSearchFallsBackToDuckDuckGo(t *testing.T) {
	bing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer bing.Close()
	ddg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<div class="results"><div class="result"><a class="result__a" href="https://example.com/page">Example Page</a><a class="result__snippet">Useful result</a></div></div>`))
	}))
	defer ddg.Close()
	adapter := &Adapter{
		client:       ddg.Client(),
		bingEndpoint: bing.URL,
		ddgEndpoint:  ddg.URL,
	}

	result, err := adapter.Execute(context.Background(), json.RawMessage(`{"query":"example"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !result.Success || !strings.Contains(result.Output, "Example Page") {
		t.Fatalf("DuckDuckGo fallback failed: %+v", result)
	}
	data := result.Data["results"].([]searchResult)
	if len(data) != 1 || data[0].Engine != "duckduckgo" {
		t.Fatalf("unexpected result data: %+v", result.Data)
	}
}

func TestSearchReportsAllEngineFailures(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	adapter := &Adapter{
		client:       server.Client(),
		bingEndpoint: server.URL,
		ddgEndpoint:  server.URL,
	}

	result, err := adapter.Execute(context.Background(), json.RawMessage(`{"query":"example"}`))
	if err != nil {
		t.Fatal(err)
	}
	if result.Success || !strings.Contains(result.Error, "bing") || !strings.Contains(result.Error, "duckduckgo") {
		t.Fatalf("expected explicit provider errors, got %+v", result)
	}
	if result.Data["status"] != "provider_failure" {
		t.Fatalf("expected provider_failure status, got %+v", result.Data)
	}
}

func TestSearchDistinguishesNoResultsFromProviderFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<rss><channel/></rss>`))
	}))
	defer server.Close()
	adapter := &Adapter{client: server.Client(), bingEndpoint: server.URL}

	result, err := adapter.Execute(context.Background(), json.RawMessage(`{"query":"example","engine":"bing"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !result.Success || result.Data["status"] != "no_results" ||
		!strings.Contains(result.Output, "没有获得结果") || !strings.Contains(result.Output, "不代表相关信息不存在") {
		t.Fatalf("expected an explicit no-results outcome, got %+v", result)
	}
}

func TestMakeResultCleansFormattingWithoutChangingEvidence(t *testing.T) {
	result, ok := makeResult(
		"<b>Official</b>\n&nbsp; notice &amp; schedule",
		"https://example.com/notice",
		"First line\n second line",
		"bing",
	)
	if !ok {
		t.Fatal("expected a valid result")
	}
	if result.Title != "Official notice & schedule" || result.Snippet != "First line second line" {
		t.Fatalf("unexpected cleaned result: %+v", result)
	}
	if strings.Contains(formatResults([]searchResult{result}), "已核实") ||
		!strings.Contains(formatResults([]searchResult{result}), "摘要（未核实原文）") {
		t.Fatalf("search output should label snippets as unverified: %q", formatResults([]searchResult{result}))
	}

	longTitle := strings.Repeat("题", maxTitleRunes+20)
	result, ok = makeResult(longTitle, "https://example.com/notice", "", "bing")
	if !ok || len([]rune(result.Title)) != maxTitleRunes || !strings.HasSuffix(result.Title, "…") {
		t.Fatalf("long title was not safely bounded: %+v", result)
	}
}

func TestSearchDecodesDeclaredGBKResponse(t *testing.T) {
	body, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(`<div class="result"><a class="result__a" href="https://example.com/page">国务院通知</a></div>`))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=gbk")
		_, _ = w.Write(body)
	}))
	defer server.Close()
	adapter := &Adapter{client: server.Client(), ddgEndpoint: server.URL}

	result, err := adapter.Execute(context.Background(), json.RawMessage(`{"query":"国务院通知","engine":"duckduckgo"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !result.Success || !strings.Contains(result.Output, "国务院通知") {
		t.Fatalf("GBK search result was not decoded: %+v", result)
	}
}

func TestDecodeResponseUsesXMLDeclarationCharset(t *testing.T) {
	body, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(`<?xml version="1.0" encoding="GBK"?><rss><title>国务院通知</title></rss>`))
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := decodeResponse(body, "application/rss+xml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(decoded), "国务院通知") {
		t.Fatalf("XML declaration charset was not honored: %q", decoded)
	}
}

func TestSearchHonorsContextCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(100 * time.Millisecond)
		_, _ = w.Write([]byte(`<rss><channel/></rss>`))
	}))
	defer server.Close()
	adapter := &Adapter{client: server.Client(), bingEndpoint: server.URL, ddgEndpoint: server.URL}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	result, err := adapter.Execute(ctx, json.RawMessage(`{"query":"example","engine":"bing"}`))
	if err != nil {
		t.Fatal(err)
	}
	if result.Success || !strings.Contains(result.Error, "取消") {
		t.Fatalf("expected cancellation error, got %+v", result)
	}
}
