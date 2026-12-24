package providerplugin

import (
	"context"
	"encoding/base64"
	"os"
	"strings"
	"time"

	proto "eucli-box/pkg/providerplugin"
	"eucli-box/pkg/types"
)

func (s *system) prepareServing(ctx context.Context, pluginID string, instanceID string, instanceConfig map[string]any) (pluginRecord, string, map[string]any, func(), error) {
	record, err := s.findRecord(ctx, pluginID)
	if err != nil {
		return pluginRecord{}, "", nil, nil, err
	}
	disabled, blocked := s.acquireServing(record)
	if disabled {
		return pluginRecord{}, "", nil, nil, pluginInvalid("供应商插件已停用："+record.manifest.ID, nil)
	}
	if blocked != "" {
		return pluginRecord{}, "", nil, nil, pluginInvalid("供应商插件当前不可用："+blocked, nil)
	}
	release := func() { s.releaseServing(record.manifest.ID) }

	mergedConfig := mergeConfigMaps(record.defaultConfig, instanceConfig)
	if err := validateConfigValues(record.manifest.ConfigSchema, mergedConfig); err != nil {
		release()
		return pluginRecord{}, "", nil, nil, err
	}
	instanceDir, err := s.instanceDataDirectory(record.manifest.ID, instanceID)
	if err != nil {
		release()
		return pluginRecord{}, "", nil, nil, err
	}
	if err := os.MkdirAll(instanceDir, 0o755); err != nil {
		release()
		return pluginRecord{}, "", nil, nil, pluginWriteFailed("failed to create provider instance data directory", err)
	}
	return record, instanceDir, mergedConfig, release, nil
}

func (s *system) StartAuth(ctx context.Context, pluginID string, instanceID string, instanceConfig map[string]any, req types.ProviderPluginAuthStartRequest) (types.ProviderPluginAuthResult, error) {
	record, instanceDir, mergedConfig, release, err := s.prepareServing(ctx, pluginID, instanceID, instanceConfig)
	if err != nil {
		return types.ProviderPluginAuthResult{}, err
	}
	defer release()

	methodID := strings.TrimSpace(req.MethodID)
	if methodID == "" {
		if len(record.manifest.AuthMethods) == 1 {
			methodID = record.manifest.AuthMethods[0].ID
		} else {
			return types.ProviderPluginAuthResult{}, pluginInvalid("auth methodId is required", nil)
		}
	}
	if !hasAuthMethod(record.manifest.AuthMethods, methodID) {
		return types.ProviderPluginAuthResult{}, pluginInvalid("unsupported auth method: "+methodID, nil)
	}

	msg := proto.NewMessage(proto.MessageAuthStart)
	msg.InstanceID = strings.TrimSpace(instanceID)
	msg.InstanceDataDir = instanceDir
	msg.InstanceConfig = mergedConfig
	msg.MethodID = methodID
	msg.AuthInput = copyMap(req.Input)
	msg.TimeoutMs = s.timeout.Milliseconds()

	reply, err := s.withSessionUnary(ctx, record, msg, s.timeout)
	if err != nil {
		return types.ProviderPluginAuthResult{}, err
	}
	return decodeAuthResult(reply)
}

func (s *system) PollAuth(ctx context.Context, pluginID string, instanceID string, instanceConfig map[string]any, req types.ProviderPluginAuthPollRequest) (types.ProviderPluginAuthResult, error) {
	record, instanceDir, mergedConfig, release, err := s.prepareServing(ctx, pluginID, instanceID, instanceConfig)
	if err != nil {
		return types.ProviderPluginAuthResult{}, err
	}
	defer release()

	sessionID := strings.TrimSpace(req.AuthSessionID)
	if sessionID == "" {
		return types.ProviderPluginAuthResult{}, pluginInvalid("authSessionId is required", nil)
	}
	msg := proto.NewMessage(proto.MessageAuthPoll)
	msg.InstanceID = strings.TrimSpace(instanceID)
	msg.InstanceDataDir = instanceDir
	msg.InstanceConfig = mergedConfig
	msg.AuthSessionID = sessionID
	msg.TimeoutMs = s.timeout.Milliseconds()

	reply, err := s.withSessionUnary(ctx, record, msg, s.timeout)
	if err != nil {
		return types.ProviderPluginAuthResult{}, err
	}
	return decodeAuthResult(reply)
}

