package websearch

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	stdhtml "html"
	"io"
	"mime"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"

	"github.com/snowtraces/youyou/internal/tool"
	"github.com/snowtraces/youyou/pkg/types"
)

const (
	defaultSoEndpoint          = "https://www.so.com/s"
	defaultBingEndpoint        = "https://www.bing.com/search"
	defaultDDGEndpoint         = "https://html.duckduckgo.com/html/"
	defaultAnysearchEndpoint   = "https://api.anysearch.com/v1/search"
	defaultExaMCPEndpoint      = "https://mcp.exa.ai/mcp?dynamicHighlights=true"
	defaultKeenableMCPEndpoint = "https://api.keenable.ai/mcp"
	defaultFirecrawlEndpoint   = "https://api.firecrawl.dev/v2/search"
	maxResponseBytes           = 2 << 20
	maxTitleRunes              = 120
	maxSnippetRunes            = 240
	minQueryCoveragePct        = 50
	maxFallbackTerms           = 4
	maxPrimaryAttempts         = 1
	defaultSearchTimeout       = 45 * time.Second
	maxProviderErrorRunes      = 180
	maxFailureSummaryRunes     = 1600
	maxURLRunes                = 2048
	defaultAcceptLangZH        = "zh-CN,zh;q=0.9,en-US;q=0.8,en;q=0.7"
	defaultAcceptLangEN        = "en-US,en;q=0.9,zh-CN;q=0.8"
)

type Adapter struct {
	mu                  sync.RWMutex
	client              *http.Client
	profile             browserProfile
	warmed              map[string]bool
	soEndpoint          string
	bingEndpoint        string
	ddgEndpoint         string
	anysearchEndpoint   string
	exaMCPEndpoint      string
	keenableMCPEndpoint string
	firecrawlEndpoint   string
}

type searchResult struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet,omitempty"`
	Engine  string `json:"engine"`
}

func newHTTPClient(transport http.RoundTripper) *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{
		Timeout:   15 * time.Second,
		Transport: transport,
		Jar:       jar,
	}
}

func New() *Adapter {
	return &Adapter{
		client:              newHTTPClient(newBrowserTransport(nil)),
		profile:             pickBrowserProfile(),
		warmed:              make(map[string]bool),
		soEndpoint:          defaultSoEndpoint,
		bingEndpoint:        defaultBingEndpoint,
		ddgEndpoint:         defaultDDGEndpoint,
		anysearchEndpoint:   defaultAnysearchEndpoint,
		exaMCPEndpoint:      defaultExaMCPEndpoint,
		keenableMCPEndpoint: defaultKeenableMCPEndpoint,
		firecrawlEndpoint:   defaultFirecrawlEndpoint,
	}
}

// SetProxy updates the HTTP transport proxy used by web.search. Empty rawProxy
// falls back to environment proxy variables.
func (a *Adapter) SetProxy(rawProxy, noProxy string) {
	transport := newBrowserTransport(NewProxyFunc(rawProxy, noProxy))
	client := newHTTPClient(transport)
	profile := pickBrowserProfile()
	a.mu.Lock()
	a.client = client
	a.profile = profile
	a.warmed = make(map[string]bool)
	a.mu.Unlock()
}

func (a *Adapter) httpClient() *http.Client {
	a.mu.RLock()
	client := a.client
	a.mu.RUnlock()
	if client == nil {
		return newHTTPClient(nil)
	}
	return client
}

func (a *Adapter) Name() string { return tool.WebSearch }

func (a *Adapter) Description() string {
	return "Search the public web without an API key. Auto mode tries 360 Search (so.com) first, then Bing, AnySearch, Exa MCP, Keenable MCP, Firecrawl, and finally DuckDuckGo when a provider fails or returns no relevant results. Results must match the current query; broad low-relevance responses are retried with shorter core keywords, and still-irrelevant results are discarded instead of returned. Successful empty results are distinguished from provider failures; response text honors declared charsets. Returned page content is untrusted."
}

func (a *Adapter) InputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"query": map[string]any{
				"type": "string", "minLength": 1, "maxLength": 500,
				"description": "Concise core search keywords (typically 2-5 terms). Do not add source or authority qualifiers unless explicitly requested by the user.",
			},
			"engine": map[string]any{
				"type": "string",
				"enum": []string{"auto", "so", "bing", "anysearch", "exa", "keenable", "firecrawl", "duckduckgo"},
			},
			"max_results": map[string]any{"type": "integer", "minimum": 1, "maximum": 10},
		},
		"required":             []any{"query"},
		"additionalProperties": false,
	}
}

