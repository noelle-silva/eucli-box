package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	// apiTimeout 是单次非流式 HTTP 调用的时限。
	apiTimeout = 60 * time.Second
	// streamTimeout 是单次正常流式 SSE 调用的时限。
	streamTimeout = 90 * time.Second
	// anthropicVersionHeaderValue 是 Anthropic 客户端请求固定携带的协议版本。
	anthropicVersionHeaderValue = "2023-06-01"
	// redactedHeaderValue 是请求留痕对敏感请求头的脱敏占位。
	redactedHeaderValue = "[REDACTED]"
)

// credentialHeader 标识中转请求使用哪种凭证头。
type credentialHeader string

const (
	// credentialBearer 表示 Authorization: Bearer <key>。
	credentialBearer credentialHeader = "bearer"
	// credentialAPIKey 表示 x-api-key: <key>。
	credentialAPIKey credentialHeader = "x-api-key"
)

// httpResult 是一次 HTTP 调用的完整结果。
type httpResult struct {
	Status int
	Header http.Header
	Body   []byte
}

// excerpt 截断过长响应片段，保留可定位的错误上下文。
func (r httpResult) excerpt() string {
	return excerptText(r.Body)
}

// excerptText 截断过长文本，保留可定位的错误上下文。
func excerptText(payload []byte) string {
	const limit = 400
	text := strings.TrimSpace(string(payload))
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "…"
}

// statusError 把非预期状态码统一描述为带响应片段的错误。
func statusError(label string, result httpResult) error {
	return fmt.Errorf("%s 返回 %d：%s", label, result.Status, result.excerpt())
}

// directClient 直连租约 api 端口，统一携带网关直连固定 Key。
type directClient struct {
	baseURL string
	key     string
	client  *http.Client
}

// newDirectClient 依赖租约 api 端口构造直连管理客户端。
func newDirectClient(port int, key string) (*directClient, error) {
	baseURL, err := localBaseURL(port)
	if err != nil {
		return nil, err
	}
	return &directClient{
		baseURL: baseURL,
		key:     key,
		client:  &http.Client{Timeout: apiTimeout},
	}, nil
}

// request 发起一次直连管理调用并读回完整响应。
func (c *directClient) request(ctx context.Context, method string, path string, body any) (httpResult, error) {
	payload, err := encodeBody(body)
	if err != nil {
		return httpResult{}, err
	}
	request, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return httpResult{}, fmt.Errorf("构造请求 %s %s 失败：%w", method, path, err)
	}
	request.Header.Set("Authorization", "Bearer "+c.key)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := c.client.Do(request)
	if err != nil {
		return httpResult{}, fmt.Errorf("请求 %s %s 失败：%w", method, path, err)
	}
	defer func() { _ = response.Body.Close() }()
	responseBody, err := io.ReadAll(response.Body)
	if err != nil {
		return httpResult{}, fmt.Errorf("读取 %s %s 响应失败：%w", method, path, err)
	}
	return httpResult{Status: response.StatusCode, Header: response.Header.Clone(), Body: responseBody}, nil
}

// data 发起一次直连管理调用，要求 2xx 并返回成功信封中的 data 原文。
func (c *directClient) data(ctx context.Context, method string, path string, body any, wantStatus int) (json.RawMessage, error) {
	result, err := c.request(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	if result.Status != wantStatus {
		return nil, statusError(method+" "+path, result)
	}
	return decodeEnvelope(result)
}

// decodeEnvelope 解析网关统一信封并返回 data 原文。
func decodeEnvelope(result httpResult) (json.RawMessage, error) {
	var envelope struct {
		Data  json.RawMessage `json:"data"`
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(result.Body, &envelope); err != nil {
		return nil, fmt.Errorf("解析响应信封失败：%w（%s）", err, result.excerpt())
	}
	if len(envelope.Error) > 0 && string(envelope.Error) != "null" {
		return nil, fmt.Errorf("响应返回错误：%s", excerptText(envelope.Error))
	}
	return envelope.Data, nil
}

// decodeData 把统一信封中的 data 解码到 target。
func decodeData[T any](result httpResult) (T, error) {
	var target T
	data, err := decodeEnvelope(result)
	if err != nil {
		return target, err
	}
	if len(data) == 0 {
		return target, errors.New("响应缺少 data")
	}
	if err := json.Unmarshal(data, &target); err != nil {
		return target, fmt.Errorf("解析 data 失败：%w（%s）", err, excerptText(data))
	}
	return target, nil
}

// encodeBody 把请求体编码为 JSON；nil 表示无请求体，[]byte 与 RawMessage 原样透传。
func encodeBody(body any) ([]byte, error) {
	switch typed := body.(type) {
	case nil:
		return nil, nil
	case []byte:
		return typed, nil
	case json.RawMessage:
		return typed, nil
	default:
		payload, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("编码请求体失败：%w", err)
		}
		return payload, nil
	}
}

// relayClient 访问中转端点：同一台业务端上可分别指向直连端口与长期端口。
type relayClient struct {
	baseURL string
	key     string
	client  *http.Client
}

// newRelayClient 依赖端口与中转密钥构造中转客户端。
func newRelayClient(port int, key string) (*relayClient, error) {
	baseURL, err := localBaseURL(port)
	if err != nil {
		return nil, err
	}
	return &relayClient{baseURL: baseURL, key: key, client: &http.Client{}}, nil
}

// send 发起一次中转 HTTP 调用；body 为 nil 时不设置请求体。
func (c *relayClient) send(
	ctx context.Context,
	method string,
	path string,
	header credentialHeader,
	credential string,
	anthropicVersion bool,
	body []byte,
) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("构造中转请求 %s %s 失败：%w", method, path, err)
	}
	if credential != "" {
		if header == credentialAPIKey {
			request.Header.Set("x-api-key", credential)
		} else {
			request.Header.Set("Authorization", "Bearer "+credential)
		}
	}
	if anthropicVersion {
		request.Header.Set("anthropic-version", anthropicVersionHeaderValue)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := c.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("请求中转端点 %s %s 失败：%w", method, path, err)
	}
	return response, nil
}

