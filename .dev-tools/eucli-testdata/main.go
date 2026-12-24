// eucli-testdata 是 eucli-box 的测试数据生成器：
// 以确定性方式铺设最小可启动基底，并按主题扩展生成受控测试数据。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"devtools/eucli-testdata/engine"
	_ "devtools/eucli-testdata/topics/base"
	_ "devtools/eucli-testdata/topics/bulksessions"
	_ "devtools/eucli-testdata/topics/catalog"
	_ "devtools/eucli-testdata/topics/custominject"
	_ "devtools/eucli-testdata/topics/legacymigration"
	_ "devtools/eucli-testdata/topics/prompts"
	_ "devtools/eucli-testdata/topics/providerplugins"
	_ "devtools/eucli-testdata/topics/richrender"
	_ "devtools/eucli-testdata/topics/unrelatedblobs"
)

const defaultSeed = 20261211

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout io.Writer, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return 2
	}
	switch args[0] {
	case "generate":
		return runGenerate(args[1:], stdout, stderr)
	case "list":
		return runList(args[1:], stdout, stderr)
	case "clean":
		return runClean(args[1:], stdout, stderr)
	case "help", "-h", "--help":
		printUsage(stdout)
		return 0
	default:
		_, _ = fmt.Fprintf(stderr, "未知子命令：%s\n\n", args[0])
		printUsage(stderr)
		return 2
	}
}

type generateOptions struct {
	outDir     string
	repoRoot   string
	preset     string
	topics     string
	seed       int64
	scale      int
	reset      bool
	appendMode bool
	customFile string
	customJSON string
	jsonOutput bool
}

func runGenerate(args []string, stdout io.Writer, stderr io.Writer) int {
	options, err := parseGenerateOptions(args)
	if errors.Is(err, flag.ErrHelp) {
		printGenerateUsage(stdout)
		return 0
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "参数错误："+err.Error())
		printGenerateUsage(stderr)
		return 2
	}
	if err := validateGenerateOptions(options); err != nil {
		_, _ = fmt.Fprintln(stderr, "参数错误："+err.Error())
		printGenerateUsage(stderr)
		return 2
	}
	request := engine.GenerateRequest{
		OutDir:     options.outDir,
		RepoRoot:   options.repoRoot,
		Seed:       options.seed,
		Preset:     options.preset,
		Topics:     splitTopics(options.topics),
		Mode:       writeModeOf(options),
		Scale:      options.scale,
		CustomFile: options.customFile,
		CustomJSON: options.customJSON,
	}
	result, err := engine.Generate(context.Background(), request)
	if err != nil {
		return reportFailure(options.jsonOutput, stdout, stderr, "生成失败", err)
	}
	if options.jsonOutput {
		if err := writeJSON(stdout, result); err != nil {
			_, _ = fmt.Fprintln(stderr, err.Error())
			return 1
		}
		return 0
	}
	printGenerateResult(stdout, result)
	return 0
}

func parseGenerateOptions(args []string) (generateOptions, error) {
	var options generateOptions
	flags := flag.NewFlagSet("generate", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&options.outDir, "out", "", "输出目录（必填）")
	flags.StringVar(&options.repoRoot, "root", "", "eucli-box 仓库根（默认向上自动定位）")
	flags.StringVar(&options.preset, "preset", "", "预设名称（未指定主题时默认 minimal）")
	flags.StringVar(&options.topics, "topics", "", "逗号分隔的主题名，可与预设叠加去重")
	flags.Int64Var(&options.seed, "seed", defaultSeed, "确定性随机种子")
	flags.IntVar(&options.scale, "scale", 1, "规模参数（供压测主题消费）")
	flags.BoolVar(&options.reset, "reset", false, "清空生成器目录后重建")
	flags.BoolVar(&options.appendMode, "append", false, "在既有批次清单上增量追加")
	flags.StringVar(&options.customFile, "custom-file", "", "定向注入 JSON 文件路径（预留给 custom 主题）")
	flags.StringVar(&options.customJSON, "custom-json", "", "定向注入内联 JSON（预留给 custom 主题）")
	flags.BoolVar(&options.jsonOutput, "json", false, "输出稳定结构化 JSON")
	if err := flags.Parse(args); err != nil {
		return generateOptions{}, err
	}
	if flags.NArg() != 0 {
		return generateOptions{}, errors.New("不接受位置参数")
	}
	return options, nil
}

func validateGenerateOptions(options generateOptions) error {
	if strings.TrimSpace(options.outDir) == "" {
		return errors.New("必须通过 --out 指定输出目录")
	}
	if options.reset && options.appendMode {
		return errors.New("--reset 与 --append 不能同时指定")
	}
	if options.scale <= 0 {
		return errors.New("--scale 必须为正整数")
	}
	if strings.TrimSpace(options.customFile) != "" && strings.TrimSpace(options.customJSON) != "" {
		return errors.New("--custom-file 与 --custom-json 不能同时指定")
	}
	return nil
}