func (s *system) AuthStatus(ctx context.Context, pluginID string, instanceID string, instanceConfig map[string]any) (types.ProviderPluginAuthStatus, error) {
	record, instanceDir, mergedConfig, release, err := s.prepareServing(ctx, pluginID, instanceID, instanceConfig)
	if err != nil {
		return types.ProviderPluginAuthStatus{}, err
	}
	defer release()

	msg := proto.NewMessage(proto.MessageAuthStatus)
	msg.InstanceID = strings.TrimSpace(instanceID)
	msg.InstanceDataDir = instanceDir
	msg.InstanceConfig = mergedConfig
	msg.TimeoutMs = s.timeout.Milliseconds()

	reply, err := s.withSessionUnary(ctx, record, msg, s.timeout)
	if err != nil {
		return types.ProviderPluginAuthStatus{}, err
	}
	res, err := decodeAuthResult(reply)
	if err != nil {
		return types.ProviderPluginAuthStatus{}, err
	}
	return types.ProviderPluginAuthStatus{
		Authenticated: res.Authenticated,
		AccountLabel:  res.AccountLabel,
		MethodID:      res.MethodID,
		ExpiresAt:     res.ExpiresAt,
		NeedsReauth:   res.NeedsReauth,
		Message:       res.Message,
	}, nil
}

func (s *system) LogoutAuth(ctx context.Context, pluginID string, instanceID string, instanceConfig map[string]any) error {
	record, instanceDir, mergedConfig, release, err := s.prepareServing(ctx, pluginID, instanceID, instanceConfig)
	if err != nil {
		return err
	}
	defer release()

	msg := proto.NewMessage(proto.MessageAuthLogout)
	msg.InstanceID = strings.TrimSpace(instanceID)
	msg.InstanceDataDir = instanceDir
	msg.InstanceConfig = mergedConfig
	msg.TimeoutMs = s.timeout.Milliseconds()

	reply, err := s.withSessionUnary(ctx, record, msg, s.timeout)
	if err != nil {
		return err
	}
	if reply.Status != "" && reply.Status != proto.StatusSuccess {
		return pluginExecutionFailed(nonEmpty(reply.Error, "provider plugin logout failed"), nil)
	}
	return nil
}

func (s *system) ListModels(ctx context.Context, pluginID string, instanceID string, instanceConfig map[string]any, timeout time.Duration) ([]types.ModelInfo, error) {
	record, instanceDir, mergedConfig, release, err := s.prepareServing(ctx, pluginID, instanceID, instanceConfig)
	if err != nil {
		return nil, err
	}
	defer release()

	if timeout <= 0 {
		timeout = s.timeout
	}
	msg := proto.NewMessage(proto.MessageListModels)
	msg.InstanceID = strings.TrimSpace(instanceID)
	msg.InstanceDataDir = instanceDir
	msg.InstanceConfig = mergedConfig
	msg.TimeoutMs = timeout.Milliseconds()

	reply, err := s.withSessionUnary(ctx, record, msg, timeout)
	if err != nil {
		return nil, err
	}
	if reply.Status != "" && reply.Status != proto.StatusSuccess {
		return nil, pluginExecutionFailed(nonEmpty(reply.Error, "provider plugin failed to list models"), nil)
	}
	models := make([]types.ModelInfo, 0, len(reply.Models))
	for _, entry := range reply.Models {
		id := strings.TrimSpace(entry.ID)
		if id == "" {
			continue
		}
		name := strings.TrimSpace(entry.Name)
		if name == "" {
			name = id
		}
		protocol := types.ProviderProtocol(strings.TrimSpace(entry.Protocol))
		if protocol == "" {
			protocol = record.manifest.DefaultProtocol
		}
		if !isSupportedProviderProtocol(protocol) {
			return nil, pluginExecutionInvalid("provider plugin returned unsupported model protocol: "+string(protocol), nil)
		}
		effort := types.TrimReasoningEffort(types.ReasoningEffort(entry.DefaultReasoningEffort))
		if entry.SupportsReasoning && effort != "" && !types.IsReasoningEffort(effort) {
			effort = types.DefaultReasoningEffort
		}
		models = append(models, types.ModelInfo{
			ID:                     id,
			Name:                   name,
			Protocol:               protocol,
			SupportsReasoning:      entry.SupportsReasoning,
			DefaultReasoningEffort: effort,
		})
	}
	return models, nil
}

