package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"devtools/common/localinst"
	"devtools/common/toolkit"
	"eucli-box/pkg/datapaths"
)

type serviceProfile struct {
	Port int    `json:"port"`
	Key  string `json:"key"`
}

type verifier struct {
	root       string
	workDir    string
	boxExe     string
	cleanBox   func()
	dataBefore string
	gitBefore  string
	handles    []*localinst.DirectHandle
	homeDirs   []string
}

func (v *verifier) Run(ctx context.Context) (err error) {
	if err := v.prepare(); err != nil {
		return err
	}
	defer v.cleanup(ctx, &err)

	alpha, alphaData, err := v.checkDualConcurrentInstances(ctx)
	if err != nil {
		return err
	}
	if err := v.checkDataLockCollisionRejected(ctx, alphaData); err != nil {
		return err
	}
	if err := v.checkPortCollisionRejected(ctx, alpha.Port); err != nil {
		return err
	}
	if err := v.checkEnvAndFlagPrecedence(ctx); err != nil {
		return err
	}
	if err := v.stopAll(ctx); err != nil {
		return err
	}
	if err := v.checkZeroLeakage(); err != nil {
		return err
	}

	fmt.Println("[隔离自检] 全部通过：双实例并发、数据锁与端口冲突拒绝、参数优先级、零越界与停机清零均满足")
	return nil
}

func (v *verifier) prepare() error {
	workDir, err := os.MkdirTemp("", "eucli-box-verify-isolation-*")
	if err != nil {
		return fmt.Errorf("创建临时工作目录失败：%w", err)
	}
	v.workDir = workDir

	dataBefore, err := toolkit.DirectorySnapshot(filepath.Join(v.root, "data"))
	if err != nil {
		return fmt.Errorf("采样仓库 data 目录失败：%w", err)
	}
	gitBefore, err := localinst.CaptureGitStatus(v.root)
	if err != nil {
		return err
	}
	v.dataBefore = dataBefore
	v.gitBefore = gitBefore

	boxExe, cleanBox, err := localinst.BuildTempBox(v.root, "verify-isolation")
	if err != nil {
		return err
	}
	v.boxExe = boxExe
	v.cleanBox = cleanBox
	return nil
}

func (v *verifier) cleanup(ctx context.Context, retErr *error) {
	if stopErr := v.stopAll(ctx); stopErr != nil && *retErr == nil {
		*retErr = stopErr
	}
	if v.cleanBox != nil {
		v.cleanBox()
	}
	if v.workDir != "" {
		_ = os.RemoveAll(v.workDir)
	}
}

func (v *verifier) track(handle *localinst.DirectHandle) {
	v.handles = append(v.handles, handle)
	if handle.HomeDir != "" {
		v.homeDirs = append(v.homeDirs, handle.HomeDir)
	}
}

