// Command verify-testdata 基于仓内自隔离会话端到端验收 eucli-testdata：
// 先往隔离数据目录灌入 dev-rich 预设并增量追加 custom-inject 批次，
// 再拉起真实 eucli-box 实例，用生成器产出的真实长期访问 Key 逐项核对 HTTP 接口，
// 最后停止实例并确认 protect: clean、安全回收遗留目录、源码工作区零改写。
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"devtools/common/localinst"
	"eucli-box/pkg/datapaths"
	"eucli-box/pkg/types"
)

const (
	// toolName 是本验证原子的稳定标识，同时用作编译临时目录前缀。
	toolName = "verify-testdata"
	// devRichPreset 是端到端验收使用的主力自由叠层封装。
	devRichPreset = "dev-rich"
	// customInjectTopic 是增量追加批次使用的主题。
	customInjectTopic = "custom-inject"
	// legacyTopic 是冻结历史样本主题。
	legacyTopic = "legacy-migration"
	// customSessionTitle 是定向注入规格写入的会话标题。
	customSessionTitle = "定向注入验收会话"
	// customBranchID 是定向注入规格写入的独立分支标识。
	customBranchID = "branch-custom-verify"
	// apiTimeout 是单次 HTTP 核验请求的时限。
	apiTimeout = 30 * time.Second
)

// expectedFreshTopics 是 dev-rich 预设的确定性执行计划。
var expectedFreshTopics = []string{"base", "catalog", "rich-render", "prompts-and-knowledge"}

// expectedAppendTopics 是 --append 批次的确定性执行计划。
var expectedAppendTopics = []string{"base", customInjectTopic}

// richSessionTitleMarkers 是 rich-render 主题写入的 4 类高质量会话标题特征。
var richSessionTitleMarkers = []string{
	"复杂 Markdown 与排版全集",
	"数学公式与图表全集",
	"思考过程、原生工具链与多模态附件",
	"多分支消息树样本",
}

// customInjectSpec 是定向注入的验收规格：覆盖父子关系、独立分支、思考部件与错误样本。
const customInjectSpec = `{
  "sessions": [
    {
      "title": "定向注入验收会话",
      "messages": [
        {"type": "user", "content": "定向注入：请读取结构化工具结果与分支字段。"},
        {"type": "assistant", "content": "定向注入回复：已收到并记录。", "reasoning": "定向注入思考过程", "parentIndex": 0},
        {"type": "assistant", "content": "定向注入分支回复：位于独立分支。", "branchId": "branch-custom-verify", "parentIndex": 0},
        {"type": "assistant", "content": "定向注入错误样本：预期失败。", "errorMessage": "定向注入的预期错误", "parentIndex": 1}
      ]
    }
  ]
}`

// options 是本工具校验后的运行参数。
type options struct {
	root string
}

// generationResult 是 eucli-testdata generate --json 的契约子集。
type generationResult struct {
	OK           bool                   `json:"ok"`
	BatchIndex   int                    `json:"batchIndex"`
	Topics       []string               `json:"topics"`
	AccessKey    string                 `json:"accessKey"`
	BaseEntities generationBaseEntities `json:"baseEntities"`
}

// generationBaseEntities 是批次清单记录的权威实体标识子集。
type generationBaseEntities struct {
	RoleID      string `json:"roleId"`
	AccessKeyID string `json:"accessKeyId"`
}

