package websearch

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"eucli-box/tools/web_search/internal/types"
)

func TestExecuteSearchesTavilyProvider(t *testing.T) {
	var received map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Fatalf("method = %s", r.Method)
		}
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Fatalf("Decode() error = %v", err)
		}
		_, _ = w.Write([]byte(`{"query":"golang","results":[{"title":"Go","url":"https://go.dev","content":"Go language","score":0.95}]}`))
	}))
	defer server.Close()
	fixture := newWebSearchFixture(t, server.URL, "http://127.0.0.1/anysearch", "http://127.0.0.1")
	result := Execute(context.Background(), types.ToolExecutionInput{Arguments: map[string]any{"query": "golang", "provider": "tavily", "maxResults": 3, "searchDepth": "advanced"}, UserConfig: map[string]any{"tavilyApiKey": "tvly-test"}, DefaultConfig: map[string]any{"maxOutputChars": 20000}, ToolBodyDirectory: fixture.toolDir})
	if result.Status != types.ToolStatusSuccess {
		t.Fatalf("result = %#v", result)
	}
	if received["api_key"] != "tvly-test" || received["search_depth"] != "advanced" || received["max_results"] != float64(3) {
		t.Fatalf("request = %#v", received)
	}
	if !strings.Contains(result.Content, "[Go](https://go.dev)") || result.Metadata["provider"] != "tavily" {
		t.Fatalf("result = %#v", result)
	}
}

func TestExecuteSearchesAnySearchProviderAnonymously(t *testing.T) {
	var authHeader string
	var received map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader = r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Fatalf("Decode() error = %v", err)
		}
		_, _ = w.Write([]byte(`{"code":0,"message":"success","data":{"results":[{"title":"AnySearch","url":"https://anysearch.com","snippet":"AI search"}],"metadata":{"request_id":"req-1","total_results":1,"search_time_ms":42}}}`))
	}))
	defer server.Close()
	fixture := newWebSearchFixture(t, "http://127.0.0.1/tavily", server.URL, "http://127.0.0.1")
	result := Execute(context.Background(), types.ToolExecutionInput{Arguments: map[string]any{"query": "agent search", "provider": "anysearch", "domain": "code", "tag": "code.doc", "contentTypes": []any{"web", "doc"}}, DefaultConfig: map[string]any{"maxOutputChars": 20000}, ToolBodyDirectory: fixture.toolDir})
	if result.Status != types.ToolStatusSuccess {
		t.Fatalf("result = %#v", result)
	}
	if authHeader != "" {
		t.Fatalf("auth header = %q", authHeader)
	}
	if received["domain"] != "code" || received["tag"] != "code.doc" {
		t.Fatalf("request = %#v", received)
	}
	providerMetadata, ok := result.Metadata["providerMetadata"].(map[string]any)
	if !ok || providerMetadata["request_id"] != "req-1" || !strings.Contains(result.Content, "AnySearch") {
		t.Fatalf("result = %#v", result)
	}
}

func TestExecuteUsesAnySearchDefaultProvider(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":0,"message":"success","data":{"results":[{"title":"Default","url":"https://anysearch.com","snippet":"default provider"}],"metadata":{}}}`))
	}))
	defer server.Close()
	fixture := newWebSearchFixture(t, "http://127.0.0.1/tavily", server.URL, "http://127.0.0.1")
	result := Execute(context.Background(), types.ToolExecutionInput{Arguments: map[string]any{"query": "default provider"}, DefaultConfig: map[string]any{"provider": "anysearch", "maxOutputChars": 20000}, ToolBodyDirectory: fixture.toolDir})
	if result.Status != types.ToolStatusSuccess || result.Metadata["provider"] != "anysearch" || !strings.Contains(result.Content, "Default") {
		t.Fatalf("result = %#v", result)
	}
}