func (v *verifier) stopAll(ctx context.Context) error {
	var firstErr error
	for _, h := range v.handles {
		if err := h.Stop(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	v.handles = nil
	return firstErr
}

func (v *verifier) checkDualConcurrentInstances(ctx context.Context) (*localinst.DirectHandle, string, error) {
	alphaData := filepath.Join(v.workDir, "alpha", "data")
	betaData := filepath.Join(v.workDir, "beta", "data")

	alpha, err := localinst.StartDirect(ctx, localinst.DirectOptions{
		BoxExe:       v.boxExe,
		WorkDir:      filepath.Join(v.workDir, "alpha"),
		HomeDir:      filepath.Join(v.workDir, "alpha", "home"),
		DataDirFlag:  alphaData,
		InstanceFlag: "box-alpha",
		PortFlag:     "0",
	})
	if err != nil {
		return nil, "", fmt.Errorf("启动实例 alpha 失败：%w", err)
	}
	v.track(alpha)

	beta, err := localinst.StartDirect(ctx, localinst.DirectOptions{
		BoxExe:       v.boxExe,
		WorkDir:      filepath.Join(v.workDir, "beta"),
		HomeDir:      filepath.Join(v.workDir, "beta", "home"),
		DataDirFlag:  betaData,
		InstanceFlag: "box-beta",
		PortFlag:     "0",
	})
	if err != nil {
		return nil, "", fmt.Errorf("并发启动实例 beta 失败：%w", err)
	}
	v.track(beta)

	if alpha.Port == beta.Port {
		return nil, "", fmt.Errorf("双实例分配了相同动态端口 %d", alpha.Port)
	}
	profA, err := verifyBootFacts(alpha, alphaData, "box-alpha")
	if err != nil {
		return nil, "", err
	}
	profB, err := verifyBootFacts(beta, betaData, "box-beta")
	if err != nil {
		return nil, "", err
	}
	if profA.Key == profB.Key {
		return nil, "", errors.New("双实例生成了相同访问钥匙，期望相互独立")
	}

	// 验证鉴权隔离：各自钥匙访问 /api/release 返回 200，用 alpha 钥匙访问 beta 返回 401。
	if err := requireStatus(ctx, http.MethodGet, alpha.Endpoint+"/api/release", profA.Key, "", http.StatusOK); err != nil {
		return nil, "", fmt.Errorf("alpha 自访失败：%w", err)
	}
	if err := requireStatus(ctx, http.MethodGet, beta.Endpoint+"/api/release", profB.Key, "", http.StatusOK); err != nil {
		return nil, "", fmt.Errorf("beta 自访失败：%w", err)
	}
	if err := requireStatus(ctx, http.MethodGet, beta.Endpoint+"/api/release", profA.Key, "", http.StatusUnauthorized); err != nil {
		return nil, "", fmt.Errorf("跨实例钥匙隔离失败：%w", err)
	}

	// 验证数据与本地加密主密钥隔离：向 alpha 写入长期访问 Key，alpha 可见且 beta 为空；Linux 下主密钥落于 alphaData 内。
	if err := requireStatus(ctx, http.MethodPost, alpha.Endpoint+"/api/access/persistent-keys", profA.Key, `{"name":"iso-only-alpha"}`, http.StatusCreated); err != nil {
		return nil, "", fmt.Errorf("向 alpha 写入隔离验证密钥失败：%w", err)
	}
	alphaKeys, err := listPersistentKeyCount(ctx, alpha.Endpoint, profA.Key)
	if err != nil {
		return nil, "", err
	}
	betaKeys, err := listPersistentKeyCount(ctx, beta.Endpoint, profB.Key)
	if err != nil {
		return nil, "", err
	}
	if alphaKeys != 1 || betaKeys != 0 {
		return nil, "", fmt.Errorf("双实例数据串扰：alpha keys=%d（期望 1），beta keys=%d（期望 0）", alphaKeys, betaKeys)
	}
	if runtime.GOOS != "windows" {
		if _, err := os.Stat(filepath.Join(alphaData, "secret.key")); err != nil {
			return nil, "", fmt.Errorf("非 Windows 隔离实例未将主密钥收口在数据目录内：%w", err)
		}
	}

	fmt.Printf("[隔离自检] 双实例并发隔离通过：alpha=%d(keys=1) beta=%d(keys=0) 鉴权/数据/密钥零串扰\n", alpha.Port, beta.Port)
	return alpha, alphaData, nil
}

func (v *verifier) checkDataLockCollisionRejected(ctx context.Context, occupiedDataDir string) error {
	workDir := filepath.Join(v.workDir, "lock-collide")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, v.boxExe,
		"-data-dir", occupiedDataDir,
		"-instance", "box-lock-collide",
		"-port", "0",
	)
	cmd.Dir = workDir
	out, err := cmd.CombinedOutput()
	if err == nil {
		return errors.New("占用同一 dataDir 的冲突实例正常退出，期望明确拒绝")
	}
	text := string(out)
	if !strings.Contains(text, "LOCAL_BOX_DATA_IN_USE") {
		return fmt.Errorf("数据目录锁冲突缺少 LOCAL_BOX_DATA_IN_USE：\n%s", text)
	}
	if strings.Contains(text, "is ready") {
		return fmt.Errorf("数据目录锁冲突实例误报了 is ready：\n%s", text)
	}
	fmt.Println("[隔离自检] 同数据目录双开锁冲突拒绝通过：LOCAL_BOX_DATA_IN_USE")
	return nil
}

func (v *verifier) checkPortCollisionRejected(ctx context.Context, occupiedPort int) error {
	workDir := filepath.Join(v.workDir, "port-collide")
	dataDir := filepath.Join(workDir, "data")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, v.boxExe,
		"-data-dir", dataDir,
		"-instance", "box-port-collide",
		"-port", fmt.Sprintf("%d", occupiedPort),
	)
	cmd.Dir = workDir
	out, err := cmd.CombinedOutput()
	if err == nil {
		return fmt.Errorf("端口 %d 已被占用，冲突实例却正常退出", occupiedPort)
	}
	if strings.Contains(string(out), "is ready") {
		return fmt.Errorf("端口冲突实例误报了 is ready：\n%s", out)
	}
	fmt.Printf("[隔离自检] 端口冲突显式拒绝通过：occupied=%d\n", occupiedPort)
	return nil
}

