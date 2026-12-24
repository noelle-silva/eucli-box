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

const httpTimeout = 30 * time.Second

type httpResult struct {
	Status int
	Body   []byte
}

type apiClient struct {
	baseURL string
	key     string
	client  *http.Client
}

func newAPIClient(port int, key string) (*apiClient, error) {
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("非法端口：%d", port)
	}
	return &apiClient{
		baseURL: "http://127.0.0.1:" + strconv.Itoa(port),
		key:     key,
		client:  &http.Client{Timeout: httpTimeout},
	}, nil
}

func (c *apiClient) doJSON(ctx context.Context, method string, path string, body any) (httpResult, error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return httpResult{}, fmt.Errorf("编码 %s %s 请求体失败：%w", method, path, err)
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return httpResult{}, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return httpResult{}, err
	}
	payload, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if readErr != nil {
		return httpResult{}, readErr
	}
	return httpResult{Status: resp.StatusCode, Body: payload}, nil
}

func (c *apiClient) doJSONWithHeaders(ctx context.Context, method string, path string, headers map[string]string, body any) (httpResult, error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return httpResult{}, err
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return httpResult{}, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return httpResult{}, err
	}
	payload, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if readErr != nil {
		return httpResult{}, readErr
	}
	return httpResult{Status: resp.StatusCode, Body: payload}, nil
}

func (c *apiClient) uploadArchive(ctx context.Context, path string, archiveBytes []byte) (httpResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(archiveBytes))
	if err != nil {
		return httpResult{}, err
	}
	req.Header.Set("Content-Type", "application/zip")
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return httpResult{}, err
	}
	payload, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if readErr != nil {
		return httpResult{}, readErr
	}
	return httpResult{Status: resp.StatusCode, Body: payload}, nil
}

func decodeEnvelopeData[T any](res httpResult, method string, path string) (T, error) {
	var zero T
	if res.Status != http.StatusOK && res.Status != http.StatusCreated {
		return zero, fmt.Errorf("%s %s 返回 HTTP %d：%s", method, path, res.Status, excerpt(res.Body))
	}
	var env struct {
		Data  json.RawMessage `json:"data"`
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(res.Body, &env); err != nil {
		return zero, fmt.Errorf("解析 %s %s 响应失败：%w（%s）", method, path, err, excerpt(res.Body))
	}
	if len(env.Error) > 0 && string(env.Error) != "null" {
		return zero, fmt.Errorf("%s %s 返回业务错误：%s", method, path, excerpt(env.Error))
	}
	var out T
	if err := json.Unmarshal(env.Data, &out); err != nil {
		return zero, fmt.Errorf("解码 %s %s 的 data 失败：%w", method, path, err)
	}
	return out, nil
}

type sseEvent struct {
	Name string
	Data string
}

func parseSSEEvents(payload []byte) ([]sseEvent, error) {
	scanner := bufio.NewScanner(bytes.NewReader(payload))
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	var (
		events    []sseEvent
		eventName string
		dataLines []string
	)
	flush := func() {
		if eventName == "" && len(dataLines) == 0 {
			return
		}
		events = append(events, sseEvent{
			Name: eventName,
			Data: strings.Join(dataLines, "\n"),
		})
		eventName = ""
		dataLines = nil
	}
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if line == "" {
			flush()
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			eventName = value
		case "data":
			dataLines = append(dataLines, value)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	flush()
	if len(events) == 0 {
		return nil, errors.New("SSE 响应未包含任何事件帧")
	}
	return events, nil
}

func excerpt(payload []byte) string {
	const limit = 400
	text := strings.TrimSpace(string(payload))
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}