// cleanResult 是 eucli-testdata clean --json 的契约子集。
type cleanResult struct {
	OK      bool `json:"ok"`
	Removed bool `json:"removed"`
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run 解析参数并执行完整验收；任何未通过项都以非零码退出。
func run(args []string, stdout io.Writer, stderr io.Writer) int {
	opts, err := parseOptions(args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	if err := verify(context.Background(), opts, stdout); err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

// parseOptions 解析并校验仓库根目录。
func parseOptions(args []string) (options, error) {
	flags := flag.NewFlagSet(toolName, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	rootValue := flags.String("root", ".", "仓库根目录")
	if err := flags.Parse(args); err != nil {
		return options{}, err
	}
	if flags.NArg() != 0 {
		return options{}, errors.New("不接受位置参数")
	}
	root, err := localinst.FindRepoRoot(*rootValue)
	if err != nil {
		return options{}, err
	}
	return options{root: root}, nil
}

// verify 编排完整验收阶段：构建、租约场景、回收场景与源码完整性核对。
func verify(ctx context.Context, opts options, out io.Writer) error {
	summary := &checkSummary{out: out}
	gitBefore, gitErr := captureGitStatus(opts.root)
	if gitErr != nil {
		summary.fail("记录源码初始状态", gitErr)
	} else {
		summary.pass("记录源码初始状态", "已记录当前工作区状态")
	}

	boxExe, cleanupBox, err := localinst.BuildTempBox(opts.root, toolName)
	if err != nil {
		summary.fail("构建准备", err)
		return summary.finish()
	}
	defer cleanupBox()

	workDir, err := os.MkdirTemp("", "eucli-testdata-verify-*")
	if err != nil {
		summary.fail("构建准备", fmt.Errorf("创建验证临时目录失败：%w", err))
		return summary.finish()
	}
	defer func() { _ = os.RemoveAll(workDir) }()

	testdataExe, err := buildTestdata(ctx, opts.root, workDir)
	if err != nil {
		summary.fail("构建准备", err)
		return summary.finish()
	}
	summary.pass("构建准备", "业务端与测试数据生成器已编译")

	leaseName := fmt.Sprintf("testdata-%d", time.Now().UnixNano())
	sessionRoot := runLeasedScenario(ctx, opts, boxExe, testdataExe, leaseName, summary)
	checkSessionReleased(sessionRoot, summary)
	runLegacyScenario(ctx, testdataExe, opts.root, workDir, summary)
	runNewPresetsScenario(ctx, testdataExe, opts.root, workDir, summary)
	checkGitStable(opts.root, gitBefore, gitErr, summary)
	return summary.finish()
}

// runLeasedScenario 在隔离会话内完成生成、启动、HTTP 核验、停机与零污染断言。
func runLeasedScenario(
	ctx context.Context,
	opts options,
	boxExe string,
	testdataExe string,
	leaseName string,
	summary *checkSummary,
) string {
	session, err := localinst.Acquire(localinst.SessionOptions{
		RepoRoot: opts.root,
		Name:     leaseName,
	})
	if err != nil {
		summary.fail("申请隔离会话", err)
		return ""
	}
	released := false
	release := func() {
		released = true
		if releaseErr := session.Release(); releaseErr != nil {
			summary.fail("释放隔离会话", releaseErr)
			return
		}
		summary.pass("释放隔离会话", "隔离会话目录已回收")
	}
	defer func() {
		if !released {
			release()
		}
	}()
	summary.pass("申请隔离会话", "隔离数据目录 "+session.Dirs.Data)

	if err := clearRenderedProfile(session.Dirs.Data); err != nil {
		summary.fail("准备隔离数据目录", err)
		return session.Dirs.Root
	}
	outcome, err := generateTestdata(ctx, testdataExe, opts.root, session.Dirs.Data)
	if err != nil {
		summary.fail("灌入 dev-rich 与增量批次", err)
		return session.Dirs.Root
	}
	summary.pass("灌入 dev-rich 与增量批次", "批次 1 + 批次 2，基底访问 Key ID "+outcome.accessKeyID)

	if err := session.Up(ctx, localinst.UpOptions{BoxExe: boxExe, Key: outcome.accessKey}); err != nil {
		summary.fail("启动真实业务端", err)
		return session.Dirs.Root
	}
	summary.pass("启动真实业务端", "隔离会话 "+leaseName+" 已就绪")

	downPending := true
	defer func() {
		if downPending {
			downSession(ctx, session, summary)
		}
	}()

	client, err := newAPIClient(session.Ports, outcome.accessKey)
	if err != nil {
		summary.fail("构造 HTTP 客户端", err)
		return session.Dirs.Root
	}
	runHTTPChecks(client, outcome, session.Dirs.Data, summary)

	downPending = false
	downSession(ctx, session, summary)
	release()
	return session.Dirs.Root
}

func downSession(ctx context.Context, session *localinst.Session, summary *checkSummary) {
	report, err := session.Down(ctx)
	if err != nil {
		summary.fail("停止实例与零污染检查", err)
		return
	}
	if !report.Clean {
		summary.fail("停止实例与零污染检查", errors.New("停止实例后未取得 clean 零污染报告"))
		return
	}
	summary.pass("停止实例与零污染检查", "protect: clean")
}

// clearRenderedProfile 清空租约申请阶段渲染的启动配置画像，为 fresh 生成让出空目录。
// Up 会按本次 --var 重新渲染画像，因此这里只移除平台渲染物，不触碰其他任何目录内容。
func clearRenderedProfile(dataDir string) error {
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		return fmt.Errorf("读取租约数据目录失败：%w", err)
	}
	for _, entry := range entries {
		if entry.Name() != datapaths.RelServiceProfileFile {
			return fmt.Errorf("租约数据目录存在非预期内容 %q，拒绝自动清理", entry.Name())
		}
	}
	if len(entries) == 0 {
		return nil
	}
	if err := os.Remove(datapaths.ServiceProfileFile(dataDir)); err != nil {
		return fmt.Errorf("移除租约渲染画像失败：%w", err)
	}
	return nil
}

// generateTestdata 执行 fresh 主力批次与增量定向注入批次，并核对两批次的权威实体复用。
func generateTestdata(ctx context.Context, testdataExe, repoRoot, dataDir string) (generationOutcome, error) {
	fresh, err := runGenerate(ctx, testdataExe, repoRoot, dataDir, "--preset", devRichPreset)
	if err != nil {
		return generationOutcome{}, fmt.Errorf("生成 dev-rich 批次失败：%w", err)
	}
	if fresh.BatchIndex != 1 {
		return generationOutcome{}, fmt.Errorf("dev-rich 批次序号 = %d，期望 1", fresh.BatchIndex)
	}
	if !equalStrings(fresh.Topics, expectedFreshTopics) {
		return generationOutcome{}, fmt.Errorf("dev-rich 主题 = %v，期望 %v", fresh.Topics, expectedFreshTopics)
	}
	appended, err := runGenerate(
		ctx, testdataExe, repoRoot, dataDir,
		"--append", "--topics", customInjectTopic, "--custom-json", customInjectSpec,
	)
	if err != nil {
		return generationOutcome{}, fmt.Errorf("增量追加 custom-inject 批次失败：%w", err)
	}
	if appended.BatchIndex != 2 {
		return generationOutcome{}, fmt.Errorf("增量批次序号 = %d，期望 2", appended.BatchIndex)
	}
	if !equalStrings(appended.Topics, expectedAppendTopics) {
		return generationOutcome{}, fmt.Errorf("增量批次主题 = %v，期望 %v", appended.Topics, expectedAppendTopics)
	}
	if appended.AccessKey != fresh.AccessKey {
		return generationOutcome{}, errors.New("增量批次未幂等复用既有基底访问 Key")
	}
	if appended.BaseEntities.AccessKeyID != fresh.BaseEntities.AccessKeyID {
		return generationOutcome{}, fmt.Errorf(
			"增量批次访问 Key ID = %s，期望复用 %s",
			appended.BaseEntities.AccessKeyID, fresh.BaseEntities.AccessKeyID,
		)
	}
	if appended.BaseEntities.RoleID != fresh.BaseEntities.RoleID {
		return generationOutcome{}, fmt.Errorf(
			"增量批次角色 = %s，期望复用 %s",
			appended.BaseEntities.RoleID, fresh.BaseEntities.RoleID,
		)
	}
	return generationOutcome{
		accessKey:   fresh.AccessKey,
		accessKeyID: fresh.BaseEntities.AccessKeyID,
		roleID:      fresh.BaseEntities.RoleID,
	}, nil
}

// generationOutcome 是端到端验收依赖的生成器产出。
type generationOutcome struct {
	accessKey   string
	accessKeyID string
	roleID      string
}

// runGenerate 调用生成器一次并把 JSON 输出解析为契约结果。
func runGenerate(ctx context.Context, testdataExe, repoRoot, dataDir string, extra ...string) (generationResult, error) {
	args := []string{"generate", "--out", dataDir, "--root", repoRoot}
	args = append(args, extra...)
	args = append(args, "--json")
	payload, err := runTool(ctx, testdataExe, args...)
	if err != nil {
		return generationResult{}, err
	}
	var result generationResult
	if err := json.Unmarshal(payload, &result); err != nil {
		return generationResult{}, fmt.Errorf("解析生成结果失败：%w", err)
	}
	if !result.OK {
		return generationResult{}, errors.New("生成结果 ok 不为 true")
	}
	if strings.TrimSpace(result.AccessKey) == "" {
		return generationResult{}, errors.New("生成结果缺少 accessKey")
	}
	if strings.TrimSpace(result.BaseEntities.AccessKeyID) == "" || strings.TrimSpace(result.BaseEntities.RoleID) == "" {
		return generationResult{}, errors.New("生成结果缺少 baseEntities 权威标识")
	}
	return result, nil
}

// buildTestdata 把当前源码的 eucli-testdata 编译到本次专属临时目录。
func buildTestdata(ctx context.Context, repoRoot, workDir string) (string, error) {
	exeName := "eucli-testdata"
	if runtime.GOOS == "windows" {
		exeName += ".exe"
	}
	exePath := filepath.Join(workDir, exeName)
	command := exec.CommandContext(ctx, "go", "build", "-trimpath", "-o", exePath, "./eucli-testdata")
	command.Dir = filepath.Join(repoRoot, ".dev-tools")
	command.Env = os.Environ()
	var output bytes.Buffer
	command.Stdout = &output
	command.Stderr = &output
	if err := command.Run(); err != nil {
		return "", fmt.Errorf("编译 eucli-testdata 失败：%w（%s）", err, strings.TrimSpace(output.String()))
	}
	info, err := os.Stat(exePath)
	if err != nil || info.IsDir() {
		return "", errors.New("eucli-testdata 编译产物无效")
	}
	return exePath, nil
}

// runTool 执行一次测试数据生成器调用并返回标准输出。
func runTool(ctx context.Context, exe string, args ...string) ([]byte, error) {
	command := exec.CommandContext(ctx, exe, args...)
	command.Env = os.Environ()
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		return nil, fmt.Errorf("执行 eucli-testdata %s 失败：%w（%s）", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

// runHTTPChecks 逐项核验生成数据在真实业务端 HTTP 接口上的可读性。
func runHTTPChecks(client apiClient, outcome generationOutcome, dataDir string, summary *checkSummary) {
	runCheck(summary, "启动配置画像", func() (string, error) {
		return checkServiceProfile(dataDir, outcome.accessKey)
	})
	runCheck(summary, "供应商列表", func() (string, error) { return checkProviders(client) })
	runCheck(summary, "角色列表", func() (string, error) { return checkRoles(client) })
	runCheck(summary, "模型组列表", func() (string, error) { return checkModelGroups(client) })
	runCheck(summary, "工作区列表", func() (string, error) { return checkWorkspaces(client) })
	runCheck(summary, "多工作桌面列表", func() (string, error) { return checkDesks(client) })
	runCheck(summary, "长期访问 Key 列表", func() (string, error) {
		return checkAccessKeys(client, outcome.accessKeyID)
	})
	runCheck(summary, "占位符库", func() (string, error) { return checkPlaceholders(client) })
	runCheck(summary, "提示词库", func() (string, error) {
		return checkPromptLibrary(client, outcome.roleID)
	})
	runCheck(summary, "任务树", func() (string, error) { return checkTaskTree(client, outcome.roleID) })
	runSessionChecks(client, outcome.roleID, summary)
}

// runCheck 执行单项检查并记录通过或失败。
func runCheck(summary *checkSummary, name string, check func() (string, error)) {
	detail, err := check()
	if err != nil {
		summary.fail(name, err)
		return
	}
	summary.pass(name, detail)
}

// checkServiceProfile 确认业务端启动画像的访问钥匙与生成器产出一致。
func checkServiceProfile(dataDir, accessKey string) (string, error) {
	payload, err := os.ReadFile(datapaths.ServiceProfileFile(dataDir))
	if err != nil {
		return "", fmt.Errorf("读取启动配置画像失败：%w", err)
	}
	var profile struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(payload, &profile); err != nil {
		return "", fmt.Errorf("解析启动配置画像失败：%w", err)
	}
	if profile.Key != accessKey {
		return "", errors.New("启动配置画像的访问钥匙与生成器 accessKey 不一致")
	}
	return "画像访问钥匙与生成器 accessKey 一致", nil
}

func checkProviders(client apiClient) (string, error) {
	var providers []types.Provider
	if err := client.getInto("/api/providers", &providers); err != nil {
		return "", err
	}
	if len(providers) < 4 {
		return "", fmt.Errorf("供应商数量 = %d，期望至少 4", len(providers))
	}
	return fmt.Sprintf("共 %d 个供应商", len(providers)), nil
}

func checkRoles(client apiClient) (string, error) {
	var roles []types.Role
	if err := client.getInto("/api/roles", &roles); err != nil {
		return "", err
	}
	if len(roles) < 4 {
		return "", fmt.Errorf("角色数量 = %d，期望至少 4", len(roles))
	}
	return fmt.Sprintf("共 %d 个角色", len(roles)), nil
}

func checkModelGroups(client apiClient) (string, error) {
	var groups []types.ModelGroup
	if err := client.getInto("/api/model-groups", &groups); err != nil {
		return "", err
	}
	if len(groups) < 3 {
		return "", fmt.Errorf("模型组数量 = %d，期望至少 3", len(groups))
	}
	return fmt.Sprintf("共 %d 个模型组", len(groups)), nil
}

func checkWorkspaces(client apiClient) (string, error) {
	var workspaces []types.Workspace
	if err := client.getInto("/api/workspaces", &workspaces); err != nil {
		return "", err
	}
	if len(workspaces) < 2 {
		return "", fmt.Errorf("工作区数量 = %d，期望至少 2", len(workspaces))
	}
	return fmt.Sprintf("共 %d 个工作区", len(workspaces)), nil
}

func checkDesks(client apiClient) (string, error) {
	var desks types.SessionDesks
	if err := client.getInto("/api/sessions/desks", &desks); err != nil {
		return "", err
	}
	if len(desks.Desks) < 3 {
		return "", fmt.Errorf("工作桌面数量 = %d，期望至少 3", len(desks.Desks))
	}
	if desks.Desks[0].ID != types.DefaultSessionDeskID {
		return "", fmt.Errorf("首张桌面 ID = %q，期望 %q", desks.Desks[0].ID, types.DefaultSessionDeskID)
	}
	groupCount := 0
	coloredExtra := 0
	for i, desk := range desks.Desks {
		if strings.TrimSpace(desk.Name) == "" {
			return "", fmt.Errorf("第 %d 张桌面缺少名称", i)
		}
		if i > 0 && strings.TrimSpace(desk.Color) != "" {
			coloredExtra++
		}
		for _, item := range desk.Items {
			if item.Type == types.SessionDeskItemGroup && item.Group != nil {
				groupCount++
			}
		}
	}
	if coloredExtra < 2 || groupCount < 4 {
		return "", fmt.Errorf("多工作桌面骨架不完整：带色扩展桌面=%d，分组=%d", coloredExtra, groupCount)
	}
	return fmt.Sprintf("共 %d 张桌面（含 %d 个分组）", len(desks.Desks), groupCount), nil
}

func checkAccessKeys(client apiClient, accessKeyID string) (string, error) {
	var keys []types.PersistentKeyView
	if err := client.getInto("/api/access/persistent-keys", &keys); err != nil {
		return "", err
	}
	for _, key := range keys {
		if key.ID != accessKeyID {
			continue
		}
		if !key.Enabled {
			return "", fmt.Errorf("生成器访问 Key %s 未启用", accessKeyID)
		}
		return "列表包含生成器访问 Key " + accessKeyID, nil
	}
	return "", fmt.Errorf("长期访问 Key 列表缺少生成器访问 Key %s", accessKeyID)
}

func checkPlaceholders(client apiClient) (string, error) {
	var library types.PlaceholderLibrary
	if err := client.getInto("/api/placeholders", &library); err != nil {
		return "", err
	}
	if len(library.Placeholders) == 0 {
		return "", errors.New("占位符库为空")
	}
	return fmt.Sprintf("共 %d 个占位符", len(library.Placeholders)), nil
}

func checkPromptLibrary(client apiClient, roleID string) (string, error) {
	path := "/api/prompt-library/" + types.PromptScopeRole + "?ownerId=" + url.QueryEscape(roleID)
	var library types.PromptLibrary
	if err := client.getInto(path, &library); err != nil {
		return "", err
	}
	if len(library.Prompts) == 0 {
		return "", errors.New("角色作用域提示词库为空")
	}
	return fmt.Sprintf("角色作用域共 %d 条提示词", len(library.Prompts)), nil
}

func checkTaskTree(client apiClient, roleID string) (string, error) {
	path := "/api/tasks/" + types.TaskScopeRole + "?ownerId=" + url.QueryEscape(roleID)
	var tree types.TaskTree
	if err := client.getInto(path, &tree); err != nil {
		return "", err
	}
	if len(tree.Tasks) == 0 {
		return "", errors.New("角色作用域任务树为空")
	}
	return fmt.Sprintf("角色作用域共 %d 个根任务", len(tree.Tasks)), nil
}

// sessionCatalog 是角色会话清单中验收所需的两类会话标识。
type sessionCatalog struct {
	richIDs  map[string]string
	customID string
}

// runSessionChecks 核验会话清单、高质量渲染内容与定向注入内容。
func runSessionChecks(client apiClient, roleID string, summary *checkSummary) {
	catalog, err := loadSessionCatalog(client, roleID)
	if err != nil {
		summary.fail("角色会话清单", err)
		return
	}
	summary.pass("角色会话清单", fmt.Sprintf("含 %d 类高质量会话与 1 个定制注入会话", len(catalog.richIDs)))
	runCheck(summary, "高质量渲染会话内容", func() (string, error) {
		return checkRichSessionContent(client, roleID, catalog.richIDs)
	})
	runCheck(summary, "定制注入会话内容", func() (string, error) {
		return checkInjectedSessionContent(client, roleID, catalog.customID)
	})
}

// loadSessionCatalog 读取角色会话清单并定位 4 类高质量会话与定制注入会话。
func loadSessionCatalog(client apiClient, roleID string) (sessionCatalog, error) {
	var sessions []types.SessionSummary
	path := "/api/roles/" + url.PathEscape(roleID) + "/sessions"
	if err := client.getInto(path, &sessions); err != nil {
		return sessionCatalog{}, err
	}
	catalog := sessionCatalog{richIDs: make(map[string]string, len(richSessionTitleMarkers))}
	for _, session := range sessions {
		for _, marker := range richSessionTitleMarkers {
			if strings.Contains(session.Title, marker) {
				catalog.richIDs[marker] = session.ID
			}
		}
		if session.Title == customSessionTitle {
			catalog.customID = session.ID
		}
	}
	var missing []string
	for _, marker := range richSessionTitleMarkers {
		if _, ok := catalog.richIDs[marker]; !ok {
			missing = append(missing, marker)
		}
	}
	if len(missing) > 0 {
		return sessionCatalog{}, fmt.Errorf("缺少高质量会话：%s", strings.Join(missing, "、"))
	}
	if catalog.customID == "" {
		return sessionCatalog{}, fmt.Errorf("缺少增量注入会话 %q", customSessionTitle)
	}
	return catalog, nil
}

// checkRichSessionContent 逐个读回高质量会话，核对消息正文、工具部件、分支标识与附件。
func checkRichSessionContent(client apiClient, roleID string, sessionIDs map[string]string) (string, error) {
	sawContent := false
	sawToolPart := false
	sawBranch := false
	sawAttachment := false
	for marker, sessionID := range sessionIDs {
		session, err := loadSession(client, roleID, sessionID)
		if err != nil {
			return "", fmt.Errorf("%s：%w", marker, err)
		}
		if len(session.Messages) == 0 {
			return "", fmt.Errorf("%s 没有消息", marker)
		}
		for _, message := range session.Messages {
			if strings.TrimSpace(message.Content) != "" {
				sawContent = true
			}
			if message.BranchID != "" && message.BranchID != "main" {
				sawBranch = true
			}
			if len(message.Attachments) > 0 {
				sawAttachment = true
			}
			for _, part := range message.Parts {
				if part.Type == "tool" && part.Result != nil {
					sawToolPart = true
				}
			}
		}
	}
	if !sawContent {
		return "", errors.New("高质量会话没有可读的消息正文")
	}
	if !sawToolPart {
		return "", errors.New("高质量会话缺少结构化工具部件")
	}
	if !sawBranch {
		return "", errors.New("高质量会话缺少独立分支标识")
	}
	if !sawAttachment {
		return "", errors.New("高质量会话缺少多模态附件")
	}
	return "4 类会话的消息正文、工具部件、分支标识与附件均可读", nil
}

// checkInjectedSessionContent 读回定制会话，核对正文、思考部件、分支、父链与错误样本。
func checkInjectedSessionContent(client apiClient, roleID, sessionID string) (string, error) {
	session, err := loadSession(client, roleID, sessionID)
	if err != nil {
		return "", err
	}
	if len(session.Messages) != 4 {
		return "", fmt.Errorf("定制会话消息数 = %d，期望 4", len(session.Messages))
	}
	sawReasoning := false
	sawBranch := false
	sawParent := false
	sawError := false
	for _, message := range session.Messages {
		if strings.TrimSpace(message.Content) == "" {
			return "", errors.New("定制会话存在空正文消息")
		}
		if message.BranchID == customBranchID {
			sawBranch = true
		}
		if message.ParentMessageID != "" {
			sawParent = true
		}
		if message.Error != nil {
			sawError = true
		}
		for _, part := range message.Parts {
			if part.Type == "reasoning" && strings.TrimSpace(part.Text) != "" {
				sawReasoning = true
			}
		}
	}
	if !sawReasoning {
		return "", errors.New("定制会话缺少思考部件")
	}
	if !sawBranch {
		return "", fmt.Errorf("定制会话缺少分支标识 %s", customBranchID)
	}
	if !sawParent {
		return "", errors.New("定制会话缺少父子消息链")
	}
	if !sawError {
		return "", errors.New("定制会话缺少注入的错误样本")
	}
	return "定制会话的正文、思考部件、分支、父链与错误样本均可读", nil
}

// loadSession 读回单个会话的完整事实。
func loadSession(client apiClient, roleID, sessionID string) (types.Session, error) {
	path := "/api/roles/" + url.PathEscape(roleID) + "/sessions/" + url.PathEscape(sessionID)
	var session types.Session
	if err := client.getInto(path, &session); err != nil {
		return types.Session{}, err
	}
	return session, nil
}

// apiClient 直连租约 api 端口，统一携带生成器产出的长期访问 Key。
type apiClient struct {
	baseURL string
	key     string
	client  *http.Client
}

// newAPIClient 依赖隔离会话分配的 api 端口构造直连客户端。
func newAPIClient(ports map[string]int, accessKey string) (apiClient, error) {
	port := ports["api"]
	if port < 1 || port > 65535 {
		return apiClient{}, fmt.Errorf("隔离会话 api 端口 = %d，非法", port)
	}
	return apiClient{
		baseURL: "http://127.0.0.1:" + strconv.Itoa(port),
		key:     accessKey,
		client:  &http.Client{Timeout: apiTimeout},
	}, nil
}

// getInto 发起 GET 请求并把统一信封中的 data 解码到 target。
func (c apiClient) getInto(path string, target any) error {
	data, err := c.get(path)
	if err != nil {
		return err
	}
	if len(data) == 0 {
		return fmt.Errorf("GET %s 响应缺少 data", path)
	}
	if err := json.Unmarshal(data, target); err != nil {
		return fmt.Errorf("解析 GET %s 的 data 失败：%w", path, err)
	}
	return nil
}

// get 发起 GET 请求并返回统一信封中的 data 原文。
func (c apiClient) get(path string) (json.RawMessage, error) {
	request, err := http.NewRequest(http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return nil, fmt.Errorf("构造请求 %s 失败：%w", path, err)
	}
	request.Header.Set("Authorization", "Bearer "+c.key)
	response, err := c.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("请求 %s 失败：%w", path, err)
	}
	defer func() { _ = response.Body.Close() }()
	payload, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, fmt.Errorf("读取 %s 响应失败：%w", path, err)
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s 返回 %d：%s", path, response.StatusCode, excerpt(payload))
	}
	var envelope struct {
		Data  json.RawMessage `json:"data"`
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return nil, fmt.Errorf("解析 %s 响应失败：%w", path, err)
	}
	if len(envelope.Error) > 0 && string(envelope.Error) != "null" {
		return nil, fmt.Errorf("GET %s 返回错误：%s", path, excerpt(envelope.Error))
	}
	return envelope.Data, nil
}

// excerpt 截断过长响应片段，保留可定位的错误上下文。
func excerpt(payload []byte) string {
	const limit = 400
	text := strings.TrimSpace(string(payload))
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "…"
}

// runLegacyScenario 在独立临时目录演练冻结历史样本生成与安全回收。
func runLegacyScenario(ctx context.Context, testdataExe, repoRoot, workDir string, summary *checkSummary) {
	legacyDir := filepath.Join(workDir, "legacy")
	payload, err := runTool(
		ctx, testdataExe,
		"generate", "--out", legacyDir, "--root", repoRoot, "--topics", legacyTopic, "--json",
	)
	if err != nil {
		summary.fail("冻结历史样本生成", err)
		return
	}
	var generated generationResult
	if err := json.Unmarshal(payload, &generated); err != nil {
		summary.fail("冻结历史样本生成", fmt.Errorf("解析生成结果失败：%w", err))
		return
	}
	if !generated.OK {
		summary.fail("冻结历史样本生成", errors.New("生成结果 ok 不为 true"))
		return
	}
	versionPath := datapaths.VersionFile(filepath.Join(legacyDir, "v1-clean"))
	if _, err := os.Stat(versionPath); err != nil {
		summary.fail("冻结历史样本结构", fmt.Errorf("v1-clean/.meta/version.json 不可读：%w", err))
		return
	}
	summary.pass("冻结历史样本结构", "v1-clean/.meta/version.json 存在")

	cleanPayload, err := runTool(
		ctx, testdataExe, "clean", "--out", legacyDir, "--root", repoRoot, "--json",
	)
	if err != nil {
		summary.fail("安全回收生成器目录", err)
		return
	}
	var cleaned cleanResult
	if err := json.Unmarshal(cleanPayload, &cleaned); err != nil {
		summary.fail("安全回收生成器目录", fmt.Errorf("解析清理结果失败：%w", err))
		return
	}
	if !cleaned.OK || !cleaned.Removed {
		summary.fail("安全回收生成器目录", fmt.Errorf("清理结果 = %#v", cleaned))
		return
	}
	if _, err := os.Stat(legacyDir); !errors.Is(err, os.ErrNotExist) {
		summary.fail("安全回收生成器目录", errors.New("clean 后目标目录仍然存在"))
		return
	}
	summary.pass("安全回收生成器目录", "clean 已彻底删除目标目录")
}

// runNewPresetsScenario 验证 provider-plugins-ready 与 migration-heavy-v130 预设可生成、落盘结构合法并能安全回收。
func runNewPresetsScenario(ctx context.Context, testdataExe, repoRoot, workDir string, summary *checkSummary) {
	pluginDir := filepath.Join(workDir, "provider-plugins-ready")
	if _, err := runGenerate(ctx, testdataExe, repoRoot, pluginDir, "--preset", "provider-plugins-ready"); err != nil {
		summary.fail("provider-plugins-ready 预设生成", err)
	} else {
		stateFile := filepath.Join(datapaths.ProviderPluginsDataDir(pluginDir), "td-plugin-dual", "state.json")
		if _, err := os.Stat(stateFile); err != nil {
			summary.fail("provider-plugins-ready 预设生成", fmt.Errorf("缺少插件状态登记文件：%w", err))
		} else if _, err := runTool(ctx, testdataExe, "clean", "--out", pluginDir, "--root", repoRoot, "--json"); err != nil {
			summary.fail("provider-plugins-ready 预设生成", fmt.Errorf("clean 失败：%w", err))
		} else {
			summary.pass("provider-plugins-ready 预设生成", "双模供应商与插件登记项生成并安全回收")
		}
	}

	heavyDir := filepath.Join(workDir, "migration-heavy-v130")
	payload, err := runTool(
		ctx, testdataExe,
		"generate", "--out", heavyDir, "--root", repoRoot, "--preset", "migration-heavy-v130", "--json",
	)
	if err != nil {
		summary.fail("migration-heavy-v130 预设生成", err)
		return
	}
	var generated generationResult
	if err := json.Unmarshal(payload, &generated); err != nil {
		summary.fail("migration-heavy-v130 预设生成", fmt.Errorf("解析生成结果失败：%w", err))
		return
	}
	if !generated.OK {
		summary.fail("migration-heavy-v130 预设生成", errors.New("生成结果 ok 不为 true"))
		return
	}
	for _, required := range []string{
		datapaths.VersionFile(heavyDir),
		filepath.Join(heavyDir, "providers", "td-legacy-openai", "data.json"),
		filepath.Join(heavyDir, "uploads"),
		filepath.Join(heavyDir, "workspaces", "unrelated-blobs"),
		filepath.Join(heavyDir, "cache"),
	} {
		if _, err := os.Stat(required); err != nil {
			summary.fail("migration-heavy-v130 预设生成", fmt.Errorf("缺少预期产物 %s：%w", required, err))
			return
		}
	}
	if _, err := runTool(ctx, testdataExe, "clean", "--out", heavyDir, "--root", repoRoot, "--json"); err != nil {
		summary.fail("migration-heavy-v130 预设生成", fmt.Errorf("clean 失败：%w", err))
		return
	}
	summary.pass("migration-heavy-v130 预设生成", "v1.3.0 待升级数据区与重负载无关目录生成并安全回收")
}

// checkSessionReleased 断言隔离会话临时目录在释放后已彻底删除。
func checkSessionReleased(sessionRoot string, summary *checkSummary) {
	if sessionRoot == "" {
		return
	}
	if _, err := os.Stat(sessionRoot); !errors.Is(err, os.ErrNotExist) {
		summary.fail("确认隔离会话已清理", fmt.Errorf("隔离会话目录 %s 仍然存在", sessionRoot))
		return
	}
	summary.pass("确认隔离会话已清理", "隔离会话目录已删除")
}

// captureGitStatus 读取源码工作区的完整状态。
func captureGitStatus(root string) (string, error) {
	command := exec.Command("git", "status", "--porcelain=v1", "--untracked-files=all")
	command.Dir = root
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		return "", fmt.Errorf("读取源码状态失败：%w（%s）", err, strings.TrimSpace(stderr.String()))
	}
	return strings.ReplaceAll(stdout.String(), "\r\n", "\n"), nil
}

// checkGitStable 断言验证过程没有改写源码工作区状态。
func checkGitStable(root, before string, beforeErr error, summary *checkSummary) {
	if beforeErr != nil {
		return
	}
	after, err := captureGitStatus(root)
	if err != nil {
		summary.fail("确认源码未被验证改写", err)
		return
	}
	if after != before {
		summary.fail("确认源码未被验证改写", errors.New("验证运行改写了源码工作区状态"))
		return
	}
	summary.pass("确认源码未被验证改写", "git status 前后一致")
}

// equalStrings 判断两个字符串切片完全一致。
func equalStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

// checkSummary 逐项记录验证结果并输出简短摘要。
type checkSummary struct {
	out      io.Writer
	passed   int
	failures []error
}

// pass 记录一项通过。
func (s *checkSummary) pass(name, detail string) {
	s.passed++
	_, _ = fmt.Fprintf(s.out, "[检查] 通过：%s（%s）\n", name, detail)
}

// fail 记录一项失败。
func (s *checkSummary) fail(name string, err error) {
	if err == nil {
		err = errors.New("未知失败")
	}
	s.failures = append(s.failures, fmt.Errorf("%s：%w", name, err))
	_, _ = fmt.Fprintf(s.out, "[检查] 失败：%s（%v）\n", name, err)
}

// finish 输出汇总并返回全部失败；全部通过时返回 nil。
func (s *checkSummary) finish() error {
	if len(s.failures) == 0 {
		_, _ = fmt.Fprintf(s.out, "[汇总] 全部 %d 项检查通过。\n", s.passed)
		return nil
	}
	_, _ = fmt.Fprintf(s.out, "[汇总] %d 项通过，%d 项失败。\n", s.passed, len(s.failures))
	return errors.Join(s.failures...)
}