func (s *system) ExecuteHTTP(ctx context.Context, pluginID string, instanceID string, instanceConfig map[string]any, req HTTPRequest) (types.HTTPResponse, error) {
	record, instanceDir, mergedConfig, release, err := s.prepareServing(ctx, pluginID, instanceID, instanceConfig)
	if err != nil {
		return types.HTTPResponse{}, err
	}
	defer release()

	startedAt := time.Now()
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = s.timeout
	}
	msg := buildHTTPRequestMessage(instanceID, instanceDir, mergedConfig, req, false, timeout)
	reply, err := s.withSessionUnary(ctx, record, msg, timeout)
	if err != nil {
		return types.HTTPResponse{}, err
	}
	if reply.Status != "" && reply.Status != proto.StatusSuccess {
		return types.HTTPResponse{}, pluginExecutionFailed(nonEmpty(reply.Error, "provider plugin request failed"), nil)
	}
	body, err := base64.StdEncoding.DecodeString(reply.BodyBase64)
	if err != nil {
		return types.HTTPResponse{}, pluginExecutionInvalid("provider plugin response body is not valid base64", err)
	}
	return types.HTTPResponse{
		StatusCode: reply.StatusCode,
		Headers:    cloneHeaders(reply.ResponseHeaders),
		Body:       body,
		Duration:   time.Since(startedAt),
	}, nil
}

func (s *system) ExecuteHTTPStream(ctx context.Context, pluginID string, instanceID string, instanceConfig map[string]any, req HTTPRequest, onChunk types.HTTPStreamHandler) (types.HTTPResponse, error) {
	record, instanceDir, mergedConfig, release, err := s.prepareServing(ctx, pluginID, instanceID, instanceConfig)
	if err != nil {
		return types.HTTPResponse{}, err
	}
	defer release()

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = s.timeout
	}
	msg := buildHTTPRequestMessage(instanceID, instanceDir, mergedConfig, req, true, timeout)
	return s.withSessionStream(ctx, record, msg, timeout, onChunk)
}

func buildHTTPRequestMessage(instanceID string, instanceDir string, instanceConfig map[string]any, req HTTPRequest, stream bool, timeout time.Duration) proto.Message {
	msg := proto.NewMessage(proto.MessageHTTPRequest)
	msg.InstanceID = strings.TrimSpace(instanceID)
	msg.InstanceDataDir = instanceDir
	msg.InstanceConfig = instanceConfig
	msg.ModelID = strings.TrimSpace(req.ModelID)
	msg.Protocol = string(req.Protocol)
	msg.Stream = stream
	msg.Method = strings.TrimSpace(req.Method)
	msg.Path = strings.TrimSpace(req.Path)
	if len(req.Headers) > 0 {
		msg.Headers = make(map[string]string, len(req.Headers))
		for k, v := range req.Headers {
			msg.Headers[k] = v
		}
	}
	if len(req.Body) > 0 {
		msg.BodyBase64 = base64.StdEncoding.EncodeToString(req.Body)
	}
	msg.TimeoutMs = timeout.Milliseconds()
	return msg
}

func hasAuthMethod(methods []types.ProviderPluginAuthMethod, methodID string) bool {
	for _, method := range methods {
		if method.ID == methodID {
			return true
		}
	}
	return false
}

func decodeAuthResult(reply proto.Message) (types.ProviderPluginAuthResult, error) {
	if reply.Status != "" && reply.Status != proto.StatusSuccess {
		return types.ProviderPluginAuthResult{}, pluginExecutionFailed(nonEmpty(reply.Error, "provider plugin auth failed"), nil)
	}
	if reply.Auth == nil {
		return types.ProviderPluginAuthResult{}, pluginExecutionInvalid("provider plugin returned empty auth payload", nil)
	}
	return types.ProviderPluginAuthResult{
		Status:          strings.TrimSpace(reply.Auth.Status),
		AuthSessionID:   strings.TrimSpace(reply.Auth.AuthSessionID),
		MethodID:        strings.TrimSpace(reply.Auth.MethodID),
		VerificationURL: strings.TrimSpace(reply.Auth.VerificationURL),
		UserCode:        strings.TrimSpace(reply.Auth.UserCode),
		Instructions:    strings.TrimSpace(reply.Auth.Instructions),
		Authenticated:   reply.Auth.Authenticated,
		AccountLabel:    strings.TrimSpace(reply.Auth.AccountLabel),
		ExpiresAt:       strings.TrimSpace(reply.Auth.ExpiresAt),
		NeedsReauth:     reply.Auth.NeedsReauth,
		Message:         strings.TrimSpace(reply.Auth.Message),
	}, nil
}