func TestExecuteSearchesZhihuSiteProvider(t *testing.T) {
	var method string
	var path string
	var query string
	var count string
	var authHeader string
	var timestampHeader string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		path = r.URL.Path
		query = r.URL.Query().Get("Query")
		count = r.URL.Query().Get("Count")
		authHeader = r.Header.Get("Authorization")
		timestampHeader = r.Header.Get("X-Request-Timestamp")
		_, _ = w.Write([]byte(`{"Code":0,"Message":"success","Data":{"Items":[{"Title":"AI Agent 应用实践","Url":"https://www.zhihu.com/question/1","AuthorName":"知乎用户","ContentText":"实践摘要","VoteUpCount":12,"CommentCount":3,"EditTime":1710000000}]}}`))
	}))
	defer server.Close()
	fixture := newWebSearchFixture(t, "http://127.0.0.1/tavily", "http://127.0.0.1/anysearch", server.URL)

	result := Execute(context.Background(), types.ToolExecutionInput{
		Arguments:         map[string]any{"query": "AI Agent", "provider": "zhihu", "maxResults": 3},
		UserConfig:        map[string]any{"zhihuAccessSecret": "zhihu-secret"},
		DefaultConfig:     map[string]any{"maxOutputChars": 20000, "zhihuSearchType": "zhihu_search"},
		ToolBodyDirectory: fixture.toolDir,
	})
	if result.Status != types.ToolStatusSuccess {
		t.Fatalf("result = %#v", result)
	}
	if method != http.MethodGet || path != "/api/v1/content/zhihu_search" || query != "AI Agent" || count != "3" {
		t.Fatalf("request method=%q path=%q query=%q count=%q", method, path, query, count)
	}
	if authHeader != "Bearer zhihu-secret" || timestampHeader == "" {
		t.Fatalf("auth=%q timestamp=%q", authHeader, timestampHeader)
	}
	if !strings.Contains(result.Content, "[AI Agent 应用实践](https://www.zhihu.com/question/1)") ||
		!strings.Contains(result.Content, "Author: 知乎用户") ||
		!strings.Contains(result.Content, "Votes/Comments: 12 / 3") ||
		!strings.Contains(result.Content, "Edit time: 1710000000") ||
		!strings.Contains(result.Content, "Search Type: `zhihu_search`") {
		t.Fatalf("content = %s", result.Content)
	}
	providerMetadata, ok := result.Metadata["providerMetadata"].(map[string]any)
	if !ok || result.Metadata["provider"] != "zhihu" || providerMetadata["searchType"] != zhihuSearchTypeSite || providerMetadata["code"] != 0 {
		t.Fatalf("metadata = %#v", result.Metadata)
	}
}

func TestExecuteSearchesZhihuGlobalViaAliasAndUserConfigDefault(t *testing.T) {
	var path string
	var count string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		count = r.URL.Query().Get("Count")
		_, _ = w.Write([]byte(`{"Code":0,"Message":"success","Data":{"Items":[{"Title":"Global result","Url":"https://www.zhihu.com/pin/1","AuthorName":"作者","ContentText":"全局摘要","EditTime":"2026-01-01"}]}}`))
	}))
	defer server.Close()
	fixture := newWebSearchFixture(t, "http://127.0.0.1/tavily", "http://127.0.0.1/anysearch", server.URL)

	result := Execute(context.Background(), types.ToolExecutionInput{
		Arguments:         map[string]any{"query": "rave", "provider": "zhihu", "zhihuSearchType": "global", "maxResults": 18},
		UserConfig:        map[string]any{"zhihuAccessSecret": "zhihu-secret"},
		ToolBodyDirectory: fixture.toolDir,
	})
	if result.Status != types.ToolStatusSuccess {
		t.Fatalf("result = %#v", result)
	}
	if path != "/api/v1/content/global_search" || count != "18" {
		t.Fatalf("request path=%q count=%q", path, count)
	}
	if strings.Contains(result.Content, "Votes/Comments") || !strings.Contains(result.Content, "Edit time: 2026-01-01") {
		t.Fatalf("content = %s", result.Content)
	}
	providerMetadata, ok := result.Metadata["providerMetadata"].(map[string]any)
	if !ok || providerMetadata["searchType"] != zhihuSearchTypeGlobal {
		t.Fatalf("metadata = %#v", result.Metadata)
	}

	// 验证用户配置中的 zhihuSearchType 在模型未显式传入时生效。
	path = ""
	result = Execute(context.Background(), types.ToolExecutionInput{
		Arguments:         map[string]any{"query": "rave", "provider": "zhihu", "maxResults": 12},
		UserConfig:        map[string]any{"zhihuAccessSecret": "zhihu-secret", "zhihuSearchType": "global_search"},
		ToolBodyDirectory: fixture.toolDir,
	})
	if result.Status != types.ToolStatusSuccess || path != "/api/v1/content/global_search" {
		t.Fatalf("userConfig default result = %#v, path = %q", result, path)
	}
}

