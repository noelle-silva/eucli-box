// Command eucli-mock-llm 是双协议剧本化仿真模型上游的独立命令行工具：
// 提供 serve、list、validate 与 init-example 四个子命令，
// 供日常客户端联调、流式性能压测与真机验收复用。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"devtools/eucli-mock-llm/engine"
	"devtools/eucli-mock-llm/scenarios"
	"devtools/eucli-mock-llm/server"
)

const (
	// defaultServeAddr 是 serve 子命令的默认监听地址。
	defaultServeAddr = "127.0.0.1:18080"
	// gracefulShutdownTimeout 是收到退出信号后等待在途请求结束的上限。
	gracefulShutdownTimeout = 5 * time.Second

	exitCodeSuccess = 0
	exitCodeFailure = 1
	exitCodeUsage   = 2
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run 是命令行的统一入口：分发子命令并统一处理用法与未知子命令。
func run(args []string, stdout io.Writer, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return exitCodeUsage
	}
	switch args[0] {
	case "serve":
		return runServeWithSignals(args[1:], stdout, stderr)
	case "list":
		return runList(args[1:], stdout, stderr)
	case "validate":
		return runValidate(args[1:], stdout, stderr)
	case "init-example":
		return runInitExample(args[1:], stdout, stderr)
	case "help", "-h", "--help":
		printUsage(stdout)
		return exitCodeSuccess
	default:
		_, _ = fmt.Fprintf(stderr, "未知子命令：%s\n\n", args[0])
		printUsage(stderr)
		return exitCodeUsage
	}
}

// runServeWithSignals 绑定进程退出信号后启动 serve；信号只影响真实命令行入口，测试直接调用 runServe。
func runServeWithSignals(args []string, stdout io.Writer, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runServe(ctx, args, stdout, stderr)
}

// stringList 是支持重复传入的字符串参数值，用于 --scenarios 多文件挂载。
type stringList []string

// String 返回逗号分隔的参数值，供 flag 包展示默认值。
func (list *stringList) String() string {
	return strings.Join(*list, ",")
}

// Set 追加一个非空参数值；重复传入即追加多个场景文件。
func (list *stringList) Set(value string) error {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return errors.New("场景文件路径不能为空")
	}
	*list = append(*list, trimmed)
	return nil
}

// loadOptions 是 serve、list、validate 共用的场景加载参数。
type loadOptions struct {
	scenarios    stringList
	scenariosDir string
	noBuiltin    bool
}

// register 在子命令参数集上注册共用的场景加载参数。
func (options *loadOptions) register(flags *flag.FlagSet) {
	flags.Var(&options.scenarios, "scenarios", "外挂自定义场景 JSON 文件路径，可重复传入")
	flags.StringVar(&options.scenariosDir, "scenarios-dir", "", "外挂自定义场景目录（按词典序加载全部 .json）")
	flags.BoolVar(&options.noBuiltin, "no-builtin", false, "不加载内置模型与 18 套场景（必须配合自定义场景）")
}

// validateSources 校验参数组合：禁用内置场景时必须至少提供一份自定义场景来源。
func (options loadOptions) validateSources() error {
	if options.noBuiltin && len(options.scenarios) == 0 && strings.TrimSpace(options.scenariosDir) == "" {
		return errors.New("--no-builtin 必须配合至少一个 --scenarios 或 --scenarios-dir 自定义场景来源")
	}
	return nil
}

// loadEngine 按参数加载内置与自定义场景，合并校验后构建仿真引擎。
// 该函数同时充当 serve 的热重载回调，保证重载与启动使用完全一致的加载规则。
func (options loadOptions) loadEngine() (*engine.Engine, error) {
	extras, err := options.loadExtras()
	if err != nil {
		return nil, err
	}
	var models []engine.ModelSpec
	var builtinScenarios []engine.Scenario
	if !options.noBuiltin {
		models = scenarios.DefaultModels()
		builtinScenarios = scenarios.Builtin()
	}
	mergedModels, mergedScenarios, err := engine.Merge(models, builtinScenarios, extras)
	if err != nil {
		return nil, err
	}
	return engine.New(mergedModels, mergedScenarios)
}

