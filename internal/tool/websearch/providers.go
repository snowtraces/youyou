package websearch

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
)

func (a *Adapter) post(ctx context.Context, target string, payload any, accept string) ([]byte, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("构造请求失败: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(encoded))
	if err != nil {
		return nil, fmt.Errorf("构造搜索请求失败: %w", err)
	}
	request.Header.Set("User-Agent", a.browserProfile().userAgent)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", accept)
	response, err := a.httpClient().Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("搜索请求已取消: %w", ctx.Err())
		}
		return nil, fmt.Errorf("搜索请求失败: %w", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("读取搜索响应失败: %w", err)
	}
	if len(body) > maxResponseBytes {
		return nil, fmt.Errorf("搜索响应超过 %d 字节限制", maxResponseBytes)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		detail := cleanSearchText(string(body), 160)
		if detail != "" {
			return nil, fmt.Errorf("搜索服务返回 HTTP %d: %s", response.StatusCode, detail)
		}
		return nil, fmt.Errorf("搜索服务返回 HTTP %d", response.StatusCode)
	}
	return body, nil
}

func (a *Adapter) searchAnySearch(ctx context.Context, query string, limit int) ([]searchResult, error) {
	if a.anysearchEndpoint == "" {
		return nil, fmt.Errorf("AnySearch 未配置")
	}
	body, err := a.post(ctx, a.anysearchEndpoint, map[string]any{
		"query": query, "max_results": limit,
	}, "application/json")
	if err != nil {
		return nil, fmt.Errorf("AnySearch: %w", err)
	}
	var response struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Results []struct {
				Title   string `json:"title"`
				URL     string `json:"url"`
				Snippet string `json:"snippet"`
			} `json:"results"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("AnySearch 响应解析失败: %w", err)
	}
	if response.Code != 0 {
		detail := cleanSearchText(response.Message, maxProviderErrorRunes)
		if detail == "" {
			return nil, fmt.Errorf("AnySearch API 错误 %d", response.Code)
		}
		return nil, fmt.Errorf("AnySearch API 错误 %d: %s", response.Code, detail)
	}
	results := make([]searchResult, 0, len(response.Data.Results))
	for _, item := range response.Data.Results {
		if result, ok := makeResult(item.Title, item.URL, item.Snippet, "anysearch"); ok {
			results = append(results, result)
			if len(results) == limit {
				break
			}
		}
	}
	return results, nil
}

type mcpRPCResponse struct {
	Result *struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	} `json:"result"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func decodeMCPResponse(raw []byte) (*mcpRPCResponse, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("空响应")
	}
	if trimmed[0] == '{' {
		var response mcpRPCResponse
		if err := json.Unmarshal(trimmed, &response); err == nil && (response.Result != nil || response.Error != nil) {
			return &response, nil
		}
	}
	var found *mcpRPCResponse
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		var response mcpRPCResponse
		if err := json.Unmarshal([]byte(data), &response); err == nil && (response.Result != nil || response.Error != nil) {
			found = &response
		}
	}
	if found == nil {
		return nil, fmt.Errorf("无法解析 MCP 响应")
	}
	return found, nil
}

func mcpText(response *mcpRPCResponse) string {
	if response == nil || response.Result == nil {
		return ""
	}
	parts := make([]string, 0, len(response.Result.Content))
	for _, block := range response.Result.Content {
		if block.Type == "text" && block.Text != "" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}

var mcpRateLimitPattern = regexp.MustCompile(`(?i)(rate limit|too many requests|quota exceeded|limit reached|free mcp rate limit|exceeded.{0,30}limit)`)

func (a *Adapter) searchExaMCP(ctx context.Context, query string, limit int) ([]searchResult, error) {
	if a.exaMCPEndpoint == "" {
		return nil, fmt.Errorf("Exa MCP 未配置")
	}
	body, err := a.post(ctx, a.exaMCPEndpoint, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{
			"name": "web_search_exa",
			"arguments": map[string]any{
				"query": query, "numResults": limit,
			},
		},
	}, "application/json, text/event-stream")
	if err != nil {
		return nil, fmt.Errorf("Exa MCP: %w", err)
	}
	response, err := decodeMCPResponse(body)
	if err != nil {
		return nil, fmt.Errorf("Exa MCP: %w", err)
	}
	if response.Error != nil {
		return nil, fmt.Errorf("Exa MCP 错误: %s", providerErrorDetail(response.Error.Message, "上游返回错误"))
	}
	text := mcpText(response)
	if response.Result != nil && response.Result.IsError {
		detail := cleanSearchText(text, maxProviderErrorRunes)
		if detail == "" {
			detail = "上游返回错误"
		}
		if mcpRateLimitPattern.MatchString(detail) {
			return nil, fmt.Errorf("Exa MCP 触发限流: %s", detail)
		}
		return nil, fmt.Errorf("Exa MCP 错误: %s", detail)
	}
	results := parseExaMCPText(text, limit)
	if len(results) == 0 && mcpRateLimitPattern.MatchString(text) {
		detail := cleanSearchText(text, maxProviderErrorRunes)
		return nil, fmt.Errorf("Exa MCP 触发限流: %s", detail)
	}
	return results, nil
}