func TestExecuteFailsWhenTavilyKeyMissing(t *testing.T) {
	fixture := newWebSearchFixture(t, "http://127.0.0.1/tavily", "http://127.0.0.1/anysearch", "http://127.0.0.1")
	result := Execute(context.Background(), types.ToolExecutionInput{Arguments: map[string]any{"query": "golang", "provider": "tavily"}, ToolBodyDirectory: fixture.toolDir})
	if result.Status != types.ToolStatusFailed || !strings.Contains(result.Error, "requires API key") {
		t.Fatalf("result = %#v", result)
	}
}

func TestExecuteFailsWhenZhihuSecretMissing(t *testing.T) {
	fixture := newWebSearchFixture(t, "http://127.0.0.1/tavily", "http://127.0.0.1/anysearch", "http://127.0.0.1")
	result := Execute(context.Background(), types.ToolExecutionInput{Arguments: map[string]any{"query": "AI Agent", "provider": "zhihu"}, ToolBodyDirectory: fixture.toolDir})
	if result.Status != types.ToolStatusFailed || !strings.Contains(result.Error, "requires API key") {
		t.Fatalf("result = %#v", result)
	}
}

func TestExecuteRejectsInvalidZhihuSearchType(t *testing.T) {
	fixture := newWebSearchFixture(t, "http://127.0.0.1/tavily", "http://127.0.0.1/anysearch", "http://127.0.0.1")
	result := Execute(context.Background(), types.ToolExecutionInput{
		Arguments:         map[string]any{"query": "AI Agent", "provider": "zhihu", "zhihuSearchType": "bad"},
		UserConfig:        map[string]any{"zhihuAccessSecret": "zhihu-secret"},
		ToolBodyDirectory: fixture.toolDir,
	})
	if result.Status != types.ToolStatusFailed || !strings.Contains(result.Error, "zhihu_search or global_search") {
		t.Fatalf("result = %#v", result)
	}
}

