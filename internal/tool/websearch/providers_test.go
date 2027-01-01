package websearch

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSearchAnySearchParsesResults(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Fatalf("AnySearch must use POST, got %s", r.Method)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["query"] != "2026 河南 高考 分数线" || body["max_results"] != float64(2) {
			t.Fatalf("unexpected AnySearch body: %+v", body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":{"results":[{"title":"2026河南高考分数线公布","url":"https://example.com/any1","snippet":"河南2026年高考分数线：历史类459分，物理类419分。"},{"title":"河南高考分数线汇总","url":"https://example.com/any2","snippet":"各批次分数线汇总"},{"title":"should be truncated","url":"https://example.com/any3"}]}}`))
	}))
	defer server.Close()
	adapter := &Adapter{client: server.Client(), anysearchEndpoint: server.URL}

	result, err := adapter.Execute(context.Background(), json.RawMessage(`{"query":"2026 河南 高考 分数线","engine":"anysearch","max_results":2}`))
	if err != nil {
		t.Fatal(err)
	}
	if !result.Success || result.Data["engine"] != "anysearch" {
		t.Fatalf("unexpected AnySearch result: %+v", result)
	}
	if !strings.Contains(result.Output, "2 条结果（anysearch）") || !strings.Contains(result.Output, "物理类419分") || strings.Contains(result.Output, "any3") {
		t.Fatalf("unexpected AnySearch output: %s", result.Output)
	}
}

func TestSearchExaMCPParsesSSE(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		params, _ := body["params"].(map[string]any)
		if body["method"] != "tools/call" || params["name"] != "web_search_exa" {
			t.Fatalf("unexpected Exa MCP request: %+v", body)
		}
		args, _ := params["arguments"].(map[string]any)
		if args["query"] != "2026年河南高考分数线" || args["numResults"] != float64(3) {
			t.Fatalf("unexpected Exa MCP arguments: %+v", args)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"content\":[{\"type\":\"text\",\"text\":\"Title: 2026年河南高考分数线公布\\nURL: https://example.com/exa\\nPublished: 2026-06-25\\nHighlights:\\n河南2026年高考分数线公布，历史类459分，物理类419分。\"}]}}\n\n"))
	}))
	defer server.Close()
	adapter := &Adapter{client: server.Client(), exaMCPEndpoint: server.URL}

	result, err := adapter.Execute(context.Background(), json.RawMessage(`{"query":"2026年河南高考分数线","engine":"exa","max_results":3}`))
	if err != nil {
		t.Fatal(err)
	}
	if !result.Success || result.Data["engine"] != "exa" {
		t.Fatalf("unexpected Exa result: %+v", result)
	}
	for _, want := range []string{"2026年河南高考分数线公布", "https://example.com/exa", "历史类459分"} {
		if !strings.Contains(result.Output, want) {
			t.Fatalf("Exa output missing %q: %s", want, result.Output)
		}
	}
}

func TestSearchKeenableMCPParsesPrefixedText(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		params, _ := body["params"].(map[string]any)
		if params["name"] != "search_web_pages" {
			t.Fatalf("unexpected Keenable tool: %+v", params)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"[srh_abc1] Title: 河南2026年高考分数线公布\n[srh_abc1] URL: https://example.com/keenable\n[srh_abc1] Published: 2026-06-25\n[srh_abc1] Snippets:\n河南2026年高考分数线公布，历史类459分，物理类419分。"}]}}`))
	}))
	defer server.Close()
	adapter := &Adapter{client: server.Client(), keenableMCPEndpoint: server.URL}

	result, err := adapter.Execute(context.Background(), json.RawMessage(`{"query":"2026年河南高考分数线","engine":"keenable","max_results":3}`))
	if err != nil {
		t.Fatal(err)
	}
	if !result.Success || result.Data["engine"] != "keenable" {
		t.Fatalf("unexpected Keenable result: %+v", result)
	}
	for _, want := range []string{"河南2026年高考分数线公布", "https://example.com/keenable", "历史类459分"} {
		if !strings.Contains(result.Output, want) {
			t.Fatalf("Keenable output missing %q: %s", want, result.Output)
		}
	}
}

func TestSearchFirecrawlParsesResults(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["query"] != "2026年河南高考分数线" || body["limit"] != float64(3) {
			t.Fatalf("unexpected Firecrawl body: %+v", body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"data":{"web":[{"title":"2026年河南高考分数线公布","url":"https://example.com/fc","description":"河南2026年高考分数线公布，历史类459分，物理类419分。"}]}}`))
	}))
	defer server.Close()
	adapter := &Adapter{client: server.Client(), firecrawlEndpoint: server.URL}

	result, err := adapter.Execute(context.Background(), json.RawMessage(`{"query":"2026年河南高考分数线","engine":"firecrawl","max_results":3}`))
	if err != nil {
		t.Fatal(err)
	}
	if !result.Success || result.Data["engine"] != "firecrawl" {
		t.Fatalf("unexpected Firecrawl result: %+v", result)
	}
	if !strings.Contains(result.Output, "2026年河南高考分数线公布") || !strings.Contains(result.Output, "https://example.com/fc") {
		t.Fatalf("unexpected Firecrawl output: %s", result.Output)
	}
}