// loadExtras 先加载全部 --scenarios 文件，再按词典序加载 --scenarios-dir 目录下的 .json 文件。
func (options loadOptions) loadExtras() ([]engine.ScenarioFile, error) {
	extras := make([]engine.ScenarioFile, 0, len(options.scenarios)+1)
	for _, path := range options.scenarios {
		file, err := engine.LoadFile(path)
		if err != nil {
			return nil, err
		}
		extras = append(extras, file)
	}
	if dir := strings.TrimSpace(options.scenariosDir); dir != "" {
		files, err := engine.LoadDir(dir)
		if err != nil {
			return nil, err
		}
		extras = append(extras, files...)
	}
	return extras, nil
}

// serveOptions 是 serve 子命令的完整参数。
type serveOptions struct {
	loadOptions
	addr         string
	apiKey       string
	openAIKey    string
	anthropicKey string
	jsonOutput   bool
}

// parseServeOptions 解析并校验 serve 参数。
func parseServeOptions(args []string) (serveOptions, error) {
	options := serveOptions{addr: defaultServeAddr}
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	options.register(flags)
	flags.StringVar(&options.addr, "addr", defaultServeAddr, "监听地址，如 127.0.0.1:18080 或 127.0.0.1:0")
	flags.StringVar(&options.apiKey, "api-key", "", "通用鉴权 Key")
	flags.StringVar(&options.openAIKey, "openai-key", "", "OpenAI 协议专用鉴权 Key（未配置时回退到通用 Key）")
	flags.StringVar(&options.anthropicKey, "anthropic-key", "", "Anthropic 协议专用鉴权 Key（未配置时回退到通用 Key）")
	flags.BoolVar(&options.jsonOutput, "json", false, "就绪后向 stdout 输出一行结构化 JSON")
	if err := parseCommandFlags(flags, args); err != nil {
		return serveOptions{}, err
	}
	if strings.TrimSpace(options.addr) == "" {
		return serveOptions{}, errors.New("--addr 不能为空")
	}
	return options, nil
}

// runServe 启动仿真服务并阻塞到 ctx 结束，随后在 5 秒上限内优雅关机。
func runServe(ctx context.Context, args []string, stdout io.Writer, stderr io.Writer) int {
	options, err := parseServeOptions(args)
	if errors.Is(err, flag.ErrHelp) {
		printServeUsage(stdout)
		return exitCodeSuccess
	}
	if err != nil {
		return reportArgumentError(stderr, printServeUsage, err)
	}
	if err := options.validateSources(); err != nil {
		return reportArgumentError(stderr, printServeUsage, err)
	}
	eng, err := options.loadEngine()
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "加载场景配置失败："+err.Error())
		return exitCodeFailure
	}
	running, err := server.Start(options.addr, server.Config{
		Engine:       eng,
		APIKey:       options.apiKey,
		OpenAIKey:    options.openAIKey,
		AnthropicKey: options.anthropicKey,
		ReloadFunc:   options.loadEngine,
	})
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "启动仿真服务失败："+err.Error())
		return exitCodeFailure
	}
	if err := printServeReady(stdout, running, options.jsonOutput); err != nil {
		_, _ = fmt.Fprintln(stderr, err.Error())
		_ = shutdownServer(running)
		return exitCodeFailure
	}
	<-ctx.Done()
	if err := shutdownServer(running); err != nil {
		_, _ = fmt.Fprintln(stderr, "关闭仿真服务失败："+err.Error())
		return exitCodeFailure
	}
	return exitCodeSuccess
}

// shutdownServer 在固定上限内优雅关闭仿真服务。
func shutdownServer(running *server.RunningServer) error {
	shutdownCtx, cancel := context.WithTimeout(context.Background(), gracefulShutdownTimeout)
	defer cancel()
	return running.Close(shutdownCtx)
}