func TestExecuteFailsWhenZhihuAPIReportsError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"Code":401,"Message":"invalid secret","Data":{"Items":[]}}`))
	}))
	defer server.Close()
	fixture := newWebSearchFixture(t, "http://127.0.0.1/tavily", "http://127.0.0.1/anysearch", server.URL)

	result := Execute(context.Background(), types.ToolExecutionInput{
		Arguments:         map[string]any{"query": "AI Agent", "provider": "zhihu"},
		UserConfig:        map[string]any{"zhihuAccessSecret": "zhihu-secret"},
		ToolBodyDirectory: fixture.toolDir,
	})
	providerMetadata, ok := result.Metadata["providerMetadata"].(map[string]any)
	if result.Status != types.ToolStatusFailed || !strings.Contains(result.Error, "invalid secret") || !ok || providerMetadata["code"] != 401 {
		t.Fatalf("result = %#v", result)
	}
}

func TestExecuteRejectsProviderMaxResults(t *testing.T) {
	fixture := newWebSearchFixture(t, "http://127.0.0.1/tavily", "http://127.0.0.1/anysearch", "http://127.0.0.1")
	result := Execute(context.Background(), types.ToolExecutionInput{Arguments: map[string]any{"query": "golang", "provider": "tavily", "maxResults": 21}, UserConfig: map[string]any{"tavilyApiKey": "tvly-test"}, ToolBodyDirectory: fixture.toolDir})
	if result.Status != types.ToolStatusFailed || !strings.Contains(result.Error, "between 1 and 20") {
		t.Fatalf("result = %#v", result)
	}

	result = Execute(context.Background(), types.ToolExecutionInput{
		Arguments:         map[string]any{"query": "AI Agent", "provider": "zhihu", "zhihuSearchType": "zhihu_search", "maxResults": 11},
		UserConfig:        map[string]any{"zhihuAccessSecret": "zhihu-secret"},
		ToolBodyDirectory: fixture.toolDir,
	})
	if result.Status != types.ToolStatusFailed || !strings.Contains(result.Error, "between 1 and 10") {
		t.Fatalf("zhihu site limit result = %#v", result)
	}

	result = Execute(context.Background(), types.ToolExecutionInput{
		Arguments:         map[string]any{"query": "AI Agent", "provider": "zhihu", "zhihuSearchType": "global_search", "maxResults": 21},
		UserConfig:        map[string]any{"zhihuAccessSecret": "zhihu-secret"},
		ToolBodyDirectory: fixture.toolDir,
	})
	if result.Status != types.ToolStatusFailed || !strings.Contains(result.Error, "between 1 and 20") {
		t.Fatalf("zhihu global limit result = %#v", result)
	}
}

func TestLoadRepositoryConfigIncludesZhihuProvider(t *testing.T) {
	config, err := loadConfig(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("loadConfig() error = %v", err)
	}
	provider, err := selectProvider(config, "zhihu")
	if err != nil {
		t.Fatalf("selectProvider(zhihu) error = %v", err)
	}
	if provider.Kind != providerKindZhihu || provider.SearchTypeMaxResults[zhihuSearchTypeSite] != 10 || provider.SearchTypeMaxResults[zhihuSearchTypeGlobal] != 20 {
		t.Fatalf("provider = %#v", provider)
	}
}

type webSearchFixture struct {
	toolDir string
}

func newWebSearchFixture(t *testing.T, tavilyEndpoint string, anySearchEndpoint string, zhihuBaseURL string) webSearchFixture {
	t.Helper()
	toolDir := t.TempDir()
	config := Config{
		DefaultProvider:             "anysearch",
		AllowModelProviderSelection: true,
		Providers: []ProviderConfig{
			{ID: "tavily", Kind: providerKindTavily, Enabled: true, Endpoint: tavilyEndpoint, APIKeyEnv: "TAVILY_API_KEY", APIKeyUserConfig: "tavilyApiKey", MaxResults: 20},
			{ID: "anysearch", Kind: providerKindAnySearch, Enabled: true, Endpoint: anySearchEndpoint, APIKeyEnv: "ANYSEARCH_API_KEY", APIKeyUserConfig: "anysearchApiKey", AnonymousAllowed: true, MaxResults: 100},
			{
				ID:               "zhihu",
				Kind:             providerKindZhihu,
				Enabled:          true,
				Endpoint:         zhihuBaseURL,
				Endpoints:        map[string]string{zhihuSearchTypeSite: "/api/v1/content/zhihu_search", zhihuSearchTypeGlobal: "/api/v1/content/global_search"},
				APIKeyEnv:        "ZHIHU_ACCESS_SECRET",
				APIKeyUserConfig: "zhihuAccessSecret",
				MaxResults:       20,
				SearchTypeMaxResults: map[string]int{
					zhihuSearchTypeSite:   10,
					zhihuSearchTypeGlobal: 20,
				},
			},
		},
		Limits: LimitsConfig{DefaultMaxResults: 5, MaxResults: 100, MaxOutputChars: 20000},
	}
	payload, err := json.Marshal(config)
	if err != nil {
		t.Fatalf("Marshal(config) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(toolDir, "config.json"), payload, 0o644); err != nil {
		t.Fatalf("WriteFile(config) error = %v", err)
	}
	return webSearchFixture{toolDir: toolDir}
}