func TestAutoFallbackChainOrder(t *testing.T) {
	var order []string
	fail := func(name string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			order = append(order, name)
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		}))
	}
	so := fail("so")
	defer so.Close()
	bing := fail("bing")
	defer bing.Close()
	anysearch := fail("anysearch")
	defer anysearch.Close()
	exa := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		order = append(order, "exa")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"Title: 2026年河南高考分数线公布\nURL: https://example.com/exa\nHighlights:\n河南2026年高考分数线公布，本科历史类459分，物理类419分。"}]}}`))
	}))
	defer exa.Close()
	keenable := fail("keenable")
	defer keenable.Close()
	firecrawl := fail("firecrawl")
	defer firecrawl.Close()
	ddg := fail("duckduckgo")
	defer ddg.Close()
	adapter := &Adapter{
		client:              exa.Client(),
		soEndpoint:          so.URL,
		bingEndpoint:        bing.URL,
		anysearchEndpoint:   anysearch.URL,
		exaMCPEndpoint:      exa.URL,
		keenableMCPEndpoint: keenable.URL,
		firecrawlEndpoint:   firecrawl.URL,
		ddgEndpoint:         ddg.URL,
	}

	result, err := adapter.Execute(context.Background(), json.RawMessage(`{"query":"2026年河南高考分数线","engine":"auto","max_results":5}`))
	if err != nil {
		t.Fatal(err)
	}
	if !result.Success || result.Data["engine"] != "exa" {
		t.Fatalf("expected Exa after Bing and AnySearch failed, got %+v", result)
	}
	if strings.Join(order, ",") != "so,bing,anysearch,exa" {
		t.Fatalf("unexpected fallback order: %v", order)
	}
}

func TestSearchSoParsesResults(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") != "golang http client timeout" {
			t.Fatalf("unexpected so.com query: %s", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<ul>
<li class="res-list" data-result-type="normal">
  <h3 class="res-title"><a href="https://www.so.com/link?m=abc" data-mdurl="https://www.php.cn/faq/1788181.html"><em>Golang</em> <em>HTTP Client</em> <em>Timeout</em> 实践</a></h3>
  <p class="res-desc"><span class="gray">2025年11月28日 - </span><span data-result-summary>应设置 <em>http</em>.<em>Client</em> 的 <em>Timeout</em> 控制总时长。</span></p>
</li>
<li class="res-list" data-result-type="richsum">
  <h3 class="res-title"><a href="https://www.so.com/link?m=def" data-mdurl="https://blog.csdn.net/bdss58/article/details/102177722">golang 标准库 http client 超时设置</a></h3>
  <div class="res-rich"><span class="res-list-summary" data-result-summary>cli := http.Client{Timeout: time.Second}</span></div>
</li>
</ul>`))
	}))
	defer server.Close()
	adapter := New()
	adapter.soEndpoint = server.URL

	result, err := adapter.Execute(context.Background(), json.RawMessage(`{"query":"golang http client timeout","engine":"so","max_results":5}`))
	if err != nil {
		t.Fatal(err)
	}
	if !result.Success || result.Data["engine"] != "so" {
		t.Fatalf("unexpected so.com result: %+v", result)
	}
	results := result.Data["results"].([]searchResult)
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	if results[0].URL != "https://www.php.cn/faq/1788181.html" || !strings.Contains(results[0].Snippet, "http.Client") {
		t.Fatalf("unexpected first so.com result: %+v", results[0])
	}
	if results[1].URL != "https://blog.csdn.net/bdss58/article/details/102177722" {
		t.Fatalf("unexpected second so.com result: %+v", results[1])
	}
}