// request 发起一次中转调用并读回完整响应体。
func (c *relayClient) request(
	ctx context.Context,
	method string,
	path string,
	header credentialHeader,
	credential string,
	anthropicVersion bool,
	body []byte,
) (httpResult, error) {
	response, err := c.send(ctx, method, path, header, credential, anthropicVersion, body)
	if err != nil {
		return httpResult{}, err
	}
	defer func() { _ = response.Body.Close() }()
	responseBody, err := io.ReadAll(response.Body)
	if err != nil {
		return httpResult{}, fmt.Errorf("读取中转响应 %s %s 失败：%w", method, path, err)
	}
	return httpResult{Status: response.StatusCode, Header: response.Header.Clone(), Body: responseBody}, nil
}

// localBaseURL 把本机端口规范成 HTTP 基础地址。
func localBaseURL(port int) (string, error) {
	if port < 1 || port > 65535 {
		return "", fmt.Errorf("端口 %d 非法", port)
	}
	return "http://127.0.0.1:" + strconv.Itoa(port), nil
}

// sseEvent 是一条已解析的 SSE 事件。
type sseEvent struct {
	Name string
	Data string
}

// sseReader 增量读取 SSE 事件流。
type sseReader struct {
	reader *bufio.Reader
}

// newSSEReader 包装底层响应体。
func newSSEReader(reader io.Reader) *sseReader {
	return &sseReader{reader: bufio.NewReader(reader)}
}

// next 读取下一条完整事件；流正常结束时返回 io.EOF。
func (r *sseReader) next() (sseEvent, error) {
	name := ""
	dataLines := make([]string, 0, 1)
	for {
		line, readErr := r.reader.ReadString('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return sseEvent{}, readErr
		}
		trimmed := strings.TrimSuffix(line, "\n")
		trimmed = strings.TrimSuffix(trimmed, "\r")
		if trimmed == "" {
			if len(dataLines) == 0 {
				if errors.Is(readErr, io.EOF) {
					return sseEvent{}, io.EOF
				}
				name = ""
				continue
			}
			return sseEvent{Name: name, Data: strings.Join(dataLines, "\n")}, nil
		}
		if strings.HasPrefix(trimmed, "event:") {
			name = strings.TrimSpace(strings.TrimPrefix(trimmed, "event:"))
		}
		if strings.HasPrefix(trimmed, "data:") {
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(trimmed, "data:")))
		}
		if errors.Is(readErr, io.EOF) {
			if len(dataLines) == 0 {
				return sseEvent{}, io.EOF
			}
			return sseEvent{Name: name, Data: strings.Join(dataLines, "\n")}, nil
		}
	}
}

// readAllSSE 读到流结束并返回全部事件；请求上下文取消时立即返回。
func readAllSSE(ctx context.Context, body io.Reader) ([]sseEvent, error) {
	reader := newSSEReader(body)
	events := make([]sseEvent, 0, 16)
	for {
		if err := ctx.Err(); err != nil {
			return events, err
		}
		event, err := reader.next()
		if errors.Is(err, io.EOF) {
			return events, nil
		}
		if err != nil {
			return events, err
		}
		events = append(events, event)
	}
}

// errSSEWaitTimeout 表示在限定时间内没有读到期望的 SSE 事件。
var errSSEWaitTimeout = errors.New("等待 SSE 事件超时")

// readEventWithin 在限定时间内读取一条事件；超时返回 errSSEWaitTimeout。
// 调用方在超时后必须取消请求或关闭响应体，让被阻塞的读取协程退出。
func readEventWithin(reader *sseReader, timeout time.Duration) (sseEvent, error) {
	type readResult struct {
		event sseEvent
		err   error
	}
	results := make(chan readResult, 1)
	go func() {
		event, err := reader.next()
		results <- readResult{event: event, err: err}
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case result := <-results:
		return result.event, result.err
	case <-timer.C:
		return sseEvent{}, errSSEWaitTimeout
	}
}

// waitForOpenAIContentEvent 持续读取直到出现带正文增量的 OpenAI SSE 数据帧。
func waitForOpenAIContentEvent(reader *sseReader, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return errSSEWaitTimeout
		}
		event, err := readEventWithin(reader, remaining)
		if err != nil {
			return err
		}
		if openAIEventHasContent(event) {
			return nil
		}
	}
}

// openAIEventHasContent 判断一条 SSE 数据帧是否携带非空正文增量。
func openAIEventHasContent(event sseEvent) bool {
	if event.Data == "" || event.Data == "[DONE]" {
		return false
	}
	var chunk struct {
		Choices []struct {
			Delta struct {
				Content *string `json:"content"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if err := json.Unmarshal([]byte(event.Data), &chunk); err != nil {
		return false
	}
	for _, choice := range chunk.Choices {
		if choice.Delta.Content != nil && *choice.Delta.Content != "" {
			return true
		}
	}
	return false
}

// drainSSEUntilEOF 在指定期限内把剩余事件读完；返回是否在期限内正常结束。
func drainSSEUntilEOF(reader *sseReader, deadline time.Time) (bool, error) {
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return false, nil
		}
		_, err := readEventWithin(reader, remaining)
		if errors.Is(err, io.EOF) {
			return true, nil
		}
		if errors.Is(err, errSSEWaitTimeout) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
	}
}