// serveReadyPayload 是 serve --json 输出的就绪信息。
type serveReadyPayload struct {
	OK               bool   `json:"ok"`
	Addr             string `json:"addr"`
	BaseURL          string `json:"baseUrl"`
	OpenAIBaseURL    string `json:"openaiBaseUrl"`
	AnthropicBaseURL string `json:"anthropicBaseUrl"`
	Models           int    `json:"models"`
	Scenarios        int    `json:"scenarios"`
}

// printServeReady 输出启动就绪信息：--json 模式写单行 JSON，否则写简洁中文摘要。
func printServeReady(output io.Writer, running *server.RunningServer, jsonOutput bool) error {
	eng := running.Server.Engine()
	modelCount := len(eng.Models(""))
	scenarioCount := len(eng.Scenarios())
	if jsonOutput {
		return writeJSONLine(output, serveReadyPayload{
			OK:               true,
			Addr:             running.Addr,
			BaseURL:          running.BaseURL,
			OpenAIBaseURL:    running.OpenAIBaseURL,
			AnthropicBaseURL: running.AnthropicBaseURL,
			Models:           modelCount,
			Scenarios:        scenarioCount,
		})
	}
	_, _ = fmt.Fprintln(output, "仿真模型上游已启动：")
	_, _ = fmt.Fprintf(output, "  监听地址：%s\n", running.Addr)
	_, _ = fmt.Fprintf(output, "  OpenAI BaseURL：%s\n", running.OpenAIBaseURL)
	_, _ = fmt.Fprintf(output, "  Anthropic BaseURL：%s\n", running.AnthropicBaseURL)
	_, _ = fmt.Fprintf(output, "  已加载模型：%d 个，场景：%d 条\n", modelCount, scenarioCount)
	_, _ = fmt.Fprintf(output, "  场景列表：GET %s/_mock/scenarios\n", running.BaseURL)
	_, _ = fmt.Fprintf(output, "  热重载：POST %s/_mock/reload（重新读取 --scenarios 与 --scenarios-dir）\n", running.BaseURL)
	_, _ = fmt.Fprintln(output, "  按 Ctrl+C 停止服务")
	return nil
}

// listPayload 是 list --json 输出的完整目录。
type listPayload struct {
	OK        bool                     `json:"ok"`
	Models    []engine.ModelSpec       `json:"models"`
	Scenarios []engine.ScenarioSummary `json:"scenarios"`
}

// runList 列出当前生效的全部模型与场景剧本。
func runList(args []string, stdout io.Writer, stderr io.Writer) int {
	options := loadOptions{}
	jsonOutput := false
	flags := flag.NewFlagSet("list", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	options.register(flags)
	flags.BoolVar(&jsonOutput, "json", false, "输出稳定结构化 JSON")
	err := parseCommandFlags(flags, args)
	if errors.Is(err, flag.ErrHelp) {
		printListUsage(stdout)
		return exitCodeSuccess
	}
	if err != nil {
		return reportArgumentError(stderr, printListUsage, err)
	}
	if err := options.validateSources(); err != nil {
		return reportArgumentError(stderr, printListUsage, err)
	}
	eng, err := options.loadEngine()
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "加载场景配置失败："+err.Error())
		return exitCodeFailure
	}
	if jsonOutput {
		payload := listPayload{OK: true, Models: eng.Models(""), Scenarios: eng.Scenarios()}
		if err := writeJSONLine(stdout, payload); err != nil {
			_, _ = fmt.Fprintln(stderr, err.Error())
			return exitCodeFailure
		}
		return exitCodeSuccess
	}
	writeCatalog(stdout, eng)
	return exitCodeSuccess
}