func parseExaMCPText(text string, limit int) []searchResult {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	results := make([]searchResult, 0, limit)
	title, target, snippet := "", "", ""
	inHighlights := false
	flush := func() {
		if target == "" {
			title, snippet, inHighlights = "", "", false
			return
		}
		if result, ok := makeResult(title, target, snippet, "exa"); ok && len(results) < limit {
			results = append(results, result)
		}
		title, target, snippet, inHighlights = "", "", "", false
	}
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		switch {
		case strings.HasPrefix(line, "Title:"):
			flush()
			title = strings.TrimSpace(strings.TrimPrefix(line, "Title:"))
		case strings.HasPrefix(line, "URL:"):
			target = strings.TrimSpace(strings.TrimPrefix(line, "URL:"))
		case strings.HasPrefix(line, "Published:"):
			// Metadata only; not included in this tool's result shape.
		case strings.HasPrefix(line, "Highlights:"):
			inHighlights = true
		case inHighlights && line != "" && !strings.HasPrefix(line, "..."):
			if snippet != "" {
				snippet += " "
			}
			snippet += line
		}
	}
	flush()
	return results
}

func (a *Adapter) searchKeenableMCP(ctx context.Context, query string, limit int) ([]searchResult, error) {
	if a.keenableMCPEndpoint == "" {
		return nil, fmt.Errorf("Keenable MCP 未配置")
	}
	body, err := a.post(ctx, a.keenableMCPEndpoint, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{
			"name": "search_web_pages",
			"arguments": map[string]any{
				"query": query,
			},
		},
	}, "application/json, text/event-stream")
	if err != nil {
		return nil, fmt.Errorf("Keenable MCP: %w", err)
	}
	response, err := decodeMCPResponse(body)
	if err != nil {
		return nil, fmt.Errorf("Keenable MCP: %w", err)
	}
	if response.Error != nil {
		return nil, fmt.Errorf("Keenable MCP 错误: %s", providerErrorDetail(response.Error.Message, "上游返回错误"))
	}
	text := mcpText(response)
	if response.Result != nil && response.Result.IsError {
		detail := providerErrorDetail(text, "上游返回错误")
		return nil, fmt.Errorf("Keenable MCP 错误: %s", detail)
	}
	results := parseKeenableMCPText(text, limit)
	if len(results) == 0 && mcpRateLimitPattern.MatchString(text) {
		detail := cleanSearchText(text, maxProviderErrorRunes)
		return nil, fmt.Errorf("Keenable MCP 触发限流: %s", detail)
	}
	return results, nil
}

var (
	keenableTitlePattern   = regexp.MustCompile(`^(?:\[[^\]]+\]\s*)?Title:\s*(.*)$`)
	keenableURLPattern     = regexp.MustCompile(`^(?:\[[^\]]+\]\s*)?URL:\s*(\S+)\s*$`)
	keenableSnippetPattern = regexp.MustCompile(`^(?:\[[^\]]+\]\s*)?Snippets:\s*(.*)$`)
)

func parseKeenableMCPText(text string, limit int) []searchResult {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	results := make([]searchResult, 0, limit)
	title, target, snippet := "", "", ""
	inSnippets := false
	flush := func() {
		if target == "" {
			title, snippet, inSnippets = "", "", false
			return
		}
		if result, ok := makeResult(title, target, snippet, "keenable"); ok && len(results) < limit {
			results = append(results, result)
		}
		title, target, snippet, inSnippets = "", "", "", false
	}
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if matches := keenableTitlePattern.FindStringSubmatch(line); matches != nil {
			flush()
			title = strings.TrimSpace(matches[1])
			continue
		}
		if matches := keenableURLPattern.FindStringSubmatch(line); matches != nil {
			target = matches[1]
			continue
		}
		if matches := keenableSnippetPattern.FindStringSubmatch(line); matches != nil {
			inSnippets = true
			if rest := strings.TrimSpace(matches[1]); rest != "" {
				snippet += " " + rest
			}
			continue
		}
		if inSnippets && line != "" {
			if snippet != "" {
				snippet += " "
			}
			snippet += line
		}
	}
	flush()
	return results
}

func (a *Adapter) searchFirecrawl(ctx context.Context, query string, limit int) ([]searchResult, error) {
	if a.firecrawlEndpoint == "" {
		return nil, fmt.Errorf("Firecrawl 未配置")
	}
	if limit > 10 {
		limit = 10
	}
	body, err := a.post(ctx, a.firecrawlEndpoint, map[string]any{
		"query": query, "limit": limit,
	}, "application/json")
	if err != nil {
		return nil, fmt.Errorf("Firecrawl: %w", err)
	}
	var response struct {
		Success bool   `json:"success"`
		Error   string `json:"error"`
		Data    struct {
			Web []struct {
				Title       string `json:"title"`
				URL         string `json:"url"`
				Description string `json:"description"`
			} `json:"web"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("Firecrawl 响应解析失败: %w", err)
	}
	if !response.Success {
		return nil, fmt.Errorf("Firecrawl API 错误: %s", providerErrorDetail(response.Error, "返回 success=false"))
	}
	results := make([]searchResult, 0, len(response.Data.Web))
	for _, item := range response.Data.Web {
		if result, ok := makeResult(item.Title, item.URL, item.Description, "firecrawl"); ok {
			results = append(results, result)
			if len(results) == limit {
				break
			}
		}
	}
	return results, nil
}

func providerErrorDetail(value, fallback string) string {
	detail := cleanSearchText(value, maxProviderErrorRunes)
	if detail == "" {
		return fallback
	}
	return detail
}