func TestFirecrawlFailureWithoutMessageIsNotReportedAsNoResults(t *testing.T) {
	for _, payload := range []string{`{"success":false}`, `{"success":false,"error":""}`} {
		t.Run(payload, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(payload))
			}))
			defer server.Close()
			adapter := &Adapter{client: server.Client(), firecrawlEndpoint: server.URL}

			result, err := adapter.Execute(context.Background(), json.RawMessage(`{"query":"golang tutorial","engine":"firecrawl"}`))
			if err != nil {
				t.Fatal(err)
			}
			if result.Success || result.Data["status"] != "provider_failure" || !strings.Contains(result.Error, "success=false") {
				t.Fatalf("Firecrawl success=false must be a provider failure, got %+v", result)
			}
		})
	}
}

func TestFirecrawlSuccessfulEmptyResponseIsNoResults(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"data":{"web":[]}}`))
	}))
	defer server.Close()
	adapter := &Adapter{client: server.Client(), firecrawlEndpoint: server.URL}

	result, err := adapter.Execute(context.Background(), json.RawMessage(`{"query":"golang tutorial","engine":"firecrawl"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !result.Success || result.Data["status"] != "no_results" {
		t.Fatalf("a successful empty Firecrawl response should be no_results, got %+v", result)
	}
}

func TestProviderErrorDetailsAreBounded(t *testing.T) {
	const tail = "TAIL_MUST_NOT_BE_ECHOED"
	huge := strings.Repeat("E", 128*1024) + tail
	payloads := []struct {
		engine  string
		payload map[string]any
	}{
		{
			engine:  "anysearch",
			payload: map[string]any{"code": 500, "message": huge},
		},
		{
			engine: "exa",
			payload: map[string]any{
				"jsonrpc": "2.0", "id": 1,
				"result": map[string]any{
					"isError": true,
					"content": []map[string]any{{"type": "text", "text": huge}},
				},
			},
		},
		{
			engine:  "firecrawl",
			payload: map[string]any{"success": false, "error": huge},
		},
	}
	for _, test := range payloads {
		t.Run(test.engine, func(t *testing.T) {
			body, err := json.Marshal(test.payload)
			if err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(body)
			}))
			defer server.Close()
			adapter := &Adapter{
				client:              server.Client(),
				anysearchEndpoint:   server.URL,
				exaMCPEndpoint:      server.URL,
				keenableMCPEndpoint: server.URL,
				firecrawlEndpoint:   server.URL,
			}
			raw, _ := json.Marshal(map[string]any{"query": "golang tutorial", "engine": test.engine})
			result, err := adapter.Execute(context.Background(), raw)
			if err != nil {
				t.Fatal(err)
			}
			if result.Success || result.Error == "" {
				t.Fatalf("expected a provider failure, got %+v", result)
			}
			if len([]rune(result.Error)) > 2000 || strings.Contains(result.Error, tail) {
				t.Fatalf("ToolResult.Error is not bounded: len=%d", len([]rune(result.Error)))
			}
			failures, ok := result.Data["errors"].([]string)
			if !ok || len(failures) == 0 {
				t.Fatalf("missing structured errors: %+v", result.Data)
			}
			for _, failure := range failures {
				if len([]rune(failure)) > 400 || strings.Contains(failure, tail) {
					t.Fatalf("structured error is not bounded: len=%d value=%q", len([]rune(failure)), failure)
				}
			}
		})
	}
}