// writeCatalog 以清晰表格输出模型与场景清单。
func writeCatalog(output io.Writer, eng *engine.Engine) {
	models := eng.Models("")
	_, _ = fmt.Fprintf(output, "模型（%d）：\n", len(models))
	modelRows := make([][]string, 0, len(models))
	for _, model := range models {
		modelRows = append(modelRows, []string{
			model.ID,
			displayNameOf(model),
			protocolsText(model.Protocols),
		})
	}
	writeTable(output, []string{"ID", "名称", "协议"}, modelRows)

	summaries := eng.Scenarios()
	_, _ = fmt.Fprintf(output, "\n场景（%d）：\n", len(summaries))
	scenarioRows := make([][]string, 0, len(summaries))
	for _, summary := range summaries {
		scenarioRows = append(scenarioRows, []string{
			summary.ID,
			strconv.Itoa(summary.Priority),
			describeMatch(summary),
			strconv.Itoa(summary.StepCount),
			orDash(summary.Description),
		})
	}
	writeTable(output, []string{"ID", "优先级", "匹配条件", "步数", "简介"}, scenarioRows)
}

// displayNameOf 返回模型的展示名，缺省时回退到模型 ID。
func displayNameOf(model engine.ModelSpec) string {
	if strings.TrimSpace(model.DisplayName) != "" {
		return model.DisplayName
	}
	return model.ID
}

// protocolsText 返回模型支持的协议描述，空列表表示全部协议。
func protocolsText(protocols []string) string {
	if len(protocols) == 0 {
		return "全部"
	}
	return strings.Join(protocols, "、")
}

// describeMatch 把场景匹配条件渲染为一行可读文本。
func describeMatch(summary engine.ScenarioSummary) string {
	parts := make([]string, 0, 5)
	if len(summary.Triggers) > 0 {
		parts = append(parts, "触发词 "+strings.Join(summary.Triggers, "、"))
	}
	if summary.Regex != "" {
		parts = append(parts, "正则 "+summary.Regex)
	}
	if len(summary.Models) > 0 {
		parts = append(parts, "模型 "+strings.Join(summary.Models, "、"))
	}
	if len(summary.Protocols) > 0 {
		parts = append(parts, "协议 "+strings.Join(summary.Protocols, "、"))
	}
	if summary.Fallback {
		parts = append(parts, "兜底")
	}
	if len(parts) == 0 {
		return "全部请求"
	}
	return strings.Join(parts, "；")
}

// orDash 把空文本渲染为占位符，避免表格出现空列。
func orDash(text string) string {
	if strings.TrimSpace(text) == "" {
		return "-"
	}
	return text
}

// tableCellSanitizer 把可能破坏表格行列的空白字符替换为普通空格。
var tableCellSanitizer = strings.NewReplacer("\t", " ", "\r", " ", "\n", " ")

