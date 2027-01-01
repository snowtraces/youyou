package websearch

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSearchRetriesBingWithShortQueryWhenResultsAreIrrelevant(t *testing.T) {
	const original = "2026年河南高考分数线 各批次录取控制分数线"
	const simplified = "2026年河南高考分数线"
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query().Get("q")
		seen = append(seen, query)
		w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
		switch query {
		case original:
			_, _ = w.Write([]byte(`<rss><channel><item><title>2026年大事、要事、重要节日一览表</title><link>https://example.com/calendar</link><description>2026年日历与节假日安排</description></item></channel></rss>`))
		case simplified:
			_, _ = w.Write([]byte(`<rss><channel><item><title>2026年河南高考录取分数线一览表</title><link>https://example.com/henan</link><description>各批次录取控制分数线与本科专科分数线</description></item></channel></rss>`))
		default:
			t.Errorf("unexpected Bing query: %q", query)
		}
	}))
	defer server.Close()
	adapter := &Adapter{client: server.Client(), bingEndpoint: server.URL, ddgEndpoint: server.URL}

	result, err := adapter.Execute(context.Background(), json.RawMessage(`{"query":"`+original+`","engine":"bing","max_results":10}`))
	if err != nil {
		t.Fatal(err)
	}
	if !result.Success {
		t.Fatalf("expected relevant fallback results, got %+v", result)
	}
	if len(seen) != 2 || seen[0] != original || seen[1] != simplified {
		t.Fatalf("expected original query once then simplified Bing query, got %q", seen)
	}
	for _, want := range []string{"2026年河南高考录取分数线一览表", "查询：" + simplified, "已自动简化检索词"} {
		if !strings.Contains(result.Output, want) {
			t.Fatalf("search output missing %q: %s", want, result.Output)
		}
	}
	if strings.Contains(result.Output, "2026年大事") {
		t.Fatalf("stale unrelated results leaked into output: %s", result.Output)
	}
	if result.Data["query"] != simplified || result.Data["requested_query"] != original || result.Data["query_simplified"] != true {
		t.Fatalf("unexpected query metadata: %+v", result.Data)
	}
}

func TestSearchSimplifiesBingImmediatelyWithoutSameQueryRetries(t *testing.T) {
	const original = "2026年河南高考分数线 各批次录取控制分数线"
	const simplified = "2026年河南高考分数线"
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query().Get("q")
		seen = append(seen, query)
		w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
		if query == original {
			_, _ = w.Write([]byte(`<rss><channel><item><title>2026年大事、要事、重要节日一览表</title><link>https://example.com/calendar</link><description>2026年日历与节假日安排</description></item></channel></rss>`))
			return
		}
		_, _ = w.Write([]byte(`<rss><channel><item><title>2026年河南高考分数线公布</title><link>https://example.com/henan</link><description>各批次录取控制分数线与本科专科分数线</description></item></channel></rss>`))
	}))
	defer server.Close()
	adapter := &Adapter{client: server.Client(), bingEndpoint: server.URL, ddgEndpoint: server.URL}

	result, err := adapter.Execute(context.Background(), json.RawMessage(`{"query":"`+original+`","engine":"bing","max_results":10}`))
	if err != nil {
		t.Fatal(err)
	}
	if !result.Success || len(seen) != 2 || seen[0] != original || seen[1] != simplified {
		t.Fatalf("expected immediate simplification after 1 rejected attempt, got seen=%q result=%+v", seen, result)
	}
	if result.Data["query"] != simplified || result.Data["query_simplified"] != true {
		t.Fatalf("expected simplified query metadata: %+v", result.Data)
	}
	if !strings.Contains(result.Output, "已自动简化检索词") || strings.Contains(result.Output, "2026年大事") {
		t.Fatalf("unexpected simplified output: %s", result.Output)
	}
}

