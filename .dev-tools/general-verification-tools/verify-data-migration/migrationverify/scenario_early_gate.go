package migrationverify

import (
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

	"devtools/common/localinst"
	"eucli-box/pkg/types"
)

const (
	// earlyGateSeedSpec 通过 eucli-testdata 铺设真实 v1.3.0 作用域内供应商负载（26 个供应商、
	// 共约 4.5 MiB 合法 JSON），在零生产补丁的前提下自然提供 ~1-2 秒的真实迁移窗口。
	earlyGateSeedSpec = `{"smallFiles":30,"blobCount":0,"extraProviders":24,"modelsPerProvider":1800}`

	earlyGateOpenTimeout  = 15 * time.Second
	earlyGateReadyTimeout = 45 * time.Second
	earlyGatePollInterval = 5 * time.Millisecond

	blockedProviderID = "blocked-during-migration"
	blockedRoleID     = "blocked-role-during-migration"
	postReadyProvID   = "post-migration-ok"
)

type rawHTTPResult struct {
	status int
	body   []byte
}

// scenarioEarlyProgressGateAndWriteRejection 启动真实 eucli-box 迁移进程，硬校验：
//   - HTTP 监听端口在迁移完成前立即开放；
//   - GET /api/release 返回 200 及实时迁移进度（startup.ready == false）；
//   - 迁移期间未鉴权请求仍返回 401；
//   - 迁移期间所有写接口与业务读接口返回 503 + gateway.box_migrating，且零落盘污染；
//   - 迁移完成后同一端口无缝切换至 ready，且后续写请求立即成功持久化。
func scenarioEarlyProgressGateAndWriteRejection(ctx context.Context, root string, boxExe string, targetVersion string) error {
	return runWithIsolatedSession(root, "early-gate", func(session *localinst.Session) error {
		dataDir := session.Dirs.Data
		if err := seedHeavyV130(ctx, root, dataDir, earlyGateSeedSpec); err != nil {
			return err
		}

		done, err := session.StartAsync(localinst.UpOptions{
			BoxExe: boxExe,
			Key:    migrationKey,
		})
		if err != nil {
			return err
		}
		defer func() {
			_, _ = session.Down(context.Background())
		}()

		baseURL := "http://127.0.0.1:" + strconv.Itoa(session.Ports["api"])
		client := &http.Client{Timeout: 5 * time.Second}

		// 1. 立即探测端口开放并捕获迁移中进度快照
		firstStatus, err := waitForMigratingReleaseStatus(ctx, client, baseURL, done)
		if err != nil {
			logs, _ := session.Logs(40)
			return fmt.Errorf("%w\n[实例日志]\n%s", err, strings.TrimSpace(logs))
		}

		// 2. 在迁移闸门活跃期间，校验 401 鉴权边界与 503 gateway.box_migrating 写拒绝
		if err := verifyGateBlocksWritesDuringMigration(ctx, client, baseURL); err != nil {
			logs, _ := session.Logs(40)
			return fmt.Errorf("%w\n[实例日志]\n%s", err, strings.TrimSpace(logs))
		}

		// 3. 在同一端口等待迁移平滑切入 ready，校验进度单调不倒退
		if err := waitForGateTransitionToReady(ctx, client, baseURL, done, firstStatus.Percent); err != nil {
			logs, _ := session.Logs(40)
			return fmt.Errorf("%w\n[实例日志]\n%s", err, strings.TrimSpace(logs))
		}

		// 4. 校验被拒绝的写请求未造成任何落盘污染，且就绪后的写请求正常落盘
		if err := verifyPostReadyIntegrityAndWrites(ctx, client, baseURL); err != nil {
			return err
		}

		if err := downSession(ctx, session); err != nil {
			return err
		}
		version, err := readDataVersion(dataDir)
		if err != nil {
			return err
		}
		if version != targetVersion {
			return fmt.Errorf("迁移后数据版本 = %s，期望 %s", version, targetVersion)
		}
		status, err := readMigrationStatus(dataDir)
		if err != nil {
			return err
		}
		if status.Outcome != "migrated" || !status.Completed {
			return fmt.Errorf("早闸门迁移状态记录 = %#v", status)
		}
		return nil
	})
}

