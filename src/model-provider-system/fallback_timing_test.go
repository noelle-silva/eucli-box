package modelprovider

import (
	"context"
	"testing"
	"time"

	apperrors "eucli-box/pkg/errors"
	"eucli-box/pkg/types"
)

type delayedHostNetwork struct {
	delays map[string]time.Duration
	inner  *fakeNetwork
}

func (n *delayedHostNetwork) sleepFor(ctx context.Context, rawURL string) error {
	delay := n.delays[hostOfURL(rawURL)]
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (n *delayedHostNetwork) Do(ctx context.Context, req types.HTTPRequest) (types.HTTPResponse, error) {
	if err := n.sleepFor(ctx, req.URL); err != nil {
		return types.HTTPResponse{}, err
	}
	return n.inner.Do(ctx, req)
}

func (n *delayedHostNetwork) DoStream(ctx context.Context, req types.HTTPRequest, onChunk types.HTTPStreamHandler) (types.HTTPResponse, error) {
	if err := n.sleepFor(ctx, req.URL); err != nil {
		return types.HTTPResponse{}, err
	}
	return n.inner.DoStream(ctx, req, onChunk)
}

func delayedGroupFixture(t *testing.T, delays map[string]time.Duration) (System, *fakeNetwork, []string) {
	t.Helper()
	storage := newFakeProviderStorage()
	hosts := []string{"member-0.test", "member-1.test"}
	members := make([]types.ModelGroupMember, 0, len(hosts))
	for index, host := range hosts {
		id := "provider-" + string(rune('0'+index))
		provider := testOpenAIProvider()
		provider.ID = id
		provider.Name = id
		provider.BaseURL = "https://" + host + "/v1"
		provider.RegisteredModels = []types.ProviderRegisteredModel{{ID: "exposed", SourceModelID: "src-" + id}}
		storage.providers[id] = provider
		members = append(members, types.ModelGroupMember{ProviderID: id, ModelID: "exposed", Weight: 1})
	}
	storage.modelGroups = []types.ModelGroup{{
		ID:   "group",
		Name: "Group",
		Models: []types.ModelGroupModel{{
			ID:       "exposed",
			Strategy: types.RotationStrategyFallback,
			Members:  members,
		}},
	}}
	inner := &fakeNetwork{byHost: map[string]fakeNetworkReply{}}
	net := &delayedHostNetwork{delays: delays, inner: inner}
	return newTestProviderSystem(t, net, storage), inner, hosts
}

// TestCompleteFallbackReportsWinningCandidateWindow 锁定非流式兜底切换计时窗口：
// 候选 1 慢失败（90ms）后顺位切到候选 2（20ms 成功），响应回报的起止窗口只覆盖候选 2。
func TestCompleteFallbackReportsWinningCandidateWindow(t *testing.T) {
	delays := map[string]time.Duration{
		"member-0.test": 90 * time.Millisecond,
		"member-1.test": 20 * time.Millisecond,
	}
	system, network, hosts := delayedGroupFixture(t, delays)
	network.byHost[hosts[0]] = fakeNetworkReply{response: openAIFailureResponse(503)}
	network.byHost[hosts[1]] = fakeNetworkReply{response: openAIContentResponse("ok")}

	response, err := system.Complete(context.Background(), groupRequest())
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if response.CallStartedAt.IsZero() || response.CallFinishedAt.IsZero() {
		t.Fatalf("winning attempt window missing: start=%v finish=%v", response.CallStartedAt, response.CallFinishedAt)
	}
	elapsed := response.CallFinishedAt.Sub(response.CallStartedAt)
	if elapsed < 10*time.Millisecond || elapsed >= 80*time.Millisecond {
		t.Fatalf("winning attempt duration = %v, want ~20ms (must exclude 90ms failed candidate)", elapsed)
	}
}

// TestCompleteStreamFallbackReportsWinningCandidateWindow 锁定流式兜底切换计时窗口：
// 候选 1 建连慢失败（90ms）后顺位切到候选 2（20ms 吐流成功），响应回报的起止窗口只覆盖候选 2。
func TestCompleteStreamFallbackReportsWinningCandidateWindow(t *testing.T) {
	delays := map[string]time.Duration{
		"member-0.test": 90 * time.Millisecond,
		"member-1.test": 20 * time.Millisecond,
	}
	system, network, hosts := delayedGroupFixture(t, delays)
	network.byHost[hosts[0]] = fakeNetworkReply{err: apperrors.Wrap("network-request-system", "network.connection_failed", "dial failed", nil)}
	network.byHost[hosts[1]] = fakeNetworkReply{
		response:     types.HTTPResponse{StatusCode: 200},
		streamChunks: []string{streamContentChunk("hi"), "data: [DONE]\n\n"},
	}

	response, err := system.CompleteStream(context.Background(), groupRequest(), func(types.ModelStreamEvent) error { return nil })
	if err != nil {
		t.Fatalf("CompleteStream() error = %v", err)
	}
	if response.CallStartedAt.IsZero() || response.CallFinishedAt.IsZero() {
		t.Fatalf("winning stream attempt window missing: start=%v finish=%v", response.CallStartedAt, response.CallFinishedAt)
	}
	elapsed := response.CallFinishedAt.Sub(response.CallStartedAt)
	if elapsed < 10*time.Millisecond || elapsed >= 80*time.Millisecond {
		t.Fatalf("winning stream attempt duration = %v, want ~20ms (must exclude 90ms failed candidate)", elapsed)
	}
}