// writeTable 使用 tabwriter 输出一张对齐的文本表格。
func writeTable(output io.Writer, header []string, rows [][]string) {
	writer := tabwriter.NewWriter(output, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(writer, strings.Join(header, "\t"))
	for _, row := range rows {
		cells := make([]string, len(row))
		for index, cell := range row {
			cells[index] = tableCellSanitizer.Replace(cell)
		}
		_, _ = fmt.Fprintln(writer, strings.Join(cells, "\t"))
	}
	_ = writer.Flush()
}

// validatePayload 是 validate 成功时的结果负载。
type validatePayload struct {
	OK        bool `json:"ok"`
	Models    int  `json:"models"`
	Scenarios int  `json:"scenarios"`
}

// runValidate 静态校验内置剧本库或加载合并后的完整自定义配置。
func runValidate(args []string, stdout io.Writer, stderr io.Writer) int {
	options := loadOptions{}
	jsonOutput := false
	flags := flag.NewFlagSet("validate", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	options.register(flags)
	flags.BoolVar(&jsonOutput, "json", false, "输出稳定结构化 JSON")
	err := parseCommandFlags(flags, args)
	if errors.Is(err, flag.ErrHelp) {
		printValidateUsage(stdout)
		return exitCodeSuccess
	}
	if err != nil {
		return reportArgumentError(stderr, printValidateUsage, err)
	}
	if err := options.validateSources(); err != nil {
		return reportArgumentError(stderr, printValidateUsage, err)
	}
	eng, err := options.loadEngine()
	if err != nil {
		return reportFailure(jsonOutput, stdout, stderr, "场景校验失败", err)
	}
	payload := validatePayload{OK: true, Models: len(eng.Models("")), Scenarios: len(eng.Scenarios())}
	if jsonOutput {
		if err := writeJSONLine(stdout, payload); err != nil {
			_, _ = fmt.Fprintln(stderr, err.Error())
			return exitCodeFailure
		}
		return exitCodeSuccess
	}
	_, _ = fmt.Fprintf(stdout, "场景校验通过：模型 %d 个，场景 %d 条。\n", payload.Models, payload.Scenarios)
	return exitCodeSuccess
}

// runInitExample 输出或写出可直接加载的自定义场景模板。
func runInitExample(args []string, stdout io.Writer, stderr io.Writer) int {
	var outPath string
	var force bool
	flags := flag.NewFlagSet("init-example", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&outPath, "out", "", "写出目标文件；省略时输出到 stdout")
	flags.BoolVar(&force, "force", false, "目标文件已存在时允许覆盖")
	err := parseCommandFlags(flags, args)
	if errors.Is(err, flag.ErrHelp) {
		printInitExampleUsage(stdout)
		return exitCodeSuccess
	}
	if err != nil {
		return reportArgumentError(stderr, printInitExampleUsage, err)
	}
	data := scenarios.ExampleScenarioFileJSON()
	outPath = strings.TrimSpace(outPath)
	if outPath == "" {
		if _, err := stdout.Write(data); err != nil {
			_, _ = fmt.Fprintln(stderr, "输出示例场景失败："+err.Error())
			return exitCodeFailure
		}
		return exitCodeSuccess
	}
	if err := writeExampleFile(outPath, data, force); err != nil {
		_, _ = fmt.Fprintln(stderr, "生成示例场景文件失败："+err.Error())
		return exitCodeFailure
	}
	_, _ = fmt.Fprintf(stdout, "已写出示例场景文件：%s\n可通过 --scenarios %s 加载。\n", outPath, outPath)
	return exitCodeSuccess
}

// writeExampleFile 写出示例文件：目标已存在且未显式 --force 时拒绝覆盖。
func writeExampleFile(path string, data []byte, force bool) error {
	info, statErr := os.Stat(path)
	switch {
	case statErr == nil:
		if info.IsDir() {
			return fmt.Errorf("目标路径 %s 是目录，不能写入文件", path)
		}
		if !force {
			return fmt.Errorf("目标文件 %s 已存在；如需覆盖请追加 --force", path)
		}
	case !errors.Is(statErr, os.ErrNotExist):
		return fmt.Errorf("检查目标文件 %s 失败：%w", path, statErr)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建目录 %s 失败：%w", dir, err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("写入文件 %s 失败：%w", path, err)
	}
	return nil
}

// errorPayload 是失败场景下的统一 JSON 负载。
type errorPayload struct {
	OK    bool   `json:"ok"`
	Error string `json:"error"`
}

// reportFailure 输出失败信息并返回统一的失败退出码：JSON 模式写 stdout，否则写 stderr。
func reportFailure(jsonOutput bool, stdout io.Writer, stderr io.Writer, action string, failure error) int {
	if jsonOutput {
		if err := writeJSONLine(stdout, errorPayload{OK: false, Error: failure.Error()}); err != nil {
			_, _ = fmt.Fprintln(stderr, err.Error())
		}
		return exitCodeFailure
	}
	_, _ = fmt.Fprintln(stderr, action+"："+failure.Error())
	return exitCodeFailure
}

// reportArgumentError 输出参数错误与子命令用法，返回统一的参数错误退出码。
func reportArgumentError(stderr io.Writer, usage func(io.Writer), err error) int {
	_, _ = fmt.Fprintln(stderr, "参数错误："+err.Error())
	usage(stderr)
	return exitCodeUsage
}

// parseCommandFlags 解析参数并拒绝位置参数；-h/--help 以 flag.ErrHelp 原样返回。
func parseCommandFlags(flags *flag.FlagSet, args []string) error {
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("不接受位置参数")
	}
	return nil
}

// writeJSONLine 输出一行紧凑 JSON；不做 HTML 转义以保持 URL 原样可读。
func writeJSONLine(output io.Writer, value any) error {
	encoder := json.NewEncoder(output)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return fmt.Errorf("输出 JSON 失败：%w", err)
	}
	return nil
}