func writeModeOf(options generateOptions) engine.WriteMode {
	if options.reset {
		return engine.WriteModeReset
	}
	if options.appendMode {
		return engine.WriteModeAppend
	}
	return engine.WriteModeFresh
}

func splitTopics(raw string) []string {
	parts := strings.Split(raw, ",")
	topics := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			topics = append(topics, part)
		}
	}
	return topics
}

func runList(args []string, stdout io.Writer, stderr io.Writer) int {
	jsonOutput := false
	flags := flag.NewFlagSet("list", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.BoolVar(&jsonOutput, "json", false, "输出稳定结构化 JSON")
	err := flags.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		printListUsage(stdout)
		return 0
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "参数错误："+err.Error())
		printListUsage(stderr)
		return 2
	}
	if flags.NArg() != 0 {
		_, _ = fmt.Fprintln(stderr, "参数错误：不接受位置参数")
		printListUsage(stderr)
		return 2
	}
	topics := engine.DefaultRegistry.ListTopics()
	presets := engine.DefaultRegistry.ListPresets()
	if jsonOutput {
		if err := writeJSON(stdout, buildCatalog(presets, topics)); err != nil {
			_, _ = fmt.Fprintln(stderr, err.Error())
			return 1
		}
		return 0
	}
	printCatalog(stdout, presets, topics)
	return 0
}

type topicListItem struct {
	Name          string `json:"name"`
	Category      string `json:"category"`
	Description   string `json:"description"`
	StandaloneRaw bool   `json:"standaloneRaw"`
}

type presetListItem struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Topics      []string `json:"topics"`
}

type catalogResult struct {
	OK      bool             `json:"ok"`
	Presets []presetListItem `json:"presets"`
	Topics  []topicListItem  `json:"topics"`
}

func buildCatalog(presets []engine.Preset, topics []engine.Topic) catalogResult {
	presetItems := make([]presetListItem, 0, len(presets))
	for _, preset := range presets {
		presetItems = append(presetItems, presetListItem{
			Name:        preset.Name,
			Description: preset.Description,
			Topics:      append([]string{}, preset.Topics...),
		})
	}
	topicItems := make([]topicListItem, 0, len(topics))
	for _, topic := range topics {
		topicItems = append(topicItems, topicListItem{
			Name:          topic.Name(),
			Category:      string(topic.Category()),
			Description:   topic.Description(),
			StandaloneRaw: topic.StandaloneRaw(),
		})
	}
	return catalogResult{OK: true, Presets: presetItems, Topics: topicItems}
}

type cleanOptions struct {
	outDir     string
	repoRoot   string
	jsonOutput bool
}

func runClean(args []string, stdout io.Writer, stderr io.Writer) int {
	options, err := parseCleanOptions(args)
	if errors.Is(err, flag.ErrHelp) {
		printCleanUsage(stdout)
		return 0
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "参数错误："+err.Error())
		printCleanUsage(stderr)
		return 2
	}
	if strings.TrimSpace(options.outDir) == "" {
		_, _ = fmt.Fprintln(stderr, "参数错误：必须通过 --out 指定输出目录")
		printCleanUsage(stderr)
		return 2
	}
	result, err := engine.Clean(engine.CleanRequest{OutDir: options.outDir, RepoRoot: options.repoRoot})
	if err != nil {
		return reportFailure(options.jsonOutput, stdout, stderr, "清理失败", err)
	}
	if options.jsonOutput {
		if err := writeJSON(stdout, result); err != nil {
			_, _ = fmt.Fprintln(stderr, err.Error())
			return 1
		}
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "已清理测试数据目录：%s\n", result.OutDir)
	return 0
}

func parseCleanOptions(args []string) (cleanOptions, error) {
	var options cleanOptions
	flags := flag.NewFlagSet("clean", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&options.outDir, "out", "", "要清理的生成器输出目录（必填）")
	flags.StringVar(&options.repoRoot, "root", "", "eucli-box 仓库根（默认向上自动定位）")
	flags.BoolVar(&options.jsonOutput, "json", false, "输出稳定结构化 JSON")
	if err := flags.Parse(args); err != nil {
		return cleanOptions{}, err
	}
	if flags.NArg() != 0 {
		return cleanOptions{}, errors.New("不接受位置参数")
	}
	return options, nil
}

type errorResult struct {
	OK    bool   `json:"ok"`
	Error string `json:"error"`
}

func reportFailure(jsonOutput bool, stdout io.Writer, stderr io.Writer, action string, failure error) int {
	if jsonOutput {
		if err := writeJSON(stdout, errorResult{OK: false, Error: failure.Error()}); err != nil {
			_, _ = fmt.Fprintln(stderr, err.Error())
		}
		return 1
	}
	_, _ = fmt.Fprintln(stderr, action+"："+failure.Error())
	return 1
}