func waitForMigratingReleaseStatus(ctx context.Context, client *http.Client, baseURL string, done <-chan struct{}) (types.BoxStartupStatus, error) {
	deadline := time.Now().Add(earlyGateOpenTimeout)
	ticker := time.NewTicker(earlyGatePollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-done:
			return types.BoxStartupStatus{}, errors.New("eucli-box 在迁移闸门观测前提前退出")
		default:
		}
		info, err := tryGetReleaseInfo(ctx, client, baseURL, migrationKey)
		if err == nil {
			if info.Startup == nil || info.Startup.Ready {
				return types.BoxStartupStatus{}, fmt.Errorf("首次连通 /api/release 时已进入 ready（未观测到迁移中进度闸门）：%#v", info)
			}
			if info.Startup.Phase != types.StartupPhaseMigrating && info.Startup.Phase != types.StartupPhaseInitializing {
				return types.BoxStartupStatus{}, fmt.Errorf("迁移闸门 phase = %q，期望 migrating 或 initializing", info.Startup.Phase)
			}
			if info.Startup.FromVersion != "1.3.0" || info.Startup.ToVersion != info.DataVersion {
				return types.BoxStartupStatus{}, fmt.Errorf("迁移闸门版本范围异常：%#v", info.Startup)
			}
			return *info.Startup, nil
		}
		if !errors.Is(err, errProbePending) {
			return types.BoxStartupStatus{}, err
		}
		if time.Now().After(deadline) {
			return types.BoxStartupStatus{}, fmt.Errorf("等待早期进度闸门端口开放超时（%s）", earlyGateOpenTimeout)
		}
		select {
		case <-ctx.Done():
			return types.BoxStartupStatus{}, ctx.Err()
		case <-done:
			return types.BoxStartupStatus{}, errors.New("eucli-box 在等待端口开放期间退出")
		case <-ticker.C:
		}
	}
}

func verifyGateBlocksWritesDuringMigration(ctx context.Context, client *http.Client, baseURL string) error {
	// 未鉴权请求必须被 401 拒绝
	unauth, err := doRawRequest(ctx, client, http.MethodGet, baseURL+"/api/release", "wrong-key", nil)
	if err != nil {
		return fmt.Errorf("迁移期未鉴权请求失败：%w", err)
	}
	if unauth.status != http.StatusUnauthorized {
		return fmt.Errorf("迁移期错误密钥 GET /api/release 返回 %d，期望 401", unauth.status)
	}

	blockedProvider := map[string]any{
		"id":             blockedProviderID,
		"name":           "迁移期应被拦截的供应商",
		"connectionMode": "api",
		"baseUrl":        "https://blocked.example/v1",
		"protocol":       "openai",
		"apiKeys": []map[string]any{{
			"id": "k1", "name": "K1", "key": "sk-testdata-blocked-placeholder", "enabled": true, "weight": 1,
		}},
	}
	blockedRole := map[string]any{
		"id":   blockedRoleID,
		"name": "迁移期应被拦截的角色",
	}

	checks := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/api/providers", blockedProvider},
		{http.MethodPost, "/api/roles", blockedRole},
		{http.MethodGet, "/api/providers", nil},
	}
	for _, tc := range checks {
		res, err := doRawRequest(ctx, client, tc.method, baseURL+tc.path, migrationKey, tc.body)
		if err != nil {
			return fmt.Errorf("迁移期请求 %s %s 失败：%w", tc.method, tc.path, err)
		}
		if err := assertBoxMigratingError(tc.method, tc.path, res); err != nil {
			return err
		}
	}
	return nil
}

func assertBoxMigratingError(method string, path string, res rawHTTPResult) error {
	if res.status != http.StatusServiceUnavailable {
		return fmt.Errorf("迁移期 %s %s 返回 HTTP %d，期望 503（body=%s）", method, path, res.status, strings.TrimSpace(string(res.body)))
	}
	var env struct {
		Error types.ErrorPayload `json:"error"`
	}
	if err := json.Unmarshal(res.body, &env); err != nil {
		return fmt.Errorf("迁移期 %s %s 错误响应解析失败：%w", method, path, err)
	}
	if env.Error.Code != "gateway.box_migrating" {
		return fmt.Errorf("迁移期 %s %s 错误码 = %q，期望 gateway.box_migrating", method, path, env.Error.Code)
	}
	return nil
}