func TestSearchRejectsIrrelevantResultsInsteadOfReturningThem(t *testing.T) {
	const query = "2026年河南高考分数线 各批次录取控制分数线"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
		_, _ = w.Write([]byte(`<rss><channel><item><title>2026年大事、要事、重要节日一览表</title><link>https://example.com/calendar</link><description>2026年日历与节假日安排</description></item></channel></rss>`))
	}))
	defer server.Close()
	adapter := &Adapter{client: server.Client(), bingEndpoint: server.URL, ddgEndpoint: server.URL}

	result, err := adapter.Execute(context.Background(), json.RawMessage(`{"query":"`+query+`","engine":"bing","max_results":10}`))
	if err != nil {
		t.Fatal(err)
	}
	if result.Success {
		t.Fatalf("expected irrelevant results to be rejected, got %+v", result)
	}
	if result.Data["status"] != "low_relevance" {
		t.Fatalf("expected low_relevance status, got %+v", result.Data)
	}
	if !strings.Contains(result.Error, "不匹配") || !strings.Contains(result.Error, "已丢弃") {
		t.Fatalf("expected explicit relevance error, got %q", result.Error)
	}
	if strings.Contains(result.Error, "2026年大事") || strings.Contains(result.Output, "2026年大事") {
		t.Fatalf("stale result content should not be returned as current evidence: %+v", result)
	}
	rejected, ok := result.Data["rejected"].([]string)
	if !ok || len(rejected) == 0 {
		t.Fatalf("expected rejected candidate diagnostics, got %+v", result.Data)
	}
}

func TestAutoFallsBackToAnySearchAfterBingRelevanceRejection(t *testing.T) {
	bing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<rss><channel><item><title>Weekend cooking recipes</title><link>https://example.com/food</link><description>Pasta and soup ideas</description></item></channel></rss>`))
	}))
	defer bing.Close()
	anysearch := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("AnySearch must use POST, got %s", r.Method)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode AnySearch body: %v", err)
		}
		if body["query"] != "golang tutorial" {
			t.Errorf("unexpected AnySearch query: %+v", body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":{"results":[{"title":"Golang tutorial for beginners","url":"https://example.com/go","snippet":"Step by step Go tutorial"}]}}`))
	}))
	defer anysearch.Close()
	ddgCalls := 0
	ddg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		ddgCalls++
		_, _ = w.Write([]byte(`<div class="results"><div class="result"><a class="result__a" href="https://example.com/go">Golang tutorial for beginners</a><a class="result__snippet">Step by step Go tutorial</a></div></div>`))
	}))
	defer ddg.Close()
	adapter := &Adapter{
		client: ddg.Client(), bingEndpoint: bing.URL,
		anysearchEndpoint: anysearch.URL, ddgEndpoint: ddg.URL,
	}

	result, err := adapter.Execute(context.Background(), json.RawMessage(`{"query":"golang tutorial"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !result.Success || result.Data["engine"] != "anysearch" {
		t.Fatalf("expected AnySearch fallback after rejecting Bing, got %+v", result)
	}
	if !strings.Contains(result.Output, "Golang tutorial for beginners") {
		t.Fatalf("unexpected AnySearch output: %s", result.Output)
	}
	if ddgCalls != 0 {
		t.Fatalf("DuckDuckGo should not be called after AnySearch succeeded, calls=%d", ddgCalls)
	}
}

func TestQueryCandidatesPreserveExplicitConstraintsAndCoreTopics(t *testing.T) {
	tests := []struct {
		name  string
		query string
		want  []string
	}{
		{
			name:  "short Chinese query keeps the lead topic",
			query: "2026年河南高考分数线 各批次录取控制分数线",
			want:  []string{"2026年河南高考分数线 各批次录取控制分数线", "2026年河南高考分数线"},
		},
		{
			name:  "spaced long query keeps the first four core terms",
			query: "2026 河南 高考 分数线 本科一批 本科二批 物理类 历史类 分数",
			want:  []string{"2026 河南 高考 分数线 本科一批 本科二批 物理类 历史类 分数", "2026 河南 高考 分数线"},
		},
		{
			name:  "authority term is not stripped",
			query: "河南省教育考试院 2026年普通高校招生录取控制分数线 本科 专科 物理类 历史类",
			want: []string{
				"河南省教育考试院 2026年普通高校招生录取控制分数线 本科 专科 物理类 历史类",
				"河南省教育考试院 2026年普通高校招生录取控制分数线 本科 专科",
				"河南省教育考试院",
			},
		},
		{
			name:  "government report title is not a source qualifier",
			query: "政府工作报告 2026 要点",
			want:  []string{"政府工作报告 2026 要点", "政府工作报告"},
		},
		{
			name:  "trailing official preference survives shortening",
			query: "2026 河南 高考 分数线 官方",
			want:  []string{"2026 河南 高考 分数线 官方", "2026 河南 高考 官方"},
		},
		{
			name:  "site constraint is never removed",
			query: "site:gov.cn 2026 高考",
			want:  []string{"site:gov.cn 2026 高考"},
		},
		{
			name:  "quoted phrase and exclusion are never rewritten",
			query: `"2026 高考" 政策 -广告`,
			want:  []string{`"2026 高考" 政策 -广告`},
		},
		{
			name:  "latest is removed but the topic is kept",
			query: "latest Go release notes 2026",
			want:  []string{"latest Go release notes 2026", "Go release notes 2026"},
		},
		{
			name:  "English lead word is not a standalone candidate",
			query: "what is golang context cancellation timeout behavior",
			want:  []string{"what is golang context cancellation timeout behavior", "golang context cancellation timeout"},
		},
		{
			name:  "English command name is not replaced by its first token",
			query: "PowerShell Get-Content UTF-8 中文乱码 BOM",
			want:  []string{"PowerShell Get-Content UTF-8 中文乱码 BOM", "PowerShell Get-Content UTF-8 中文乱码"},
		},
		{
			name:  "Chinese enumeration is split into a shorter topic",
			query: "2026年河南高考录取控制分数线及一分一段表",
			want: []string{
				"2026年河南高考录取控制分数线及一分一段表",
				"2026年河南高考录取控制分数线 一分一段表",
				"2026年河南高考录取控制分数线",
			},
		},
		{
			name:  "indivisible Chinese token is not dangerously truncated",
			query: "2026年河南高考各批次录取控制分数线",
			want:  []string{"2026年河南高考各批次录取控制分数线"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			candidates := queryCandidates(test.query)
			if strings.Join(candidates, " | ") != strings.Join(test.want, " | ") {
				t.Fatalf("queryCandidates(%q) = %q, want %q", test.query, candidates, test.want)
			}
		})
	}
}

func TestSiteConstraintFiltersResultsFromOtherHosts(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
		_, _ = w.Write([]byte(`<rss><channel><item><title>2026年高考政策</title><link>https://example.com/gaokao</link><description>高考政策解读</description></item></channel></rss>`))
	}))
	defer server.Close()
	adapter := &Adapter{client: server.Client(), bingEndpoint: server.URL}

	result, err := adapter.Execute(context.Background(), json.RawMessage(`{"query":"site:gov.cn 2026 高考","engine":"bing","max_results":5}`))
	if err != nil {
		t.Fatal(err)
	}
	if result.Success || result.Data["status"] != "low_relevance" {
		t.Fatalf("results outside site:gov.cn must be rejected, got %+v", result)
	}
}

