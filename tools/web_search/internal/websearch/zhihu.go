package websearch

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	networkrequest "eucli-box/tools/web_search/internal/networkrequest"
	"eucli-box/tools/web_search/internal/types"
)

type zhihuAPIResponse struct {
	Code    int               `json:"Code"`
	Message string            `json:"Message"`
	Data    zhihuResponseData `json:"Data"`
}

type zhihuResponseData struct {
	Items []zhihuAPIItem `json:"Items"`
}

type zhihuAPIItem struct {
	Title        string `json:"Title"`
	URL          string `json:"Url"`
	AuthorName   string `json:"AuthorName"`
	ContentText  string `json:"ContentText"`
	VoteUpCount  int    `json:"VoteUpCount"`
	CommentCount int    `json:"CommentCount"`
	EditTime     any    `json:"EditTime"`
}

type zhihuNormalizedItem struct {
	Title        string `json:"title"`
	URL          string `json:"url"`
	AuthorName   string `json:"authorName"`
	Summary      string `json:"summary"`
	VoteUpCount  int    `json:"voteUpCount,omitempty"`
	CommentCount int    `json:"commentCount,omitempty"`
	EditTime     any    `json:"editTime,omitempty"`
}

type zhihuSourceItem struct {
	Rank       int    `json:"rank"`
	Title      string `json:"title"`
	URL        string `json:"url"`
	Snippet    string `json:"snippet"`
	AuthorName string `json:"authorName"`
}

func callZhihu(ctx context.Context, network networkrequest.System, provider ProviderConfig, request searchRequest, input types.ToolExecutionInput) (searchResponse, error) {
	secret, err := providerAPIKey(provider, input)
	if err != nil {
		return searchResponse{}, err
	}
	endpoint, err := zhihuEndpoint(provider, request.ZhihuSearchType)
	if err != nil {
		return searchResponse{}, err
	}
	requestURL, err := zhihuSearchURL(endpoint, request)
	if err != nil {
		return searchResponse{}, err
	}
	resp, err := network.Do(ctx, types.HTTPRequest{
		Method: http.MethodGet,
		URL:    requestURL,
		Headers: map[string]string{
			"Authorization":       "Bearer " + secret,
			"X-Request-Timestamp": fmt.Sprint(time.Now().Unix()),
		},
		BodyKind: types.HTTPBodyNone,
		Timeout:  time.Duration(request.TimeoutMs) * time.Millisecond,
	})
	if err != nil {
		return searchResponse{Provider: provider.ID, Query: request.Query, Metadata: map[string]any{"searchType": request.ZhihuSearchType}}, fmt.Errorf("%s request failed: %w", provider.ID, err)
	}
	durationMs := resp.Duration.Milliseconds()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return searchResponse{
			Provider:   provider.ID,
			Query:      request.Query,
			Metadata:   map[string]any{"searchType": request.ZhihuSearchType},
			StatusCode: resp.StatusCode,
			DurationMs: durationMs,
		}, fmt.Errorf("%s returned status %d: %s", provider.ID, resp.StatusCode, truncateText(string(resp.Body), 500))
	}
	var raw zhihuAPIResponse
	if err := json.Unmarshal(resp.Body, &raw); err != nil {
		return searchResponse{
			Provider:   provider.ID,
			Query:      request.Query,
			Metadata:   map[string]any{"searchType": request.ZhihuSearchType},
			StatusCode: resp.StatusCode,
			DurationMs: durationMs,
		}, fmt.Errorf("decode %s response: %w", provider.ID, err)
	}
	items := normalizeZhihuItems(raw, request.ZhihuSearchType)
	metadata := map[string]any{
		"searchType": request.ZhihuSearchType,
		"code":       raw.Code,
		"apiMessage": raw.Message,
		"sources":    buildZhihuSources(items),
		"items":      items,
	}
	if raw.Code != 0 {
		return searchResponse{
			Provider:   provider.ID,
			Query:      request.Query,
			Metadata:   metadata,
			StatusCode: resp.StatusCode,
			DurationMs: durationMs,
		}, fmt.Errorf("%s returned code %d: %s", provider.ID, raw.Code, raw.Message)
	}
	return searchResponse{
		Provider:   provider.ID,
		Query:      request.Query,
		Results:    toZhihuSearchResults(items, request.ZhihuSearchType),
		Metadata:   metadata,
		StatusCode: resp.StatusCode,
		DurationMs: durationMs,
	}, nil
}

func zhihuEndpoint(provider ProviderConfig, searchType string) (string, error) {
	endpoint := strings.TrimSpace(provider.Endpoints[searchType])
	if endpoint == "" {
		return "", fmt.Errorf("provider %q endpoint %q is not configured", provider.ID, searchType)
	}
	if isAbsoluteURL(endpoint) {
		return endpoint, nil
	}
	return strings.TrimRight(provider.Endpoint, "/") + endpoint, nil
}

func zhihuSearchURL(endpoint string, request searchRequest) (string, error) {
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("search endpoint must be an absolute URL")
	}
	params := parsed.Query()
	params.Set("Query", request.Query)
	params.Set("Count", fmt.Sprint(request.MaxResults))
	parsed.RawQuery = params.Encode()
	return parsed.String(), nil
}

func normalizeZhihuItems(raw zhihuAPIResponse, searchType string) []zhihuNormalizedItem {
	items := make([]zhihuNormalizedItem, 0, len(raw.Data.Items))
	for _, item := range raw.Data.Items {
		normalized := zhihuNormalizedItem{
			Title:      item.Title,
			URL:        item.URL,
			AuthorName: item.AuthorName,
			Summary:    item.ContentText,
			EditTime:   item.EditTime,
		}
		if searchType == zhihuSearchTypeSite {
			normalized.VoteUpCount = item.VoteUpCount
			normalized.CommentCount = item.CommentCount
		}
		items = append(items, normalized)
	}
	return items
}

func buildZhihuSources(items []zhihuNormalizedItem) []zhihuSourceItem {
	sources := make([]zhihuSourceItem, 0, len(items))
	for index, item := range items {
		sources = append(sources, zhihuSourceItem{
			Rank:       index + 1,
			Title:      item.Title,
			URL:        item.URL,
			Snippet:    item.Summary,
			AuthorName: item.AuthorName,
		})
	}
	return sources
}

func toZhihuSearchResults(items []zhihuNormalizedItem, searchType string) []searchResult {
	results := make([]searchResult, 0, len(items))
	hasEngagement := searchType == zhihuSearchTypeSite
	for _, item := range items {
		results = append(results, searchResult{
			Title:         item.Title,
			URL:           item.URL,
			Author:        item.AuthorName,
			Snippet:       item.Summary,
			Content:       item.Summary,
			EditTime:      zhihuEditTimeString(item.EditTime),
			HasEngagement: hasEngagement,
			VoteUpCount:   item.VoteUpCount,
			CommentCount:  item.CommentCount,
		})
	}
	return results
}

func zhihuEditTimeString(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(typed)
	case float64:
		if typed == 0 {
			return ""
		}
		return fmt.Sprintf("%.0f", typed)
	case int:
		if typed == 0 {
			return ""
		}
		return fmt.Sprint(typed)
	case int64:
		if typed == 0 {
			return ""
		}
		return fmt.Sprint(typed)
	default:
		return fmt.Sprint(typed)
	}
}