func writeJSON(output io.Writer, value any) error {
	encoder := json.NewEncoder(output)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return fmt.Errorf("输出 JSON 失败：%w", err)
	}
	return nil
}

func printGenerateResult(output io.Writer, result engine.GenerateResult) {
	_, _ = fmt.Fprintln(output, "测试数据生成完成。")
	_, _ = fmt.Fprintf(output, "输出目录：%s\n", result.OutDir)
	_, _ = fmt.Fprintf(output, "数据版本：%s\n", result.DataVersion)
	_, _ = fmt.Fprintf(output, "批次：%s（第 %d 批）\n", result.BatchPrefix, result.BatchIndex)
	_, _ = fmt.Fprintf(output, "随机种子：%d\n", result.Seed)
	_, _ = fmt.Fprintf(output, "预设：%s\n", result.Preset)
	_, _ = fmt.Fprintf(output, "主题：%s\n", strings.Join(result.Topics, "、"))
	if result.AccessKey != "" {
		_, _ = fmt.Fprintf(output, "访问 Key：%s\n", result.AccessKey)
	}
	_, _ = fmt.Fprintln(output, "基底实体：")
	_, _ = fmt.Fprintf(output, "  providerId：%s\n", result.BaseEntities.ProviderID)
	_, _ = fmt.Fprintf(output, "  modelId：%s\n", result.BaseEntities.ModelID)
	_, _ = fmt.Fprintf(output, "  modelGroupId：%s\n", result.BaseEntities.ModelGroupID)
	_, _ = fmt.Fprintf(output, "  roleId：%s\n", result.BaseEntities.RoleID)
	_, _ = fmt.Fprintf(output, "  accessKeyId：%s\n", result.BaseEntities.AccessKeyID)
	_, _ = fmt.Fprintln(output, "主题报告：")
	for _, report := range result.Reports {
		_, _ = fmt.Fprintf(output, "  %s：%s\n", report.Topic, report.Summary)
	}
}

func printCatalog(output io.Writer, presets []engine.Preset, topics []engine.Topic) {
	_, _ = fmt.Fprintln(output, "可用预设：")
	for _, preset := range presets {
		_, _ = fmt.Fprintf(output, "  %s：%s\n", preset.Name, preset.Description)
	}
	_, _ = fmt.Fprintln(output, "可用主题：")
	for _, topic := range topics {
		_, _ = fmt.Fprintf(output, "  %s [%s]：%s\n", topic.Name(), topic.Category(), topic.Description())
	}
}

func printUsage(output io.Writer) {
	_, _ = fmt.Fprintln(output, `eucli-testdata：eucli-box 测试数据生成器

用法：
  eucli-testdata <子命令> [参数]

子命令：
  generate   生成测试数据（自动先铺必备基底 base）
  list       列出全部已注册的预设与主题
  clean      安全清理生成器产出的目录

示例：
  eucli-testdata generate --out <输出目录> --json
  eucli-testdata generate --out <输出目录> --append --json
  eucli-testdata list --json
  eucli-testdata clean --out <输出目录> --json

使用 "eucli-testdata <子命令> -h" 查看该子命令的完整参数。`)
}

func printGenerateUsage(output io.Writer) {
	_, _ = fmt.Fprintln(output, `用法：
  eucli-testdata generate --out <dir> [参数]

参数：
  --out <dir>           输出目录（必填，不能指向仓库、主目录或当前工作目录）
  --root <repoRoot>     eucli-box 仓库根（默认向上自动定位含 internal/boxrelease/release.json 的目录）
  --preset <name>       预设名称（未指定主题时默认 minimal）
  --topics <a,b,c>      逗号分隔的主题名，可与 --preset 叠加去重
  --seed <int64>        确定性随机种子（默认 20261211）
  --scale <int>         规模参数（默认 1，供压测主题消费）
  --reset               清空生成器目录后重建（非生成器目录拒绝清空）
  --append              在既有批次清单上增量追加（base 幂等复用）
  --custom-file <path>  定向注入 JSON 文件（预留给 custom 主题）
  --custom-json <json>  定向注入内联 JSON（预留给 custom 主题）
  --json                输出稳定结构化 JSON`)
}

func printListUsage(output io.Writer) {
	_, _ = fmt.Fprintln(output, `用法：
  eucli-testdata list [--json]

参数：
  --json  输出稳定结构化 JSON（含名称、类别、简介）`)
}

func printCleanUsage(output io.Writer) {
	_, _ = fmt.Fprintln(output, `用法：
  eucli-testdata clean --out <dir> [--root <repoRoot>] [--json]

参数：
  --out <dir>        要清理的生成器输出目录（必填，需含合法 .testdata-manifest.json）
  --root <repoRoot>  eucli-box 仓库根（默认向上自动定位）
  --json             输出稳定结构化 JSON`)
}