func TestResultsMatchQueryUsesBoundariesAndExactVersions(t *testing.T) {
	tests := []struct {
		name    string
		query   string
		results []searchResult
		want    bool
	}{
		{
			name:    "Go does not match Google",
			query:   "Go 错误处理",
			results: []searchResult{{Title: "Google 账号登录"}},
			want:    false,
		},
		{
			name:    "relevant Go error handling page",
			query:   "Go 错误处理",
			results: []searchResult{{Title: "Go 语言错误处理指南"}},
			want:    true,
		},
		{
			name:    "IPv6 does not match IPv4",
			query:   "IPv6 配置",
			results: []searchResult{{Title: "IPv4 配置指南"}},
			want:    false,
		},
		{
			name:    "relevant IPv6 page",
			query:   "IPv6 配置",
			results: []searchResult{{Title: "IPv6 配置指南"}},
			want:    true,
		},
		{
			name:    "ISO version mismatch is rejected",
			query:   "ISO 27001 标准",
			results: []searchResult{{Title: "ISO 9001 标准"}},
			want:    false,
		},
		{
			name:    "ISO version match is accepted",
			query:   "ISO 27001 标准",
			results: []searchResult{{Title: "ISO 27001 标准"}},
			want:    true,
		},
		{
			name:    "generic latest news cannot stand in for Go release notes",
			query:   "latest Go release notes 2026",
			results: []searchResult{{Title: "Latest entertainment news"}},
			want:    false,
		},
		{
			name:    "a year alone cannot unlock unrelated results",
			query:   "2026 高考分数线",
			results: []searchResult{{Title: "2026年日历与节假日安排"}},
			want:    false,
		},
		{
			name:    "Chinese question noise is not the topic anchor",
			query:   "最新 Go 发布说明",
			results: []searchResult{{Title: "最新娱乐新闻"}},
			want:    false,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := resultsMatchQuery(test.query, test.results); got != test.want {
				t.Fatalf("resultsMatchQuery(%q, %+v) = %v, want %v", test.query, test.results, got, test.want)
			}
		})
	}
}