func (v *verifier) checkEnvAndFlagPrecedence(ctx context.Context) error {
	envData := filepath.Join(v.workDir, "gamma", "env-data")
	gamma, err := localinst.StartDirect(ctx, localinst.DirectOptions{
		BoxExe:  v.boxExe,
		WorkDir: filepath.Join(v.workDir, "gamma"),
		HomeDir: filepath.Join(v.workDir, "gamma", "home"),
		ExtraEnv: []string{
			"EUCLI_BOX_DATA_DIR=" + envData,
			"EUCLI_BOX_INSTANCE=box-env",
			"EUCLI_BOX_PORT=0",
		},
	})
	if err != nil {
		return fmt.Errorf("环境变量覆盖实例启动失败：%w", err)
	}
	v.track(gamma)
	if _, err := verifyBootFacts(gamma, envData, "box-env"); err != nil {
		return fmt.Errorf("环境变量覆盖未生效：%w", err)
	}

	ignoredEnvData := filepath.Join(v.workDir, "delta", "ignored-env-data")
	flagData := filepath.Join(v.workDir, "delta", "flag-data")
	delta, err := localinst.StartDirect(ctx, localinst.DirectOptions{
		BoxExe:       v.boxExe,
		WorkDir:      filepath.Join(v.workDir, "delta"),
		HomeDir:      filepath.Join(v.workDir, "delta", "home"),
		DataDirFlag:  flagData,
		InstanceFlag: "box-flag",
		PortFlag:     "0",
		ExtraEnv: []string{
			"EUCLI_BOX_DATA_DIR=" + ignoredEnvData,
			"EUCLI_BOX_INSTANCE=ignored-env-name",
		},
	})
	if err != nil {
		return fmt.Errorf("优先级验证实例启动失败：%w", err)
	}
	v.track(delta)
	if _, err := verifyBootFacts(delta, flagData, "box-flag"); err != nil {
		return fmt.Errorf("命令行覆盖优先级未生效：%w", err)
	}
	if _, statErr := os.Stat(datapaths.ServiceProfileFile(ignoredEnvData)); !os.IsNotExist(statErr) {
		return fmt.Errorf("命令行 -data-dir 覆盖时不应写入环境变量目录 %s", ignoredEnvData)
	}

	fmt.Printf("[隔离自检] 参数覆盖与优先级通过：env(port=%d) 与 flag>env(port=%d)\n", gamma.Port, delta.Port)
	return nil
}

func (v *verifier) checkZeroLeakage() error {
	for _, homeDir := range v.homeDirs {
		if err := localinst.EnsureDirEmpty(homeDir); err != nil {
			return err
		}
	}
	dataAfter, err := toolkit.DirectorySnapshot(filepath.Join(v.root, "data"))
	if err != nil {
		return err
	}
	if err := toolkit.CompareSnapshots("仓库 data 目录", v.dataBefore, dataAfter); err != nil {
		return err
	}
	gitAfter, err := localinst.CaptureGitStatus(v.root)
	if err != nil {
		return err
	}
	if gitAfter != v.gitBefore {
		return errors.New("源码工作区 git status 在隔离自检前后发生变化")
	}
	fmt.Printf("[隔离自检] 零越界与零污染通过：%d 个哨兵主目录全空、仓库 data 与源码树零改动\n", len(v.homeDirs))
	return nil
}

func verifyBootFacts(handle *localinst.DirectHandle, dataDir string, wantInstance string) (serviceProfile, error) {
	payload, err := os.ReadFile(datapaths.ServiceProfileFile(dataDir))
	if err != nil {
		return serviceProfile{}, fmt.Errorf("读取 %s 画像失败：%w", dataDir, err)
	}
	var prof serviceProfile
	if err := json.Unmarshal(payload, &prof); err != nil {
		return serviceProfile{}, err
	}
	if len(prof.Key) < 16 {
		return serviceProfile{}, fmt.Errorf("实例 %s 访问钥匙长度不足", wantInstance)
	}
	logText, err := handle.LogText()
	if err != nil {
		return serviceProfile{}, err
	}
	if !strings.Contains(logText, "launch instance: "+wantInstance) {
		return serviceProfile{}, fmt.Errorf("实例 %s 日志缺少 launch instance 标识：\n%s", wantInstance, logText)
	}
	if strings.Contains(logText, prof.Key) {
		return serviceProfile{}, fmt.Errorf("实例 %s 日志泄露了访问钥匙", wantInstance)
	}
	return prof, nil
}

func requireStatus(ctx context.Context, method string, url string, key string, body string, want int) error {
	var reader io.Reader
	if body != "" {
		reader = bytes.NewBufferString(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		return err
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		return fmt.Errorf("%s %s 返回 %d（期望 %d）：%s", method, url, resp.StatusCode, want, strings.TrimSpace(string(respBody)))
	}
	return nil
}

func listPersistentKeyCount(ctx context.Context, endpoint string, key string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/api/access/persistent-keys", nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, err
	}
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("GET /api/access/persistent-keys 返回 %d：%s", resp.StatusCode, string(payload))
	}
	var env struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(payload, &env); err != nil {
		return 0, err
	}
	return len(env.Data), nil
}