func waitForGateTransitionToReady(ctx context.Context, client *http.Client, baseURL string, done <-chan struct{}, initialPercent int) error {
	deadline := time.Now().Add(earlyGateReadyTimeout)
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()

	lastPercent := initialPercent
	for {
		info, err := tryGetReleaseInfo(ctx, client, baseURL, migrationKey)
		if err == nil {
			if info.Startup == nil || info.Startup.Ready {
				return nil
			}
			if info.Startup.Percent < lastPercent {
				return fmt.Errorf("迁移进度百分比倒退：%d -> %d（%#v）", lastPercent, info.Startup.Percent, info.Startup)
			}
			lastPercent = info.Startup.Percent
		} else if !errors.Is(err, errProbePending) {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("等待早期闸门切换至 ready 超时（%s）", earlyGateReadyTimeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
			return errors.New("eucli-box 在迁移完成切换前意外退出")
		case <-ticker.C:
		}
	}
}

func verifyPostReadyIntegrityAndWrites(ctx context.Context, client *http.Client, baseURL string) error {
	// 1. 确认迁移期被拦截的写操作未留下任何记录（零污染）
	blockedProvResp, err := doRawRequest(ctx, client, http.MethodGet, baseURL+"/api/providers/"+blockedProviderID, migrationKey, nil)
	if err != nil {
		return err
	}
	if blockedProvResp.status != http.StatusNotFound {
		return fmt.Errorf("迁移期被拒供应商意外落盘：GET 返回 %d", blockedProvResp.status)
	}
	blockedRoleResp, err := doRawRequest(ctx, client, http.MethodGet, baseURL+"/api/roles/"+blockedRoleID, migrationKey, nil)
	if err != nil {
		return err
	}
	if blockedRoleResp.status != http.StatusNotFound {
		return fmt.Errorf("迁移期被拒角色意外落盘：GET 返回 %d", blockedRoleResp.status)
	}

	// 2. 确认所有遗留供应商均已迁移为 api 模式
	listResp, err := doRawRequest(ctx, client, http.MethodGet, baseURL+"/api/providers", migrationKey, nil)
	if err != nil {
		return err
	}
	if listResp.status != http.StatusOK {
		return fmt.Errorf("就绪后 GET /api/providers 返回 %d：%s", listResp.status, strings.TrimSpace(string(listResp.body)))
	}
	var env struct {
		Data []types.ProviderSummary `json:"data"`
	}
	if err := json.Unmarshal(listResp.body, &env); err != nil {
		return fmt.Errorf("解析就绪后 /api/providers 失败：%w", err)
	}
	if len(env.Data) < 26 {
		return fmt.Errorf("就绪后供应商数量 = %d，期望 >= 26", len(env.Data))
	}
	if err := assertLegacyProvidersMigrated(env.Data, []string{"td-legacy-openai", "td-legacy-anthropic", "td-legacy-bulk-001", "td-legacy-bulk-024"}); err != nil {
		return err
	}

	// 3. 确认就绪后同一端口正常接受写请求并持久化
	postReadyProvider := map[string]any{
		"id":             postReadyProvID,
		"name":           "迁移就绪后新建供应商",
		"connectionMode": "api",
		"baseUrl":        "https://post-ready.example/v1",
		"protocol":       "openai",
		"apiKeyStrategy": "sequential",
		"apiKeys": []map[string]any{{
			"id": "k-post", "name": "Post Key", "key": "sk-testdata-post-ready-placeholder", "enabled": true, "weight": 1,
		}},
	}
	writeResp, err := doRawRequest(ctx, client, http.MethodPost, baseURL+"/api/providers", migrationKey, postReadyProvider)
	if err != nil {
		return err
	}
	if writeResp.status != http.StatusNoContent {
		return fmt.Errorf("就绪后 POST /api/providers 返回 %d，期望 204（body=%s）", writeResp.status, strings.TrimSpace(string(writeResp.body)))
	}
	verifyResp, err := doRawRequest(ctx, client, http.MethodGet, baseURL+"/api/providers/"+postReadyProvID, migrationKey, nil)
	if err != nil {
		return err
	}
	if verifyResp.status != http.StatusOK {
		return fmt.Errorf("就绪后回读新建供应商返回 %d，期望 200", verifyResp.status)
	}
	return nil
}

func tryGetReleaseInfo(ctx context.Context, client *http.Client, baseURL string, key string) (types.EucliBoxReleaseInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/release", nil)
	if err != nil {
		return types.EucliBoxReleaseInfo{}, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := client.Do(req)
	if err != nil {
		return types.EucliBoxReleaseInfo{}, fmt.Errorf("%w: %w", errProbePending, err)
	}
	payload, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if readErr != nil {
		return types.EucliBoxReleaseInfo{}, readErr
	}
	if resp.StatusCode != http.StatusOK {
		return types.EucliBoxReleaseInfo{}, fmt.Errorf("GET /api/release 返回 %d：%s", resp.StatusCode, strings.TrimSpace(string(payload)))
	}
	var env struct {
		Data types.EucliBoxReleaseInfo `json:"data"`
	}
	if err := json.Unmarshal(payload, &env); err != nil {
		return types.EucliBoxReleaseInfo{}, fmt.Errorf("解析 /api/release 响应失败：%w", err)
	}
	return env.Data, nil
}

func doRawRequest(ctx context.Context, client *http.Client, method string, targetURL string, key string, body any) (rawHTTPResult, error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return rawHTTPResult{}, err
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, targetURL, reader)
	if err != nil {
		return rawHTTPResult{}, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := client.Do(req)
	if err != nil {
		return rawHTTPResult{}, err
	}
	payload, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if readErr != nil {
		return rawHTTPResult{}, readErr
	}
	return rawHTTPResult{status: resp.StatusCode, body: payload}, nil
}