func TestResultsMatchQueryRejectsBroadBingFallback(t *testing.T) {
	const query = "2026年河南高考分数线 各批次录取控制分数线"
	broadCalendar := []searchResult{{
		Title: "2026年大事、要事、重要节日一览表", Snippet: "2026年日历与节假日安排", Engine: "bing",
	}}
	if resultsMatchQuery(query, broadCalendar) {
		t.Fatal("broad 2026 calendar results must not match a Henan exam-score query")
	}

	const provinceQuery = "河南省教育考试院 2026年普通高校招生录取控制分数线 本科 专科 物理类 历史类"
	provinceOverview := []searchResult{{
		Title: "河南省（中国华中地区省级行政区）_百度百科", Snippet: "河南省地处中原，历史文化悠久", Engine: "bing",
	}}
	if resultsMatchQuery(provinceQuery, provinceOverview) {
		t.Fatal("province overview results must not match a detailed exam-score query")
	}

	relevant := []searchResult{{
		Title: "2026年河南高考录取分数线一览表", Snippet: "各批次录取控制分数线，本科与专科分数线汇总", Engine: "bing",
	}}
	if !resultsMatchQuery(query, relevant) {
		t.Fatal("relevant exam-score results should match the query")
	}
}

func TestQueryTokensIgnoreSingleCJKAndSplitAlphanumeric(t *testing.T) {
	tokens := queryTokens("2026年10月LPR 一年期 五年期 报价")
	set := map[string]struct{}{}
	for _, token := range tokens {
		set[token] = struct{}{}
	}
	for _, unwanted := range []string{"年", "月", "10lpr"} {
		if _, exists := set[unwanted]; exists {
			t.Fatalf("query tokens kept noisy token %q: %v", unwanted, tokens)
		}
	}
	for _, want := range []string{"2026", "10", "lpr", "一年", "年期", "五年", "报价"} {
		if _, exists := set[want]; !exists {
			t.Fatalf("query tokens missing %q: %v", want, tokens)
		}
	}
}

func TestResultsMatchQueryUsesDistinctiveTokens(t *testing.T) {
	const lprQuery = "2026年10月LPR 一年期 五年期 报价"
	genericLPR := []searchResult{
		{Title: "百度百科：2026年节假日日历", Snippet: "2026 年放假安排"},
		{Title: "2026 年放假安排 - gov.cn", Snippet: "历年股利政策一览（年/月）"},
		{Title: "2026 年前三季度经济数据", Snippet: "年度数据"},
		{Title: "历年股利政策一览（年/月）", Snippet: "分红与派息"},
		{Title: "163 邮箱登录入口", Snippet: "邮箱登录"},
		{Title: "00964 中国信托亚太高股息 ETF", Snippet: "基金资料"},
	}
	if resultsMatchQuery(lprQuery, genericLPR) {
		t.Fatal("a substituted SERP sharing only 年/月 or a year must be rejected")
	}

	relevantLPR := make([]searchResult, 0, 10)
	for i := 0; i < 10; i++ {
		relevantLPR = append(relevantLPR, searchResult{
			Title:   "2026年10月 LPR 报价利率公布",
			Snippet: "贷款市场报价利率（LPR）一年期与五年期报价",
		})
	}
	if !resultsMatchQuery(lprQuery, relevantLPR) {
		t.Fatal("genuinely relevant LPR results should pass")
	}

	if resultsMatchQuery("PowerShell Get-Content UTF-8 中文乱码 BOM", []searchResult{
		{Title: "PowerShell 文档", Snippet: "PowerShell 教程"},
		{Title: "PowerShell 文档 2", Snippet: "PowerShell 教程"},
	}) {
		t.Fatal("matching only a generic engine/tool name must not pass")
	}
	if !resultsMatchQuery("docker documentation", []searchResult{{Title: "Docker guide"}}) {
		t.Fatal("one distinctive token covering half the query should pass")
	}
	if resultsMatchQuery("猫", []searchResult{{Title: "完全无关"}}) {
		t.Fatal("an unrelated result must not pass a single-character query")
	}
	if !resultsMatchQuery("猫", []searchResult{{Title: "猫粮选购指南"}}) {
		t.Fatal("a matching single-character query should pass")
	}
	if resultsMatchQuery("golang http client timeout", []searchResult{
		{Title: "The Go Programming Language", Snippet: "Golang official website"},
		{Title: "Go 语言教程 | 菜鸟教程", Snippet: "Golang 简介"},
	}) {
		t.Fatal("prefix-only golang results must not pass a multi-term query")
	}
	if resultsMatchQuery("golang http client timeout", []searchResult{
		{Title: "The Go Programming Language", Snippet: "Golang official website"},
		{Title: "Linux timeout command", Snippet: "timeout usage"},
	}) {
		t.Fatal("scattered matches across unrelated results must not pass")
	}
	if !resultsMatchQuery("golang http client timeout", []searchResult{
		{Title: "Setting golang http client timeout", Snippet: "Use http.Client Timeout in Go"},
	}) {
		t.Fatal("single result covering query terms should pass")
	}

	if resultsMatchQuery("2026", []searchResult{{Title: "163 邮箱"}}) {
		t.Fatal("numeric-only queries still require the number to appear")
	}
	if !resultsMatchQuery("2026", []searchResult{{Title: "2026 年日历"}}) {
		t.Fatal("numeric-only queries should pass when the number appears")
	}
}