// printUsage 输出顶层简明用法。
func printUsage(output io.Writer) {
	_, _ = fmt.Fprintln(output, `eucli-mock-llm：双协议剧本化仿真模型上游

用法：
  eucli-mock-llm <子命令> [参数]

子命令：
  serve         启动本地双协议仿真上游服务（OpenAI 兼容 + Anthropic Messages）
  list          列出当前生效的全部模型与场景剧本
  validate      静态校验自定义场景 JSON 文件/目录
  init-example  输出可运行的外挂自定义场景模板

示例：
  eucli-mock-llm serve --addr 127.0.0.1:18080
  eucli-mock-llm serve --scenarios ./custom.json --json
  eucli-mock-llm list --json
  eucli-mock-llm validate --scenarios ./custom.json
  eucli-mock-llm init-example --out ./custom.json

使用 "eucli-mock-llm <子命令> -h" 查看该子命令的完整参数。`)
}

// printServeUsage 输出 serve 子命令用法。
func printServeUsage(output io.Writer) {
	_, _ = fmt.Fprintln(output, `用法：
  eucli-mock-llm serve [参数]

参数：
  --addr <host:port>      监听地址（默认 127.0.0.1:18080；支持 127.0.0.1:0 自动分配空闲端口）
  --scenarios <path>      外挂自定义场景 JSON 文件路径，可重复传入
  --scenarios-dir <dir>   外挂自定义场景目录（按词典序加载全部 .json）
  --no-builtin            不加载内置模型与 18 套场景（必须配合自定义场景）
  --api-key <key>         通用鉴权 Key
  --openai-key <key>      OpenAI 协议专用鉴权 Key（未配置时回退到通用 Key）
  --anthropic-key <key>   Anthropic 协议专用鉴权 Key（未配置时回退到通用 Key）
  --json                  就绪后向 stdout 输出一行结构化 JSON

运行中可发送 POST /_mock/reload 重新读取 --scenarios 与 --scenarios-dir。`)
}

// printListUsage 输出 list 子命令用法。
func printListUsage(output io.Writer) {
	_, _ = fmt.Fprintln(output, `用法：
  eucli-mock-llm list [参数]

参数：
  --scenarios <path>      外挂自定义场景 JSON 文件路径，可重复传入
  --scenarios-dir <dir>   外挂自定义场景目录（按词典序加载全部 .json）
  --no-builtin            不加载内置模型与 18 套场景（必须配合自定义场景）
  --json                  输出稳定结构化 JSON（models 与 scenarios）`)
}

// printValidateUsage 输出 validate 子命令用法。
func printValidateUsage(output io.Writer) {
	_, _ = fmt.Fprintln(output, `用法：
  eucli-mock-llm validate [参数]

参数：
  --scenarios <path>      外挂自定义场景 JSON 文件路径，可重复传入
  --scenarios-dir <dir>   外挂自定义场景目录（按词典序加载全部 .json）
  --no-builtin            不加载内置模型与 18 套场景（必须配合自定义场景）
  --json                  输出稳定结构化 JSON

未传自定义场景参数时校验内置剧本库；否则校验加载合并后的完整配置。`)
}

// printInitExampleUsage 输出 init-example 子命令用法。
func printInitExampleUsage(output io.Writer) {
	_, _ = fmt.Fprintln(output, `用法：
  eucli-mock-llm init-example [参数]

参数：
  --out <file>  写出目标文件；省略时输出到 stdout
  --force       目标文件已存在时允许覆盖`)
}