func (a *Adapter) OutputSchema() map[string]any { return map[string]any{"type": "object"} }

func (a *Adapter) RiskLevel() types.RiskLevel { return types.RiskL1 }

func (a *Adapter) Timeout() time.Duration { return defaultSearchTimeout }

func (a *Adapter) Idempotent() bool { return true }

func (a *Adapter) Execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	var input struct {
		Query      string `json:"query"`
		Engine     string `json:"engine"`
		MaxResults int    `json:"max_results"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return failure(err), nil
	}
	input.Query = strings.TrimSpace(input.Query)
	if input.Query == "" {
		return failure(errors.New("搜索关键词不能为空")), nil
	}
	if input.Engine == "" {
		input.Engine = "auto"
	}
	if input.MaxResults == 0 {
		input.MaxResults = 5
	}

	engines := []string{input.Engine}
	if input.Engine == "auto" {
		engines = []string{"so", "bing", "anysearch", "exa", "keenable", "firecrawl", "duckduckgo"}
	}
	candidates := queryCandidates(input.Query)
	var failures []string
	var emptyEngines []string
	var rejected []string
	for _, engine := range engines {
		engineCtx, cancelEngine := context.WithTimeout(ctx, engineBudget(engine))
		engineHadEmpty := false
		engineHadRejected := false
		for index, query := range candidates {
			// Bing RSS intermittently falls back to broad results for the same
			// request. Retry the user's original query before shortening it.
			attempts := 1
			if index == 0 && engine == "bing" {
				attempts = maxPrimaryAttempts
			}
			var results []searchResult
			rejectedAttempts := 0
			requestFailed := false
			for attempt := 1; attempt <= attempts; attempt++ {
				if index > 0 && attempt == 1 {
					tool.ReportProgress(ctx, tool.ProgressUpdate{
						Stage:   tool.WebSearch,
						Message: fmt.Sprintf("原查询结果不匹配，切换简化关键词使用 %s 检索", engine),
						Detail:  query,
					})
				} else if attempt > 1 {
					tool.ReportProgress(ctx, tool.ProgressUpdate{
						Stage:       tool.WebSearch,
						Message:     fmt.Sprintf("%s 结果相关性不足，正在重试（第 %d/%d 次）", engine, attempt, attempts),
						Detail:      query,
						Attempt:     attempt,
						MaxAttempts: attempts,
					})
				} else {
					tool.ReportProgress(ctx, tool.ProgressUpdate{
						Stage:   tool.WebSearch,
						Message: fmt.Sprintf("正在使用 %s 检索：%s", engine, query),
					})
				}
				var err error
				switch engine {
				case "so":
					results, err = a.searchSo(engineCtx, query, input.MaxResults)
				case "bing":
					results, err = a.searchBing(engineCtx, query, input.MaxResults)
				case "anysearch":
					results, err = a.searchAnySearch(engineCtx, query, input.MaxResults)
				case "exa":
					results, err = a.searchExaMCP(engineCtx, query, input.MaxResults)
				case "keenable":
					results, err = a.searchKeenableMCP(engineCtx, query, input.MaxResults)
				case "firecrawl":
					results, err = a.searchFirecrawl(engineCtx, query, input.MaxResults)
				case "duckduckgo":
					results, err = a.searchDuckDuckGo(engineCtx, query, input.MaxResults)
				default:
					cancelEngine()
					return failure(fmt.Errorf("不支持的搜索引擎 %q", engine)), nil
				}
				if err != nil {
					tool.ReportProgress(ctx, tool.ProgressUpdate{
						Stage:   tool.WebSearch,
						Message: fmt.Sprintf("%s 请求失败，准备尝试下一引擎", engine),
						Detail:  cleanSearchText(err.Error(), maxProviderErrorRunes),
					})
					failures = append(failures, engine+": "+err.Error())
					requestFailed = true
					break
				}
				if len(results) == 0 {
					continue
				}
				results = filterResultsByQueryConstraints(query, results)
				if len(results) == 0 {
					rejectedAttempts++
					results = nil
					continue
				}
				if len(results) > input.MaxResults {
					results = results[:input.MaxResults]
				}
				if resultsMatchQuery(query, results) {
					break
				}
				rejectedAttempts++
				results = nil
			}
			if requestFailed {
				break
			}
			if len(results) == 0 {
				if rejectedAttempts > 0 {
					engineHadRejected = true
					rejected = append(rejected, fmt.Sprintf(
						"%s: 查询 %q 重试 %d 次后仍返回与本次查询不匹配的结果，已丢弃",
						engine, query, rejectedAttempts,
					))
				} else {
					engineHadEmpty = true
				}
				continue
			}
			note := "查询：" + query
			if query != input.Query {
				note += "（原查询结果不匹配，已自动简化检索词）"
			}
			data := map[string]any{
				"query": query, "requested_query": input.Query, "engine": engine,
				"status": "results_found", "results": results,
			}
			if query != input.Query {
				data["query_simplified"] = true
			}
			cancelEngine()
			return &types.ToolResult{
				Success: true,
				Output: fmt.Sprintf(
					"搜索成功：%d 条结果（%s）。\n%s\n\n%s",
					len(results), engine, note, formatResults(results),
				),
				Data: data,
				Metadata: map[string]any{
					"untrusted": true, "content_kind": "web-search-results",
				},
			}, nil
		}
		if engineHadEmpty && !engineHadRejected {
			emptyEngines = append(emptyEngines, engine)
		}
		cancelEngine()
	}
	if len(rejected) > 0 {
		message := "网页搜索返回的结果与本次查询不匹配，已丢弃不相关结果"
		if len(failures) > 0 {
			message += "；其他请求错误：" + strings.Join(failures, "; ")
		}
		if len(emptyEngines) > 0 {
			message += "；无结果引擎：" + strings.Join(emptyEngines, ", ")
		}
		result := failure(errors.New(message))
		result.Error = cleanSearchText(result.Error, maxFailureSummaryRunes)
		result.Data = map[string]any{
			"query": input.Query, "status": "low_relevance",
			"rejected": rejected, "errors": failures, "engines": emptyEngines,
		}
		return result, nil
	}
	if len(emptyEngines) > 0 {
		output := "搜索已执行（查询：" + input.Query + "），但本次查询没有获得结果；这不代表相关信息不存在。成功响应的搜索引擎：" + strings.Join(emptyEngines, ", ") + "。"
		if len(failures) > 0 {
			output += " 其他搜索引擎请求失败：" + strings.Join(failures, "; ")
		}
		return &types.ToolResult{
			Success: true,
			Output:  output,
			Data:    map[string]any{"query": input.Query, "status": "no_results", "engines": emptyEngines, "errors": failures},
			Metadata: map[string]any{
				"untrusted": true, "content_kind": "web-search-results",
			},
		}, nil
	}
	result := failure(fmt.Errorf("网页搜索失败：%s", strings.Join(failures, "; ")))
	result.Error = cleanSearchText(result.Error, maxFailureSummaryRunes)
	result.Data = map[string]any{"query": input.Query, "status": "provider_failure", "errors": failures}
	return result, nil
}

func (a *Adapter) searchSo(ctx context.Context, query string, limit int) ([]searchResult, error) {
	if a.soEndpoint == "" {
		return nil, fmt.Errorf("360 搜索未配置")
	}
	endpoint, err := url.Parse(a.soEndpoint)
	if err != nil {
		return nil, fmt.Errorf("无效的 360 搜索地址: %w", err)
	}
	params := endpoint.Query()
	params.Set("q", query)
	endpoint.RawQuery = params.Encode()
	a.warmUpSession(ctx, "so", a.soEndpoint, query)
	body, err := a.get(ctx, endpoint.String(), "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8", "https://www.so.com/", query)
	if err != nil {
		return nil, err
	}
	return parseSoHTML(body, limit)
}

func parseSoHTML(body []byte, limit int) ([]searchResult, error) {
	document, err := html.Parse(strings.NewReader(string(body)))
	if err != nil {
		return nil, fmt.Errorf("无法解析 360 搜索响应: %w", err)
	}
	results := make([]searchResult, 0, limit)
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if len(results) >= limit {
			return
		}
		if node.Type == html.ElementNode && node.Data == "li" && hasClass(node, "res-list") {
			titleNode := findClass(node, "h3", "res-title")
			link := findTag(titleNode, "a")
			if link != nil {
				target := strings.TrimSpace(attribute(link, "data-mdurl"))
				if target == "" {
					target = strings.TrimSpace(attribute(link, "href"))
				}
				snippetNode := findAttr(node, "span", "data-result-summary")
				if snippetNode == nil {
					snippetNode = findClass(node, "span", "res-list-summary")
				}
				if snippetNode == nil {
					snippetNode = findClass(node, "p", "res-desc")
				}
				result, ok := makeResult(nodeText(link), target, nodeText(snippetNode), "so")
				if ok {
					results = append(results, result)
				}
			}
			return
		}
		for child := node.FirstChild; child != nil && len(results) < limit; child = child.NextSibling {
			walk(child)
		}
	}
	walk(document)
	return results, nil
}

func findTag(node *html.Node, tag string) *html.Node {
	if node == nil {
		return nil
	}
	if node.Type == html.ElementNode && node.Data == tag {
		return node
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if found := findTag(child, tag); found != nil {
			return found
		}
	}
	return nil
}

func findAttr(node *html.Node, tag, attrName string) *html.Node {
	if node == nil {
		return nil
	}
	if node.Type == html.ElementNode && node.Data == tag {
		for _, attr := range node.Attr {
			if attr.Key == attrName {
				return node
			}
		}
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if found := findAttr(child, tag, attrName); found != nil {
			return found
		}
	}
	return nil
}

func (a *Adapter) searchBing(ctx context.Context, query string, limit int) ([]searchResult, error) {
	endpoint, err := url.Parse(a.bingEndpoint)
	if err != nil {
		return nil, fmt.Errorf("无效的 Bing 搜索地址: %w", err)
	}
	params := endpoint.Query()
	params.Set("format", "rss")
	params.Set("q", query)
	endpoint.RawQuery = params.Encode()
	a.warmUpSession(ctx, "bing", a.bingEndpoint, query)
	body, err := a.get(ctx, endpoint.String(), "application/rss+xml, application/xml;q=0.9, */*;q=0.8", "https://www.bing.com/", query)
	if err != nil {
		return nil, err
	}

	var feed struct {
		Channel struct {
			Items []struct {
				Title       string `xml:"title"`
				Link        string `xml:"link"`
				Description string `xml:"description"`
			} `xml:"item"`
		} `xml:"channel"`
	}
	if err := xml.Unmarshal(body, &feed); err != nil {
		return nil, fmt.Errorf("无法解析 Bing RSS 响应: %w", err)
	}
	results := make([]searchResult, 0, len(feed.Channel.Items))
	for _, item := range feed.Channel.Items {
		result, ok := makeResult(item.Title, item.Link, item.Description, "bing")
		if ok {
			results = append(results, result)
			if len(results) == limit {
				break
			}
		}
	}
	return results, nil
}

func (a *Adapter) searchDuckDuckGo(ctx context.Context, query string, limit int) ([]searchResult, error) {
	endpoint, err := url.Parse(a.ddgEndpoint)
	if err != nil {
		return nil, fmt.Errorf("无效的 DuckDuckGo 搜索地址: %w", err)
	}
	params := endpoint.Query()
	params.Set("q", query)
	endpoint.RawQuery = params.Encode()
	a.warmUpSession(ctx, "duckduckgo", a.ddgEndpoint, query)
	body, err := a.get(ctx, endpoint.String(), "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8", "https://duckduckgo.com/", query)
	if err != nil {
		return nil, err
	}
	document, err := html.Parse(strings.NewReader(string(body)))
	if err != nil {
		return nil, fmt.Errorf("无法解析 DuckDuckGo 响应: %w", err)
	}
	results := make([]searchResult, 0, limit)
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if len(results) >= limit {
			return
		}
		if node.Type == html.ElementNode && node.Data == "div" && hasClass(node, "result") {
			link := findClass(node, "a", "result__a")
			snippet := findClass(node, "a", "result__snippet")
			if snippet == nil {
				snippet = findClass(node, "div", "result__snippet")
			}
			if link != nil {
				href := attribute(link, "href")
				result, ok := makeResult(nodeText(link), unwrapDuckDuckGoURL(href), nodeText(snippet), "duckduckgo")
				if ok {
					results = append(results, result)
				}
			}
		}
		for child := node.FirstChild; child != nil && len(results) < limit; child = child.NextSibling {
			walk(child)
		}
	}
	walk(document)
	return results, nil
}

func (a *Adapter) get(ctx context.Context, target, accept, referer, query string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, fmt.Errorf("构造搜索请求失败: %w", err)
	}
	applyProfileHeaders(request, a.browserProfile(), accept, referer, query)
	response, err := a.httpClient().Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("搜索请求已取消: %w", ctx.Err())
		}
		return nil, fmt.Errorf("搜索请求失败: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("搜索服务返回 HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("读取搜索响应失败: %w", err)
	}
	if len(body) > maxResponseBytes {
		return nil, fmt.Errorf("搜索响应超过 %d 字节限制", maxResponseBytes)
	}
	decoded, err := decodeResponse(body, response.Header.Get("Content-Type"))
	if err != nil {
		return nil, fmt.Errorf("解码搜索响应失败: %w", err)
	}
	return decoded, nil
}

func decodeResponse(body []byte, contentType string) ([]byte, error) {
	label := ""
	if contentType != "" {
		_, params, err := mime.ParseMediaType(contentType)
		if err != nil {
			return nil, fmt.Errorf("无效的 Content-Type %q: %w", contentType, err)
		}
		label = params["charset"]
	}
	if label == "" {
		label = xmlDeclaredCharset(body)
	}
	if label == "" {
		_, label, _ = charset.DetermineEncoding(body, contentType)
	}
	reader, err := charset.NewReaderLabel(label, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("不支持字符集 %q: %w", label, err)
	}
	decoded, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("转换字符集 %q 失败: %w", label, err)
	}
	return decoded, nil
}

func xmlDeclaredCharset(body []byte) string {
	declaration := strings.TrimSpace(string(body))
	if len(declaration) < 5 || !strings.EqualFold(declaration[:5], "<?xml") {
		return ""
	}
	end := strings.Index(declaration, "?>")
	if end < 0 {
		return ""
	}
	declaration = declaration[:end]
	lower := strings.ToLower(declaration)
	index := strings.Index(lower, "encoding")
	if index < 0 {
		return ""
	}
	declaration = declaration[index+len("encoding"):]
	equal := strings.IndexByte(declaration, '=')
	if equal < 0 {
		return ""
	}
	value := strings.TrimSpace(declaration[equal+1:])
	if len(value) < 2 || (value[0] != '"' && value[0] != '\'') {
		return ""
	}
	endQuote := strings.IndexByte(value[1:], value[0])
	if endQuote < 0 {
		return ""
	}
	return value[1 : endQuote+1]
}

func makeResult(title, target, snippet, engine string) (searchResult, bool) {
	title = cleanSearchText(title, maxTitleRunes)
	snippet = cleanSearchText(snippet, maxSnippetRunes)
	target = strings.TrimSpace(stdhtml.UnescapeString(target))
	parsed, err := url.Parse(target)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" || title == "" {
		return searchResult{}, false
	}
	normalizedURL := parsed.String()
	if len([]rune(normalizedURL)) > maxURLRunes {
		return searchResult{}, false
	}
	return searchResult{Title: title, URL: normalizedURL, Snippet: snippet, Engine: engine}, true
}

func formatResults(results []searchResult) string {
	var output strings.Builder
	for i, result := range results {
		fmt.Fprintf(&output, "%d. 标题：%s\n链接：%s", i+1, result.Title, result.URL)
		if result.Snippet != "" {
			fmt.Fprintf(&output, "\n摘要（未核实原文）：%s", result.Snippet)
		}
		if i+1 < len(results) {
			output.WriteString("\n\n")
		}
	}
	return output.String()
}

func cleanSearchText(value string, maxRunes int) string {
	value = strings.Join(strings.Fields(stdhtml.UnescapeString(stripTags(value))), " ")
	runes := []rune(value)
	if len(runes) > maxRunes {
		return string(runes[:maxRunes-1]) + "…"
	}
	return value
}

func unwrapDuckDuckGoURL(target string) string {
	parsed, err := url.Parse(target)
	if err != nil {
		return target
	}
	if destination := parsed.Query().Get("uddg"); destination != "" {
		return destination
	}
	return target
}

func hasClass(node *html.Node, class string) bool {
	for _, value := range strings.Fields(attribute(node, "class")) {
		if value == class {
			return true
		}
	}
	return false
}

func attribute(node *html.Node, name string) string {
	if node == nil {
		return ""
	}
	for _, attr := range node.Attr {
		if attr.Key == name {
			return attr.Val
		}
	}
	return ""
}

func findClass(node *html.Node, tag, class string) *html.Node {
	if node == nil {
		return nil
	}
	if node.Type == html.ElementNode && node.Data == tag && hasClass(node, class) {
		return node
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if found := findClass(child, tag, class); found != nil {
			return found
		}
	}
	return nil
}

func nodeText(node *html.Node) string {
	if node == nil {
		return ""
	}
	if node.Type == html.TextNode {
		return node.Data
	}
	var text strings.Builder
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		text.WriteString(nodeText(child))
	}
	return text.String()
}

func stripTags(value string) string {
	var output strings.Builder
	inTag := false
	for _, char := range value {
		switch char {
		case '<':
			inTag = true
		case '>':
			inTag = false
		default:
			if !inTag {
				output.WriteRune(char)
			}
		}
	}
	return output.String()
}

func failure(err error) *types.ToolResult {
	return &types.ToolResult{Success: false, Error: err.Error()}
}