func TestEngineBudgetsFitWithinSearchTimeout(t *testing.T) {
	total := time.Duration(0)
	for _, engine := range []string{"so", "bing", "anysearch", "exa", "keenable", "firecrawl", "duckduckgo"} {
		budget := engineBudget(engine)
		if budget <= 0 {
			t.Fatalf("engine %s has no budget", engine)
		}
		total += budget
	}
	if total > defaultSearchTimeout || (&Adapter{}).Timeout() != defaultSearchTimeout {
		t.Fatalf("engine budgets total %s, search timeout %s", total, defaultSearchTimeout)
	}
}

func TestSearchSendsBrowserHeadersAndKeepsSessionCookies(t *testing.T) {
	var seenCookies []*http.Cookie
	call := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call++
		if ua := r.Header.Get("User-Agent"); !strings.Contains(ua, "Chrome/") || strings.Contains(ua, "YOUYOU") {
			t.Errorf("expected realistic browser User-Agent, got %q", ua)
		}
		if r.Header.Get("Sec-CH-UA") == "" || r.Header.Get("Sec-Fetch-Mode") != "navigate" {
			t.Errorf("missing browser Sec-* headers: %+v", r.Header)
		}
		if r.Header.Get("Referer") != "https://www.bing.com/" {
			t.Errorf("unexpected Referer: %q", r.Header.Get("Referer"))
		}
		if call == 1 {
			if lang := r.Header.Get("Accept-Language"); !strings.HasPrefix(lang, "en-US") {
				t.Errorf("expected English Accept-Language for Latin query, got %q", lang)
			}
			http.SetCookie(w, &http.Cookie{Name: "MUID", Value: "test-muid", Path: "/"})
		} else {
			if lang := r.Header.Get("Accept-Language"); !strings.HasPrefix(lang, "zh-CN") {
				t.Errorf("expected Chinese Accept-Language for CJK query, got %q", lang)
			}
			seenCookies = r.Cookies()
		}
		w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
		_, _ = w.Write([]byte(`<rss><channel/></rss>`))
	}))
	defer server.Close()
	adapter := New()
	adapter.bingEndpoint = server.URL

	if _, err := adapter.Execute(context.Background(), json.RawMessage(`{"query":"golang","engine":"bing"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := adapter.Execute(context.Background(), json.RawMessage(`{"query":"中文测试","engine":"bing"}`)); err != nil {
		t.Fatal(err)
	}
	foundMUID := false
	for _, cookie := range seenCookies {
		if cookie.Name == "MUID" && cookie.Value == "test-muid" {
			foundMUID = true
			break
		}
	}
	if !foundMUID {
		t.Fatalf("expected CookieJar to retain MUID cookie across requests, got %+v", seenCookies)
	}
}

func TestBrowserProfilesAreMutuallyConsistent(t *testing.T) {
	for _, profile := range browserProfiles {
		if strings.Contains(profile.userAgent, "Windows") && profile.platform != `"Windows"` {
			t.Fatalf("Windows UA mismatched platform %s", profile.platform)
		}
		if strings.Contains(profile.userAgent, "Macintosh") && profile.platform != `"macOS"` {
			t.Fatalf("macOS UA mismatched platform %s", profile.platform)
		}
		if strings.Contains(profile.userAgent, "Edg/") && !strings.Contains(profile.secCHUA, "Microsoft Edge") {
			t.Fatalf("Edge UA mismatched Sec-CH-UA %s", profile.secCHUA)
		}
	}
}

func TestSetProxyResetsSessionWarmupState(t *testing.T) {
	adapter := New()
	adapter.mu.Lock()
	adapter.warmed["bing"] = true
	adapter.mu.Unlock()
	oldClient := adapter.httpClient()

	adapter.SetProxy("", "")
	newClient := adapter.httpClient()
	if oldClient == newClient {
		t.Fatal("expected SetProxy to create a fresh http.Client and CookieJar")
	}
	adapter.mu.RLock()
	warmed := adapter.warmed["bing"]
	adapter.mu.RUnlock()
	if warmed {
		t.Fatal("expected SetProxy to reset session warm-up state")
	}
}
