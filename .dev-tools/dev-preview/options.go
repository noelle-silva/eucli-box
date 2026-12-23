package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"eucli-box/pkg/launchconfig"
)

const (
	minExplicitPort = 1024
	maxExplicitPort = 65535
)

// Options 保存解析并校验后的 dev-preview 运行参数。
type Options struct {
	Root           string
	Preset         string
	Instance       string
	DataDir        string
	KeepData       bool
	Port           int
	NoBuild        bool
	Exe            string
	ReadyFile      string
	StopOnStdinEOF bool
}

// ParseOptions 解析并校验命令行参数；支持单横杠与双横杠标志。
func ParseOptions(args []string) (Options, error) {
	opts := Options{
		Root:   ".",
		Preset: DefaultPreset,
	}

	flags := flag.NewFlagSet("dev-preview", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&opts.Root, "root", ".", "eucli-box 仓库根目录")
	flags.StringVar(&opts.Preset, "preset", DefaultPreset, "测试数据预设（none 表示空库）")
	flags.StringVar(&opts.Instance, "instance", "", "显式实例标识（留空自动生成）")
	flags.StringVar(&opts.DataDir, "data-dir", "", "显式隔离根目录（留空自动创建临时目录）")
	flags.BoolVar(&opts.KeepData, "keep-data", false, "退出时保留自动创建的临时预览目录")
	flags.IntVar(&opts.Port, "port", 0, "监听端口（0 表示自动分配空闲端口，或 1024-65535）")
	flags.BoolVar(&opts.NoBuild, "no-build", false, "跳过构建，使用 --exe 指定的已编译二进制")
	flags.StringVar(&opts.Exe, "exe", "", "已编译的 eucli-box 可执行文件路径")
	flags.StringVar(&opts.ReadyFile, "ready-file", "", "原子写入就绪状态 JSON 的文件路径")
	flags.BoolVar(&opts.StopOnStdinEOF, "stop-on-stdin-eof", false, "监听 stdin 的 EOF 或 stop 行触发优雅停机")

	if err := flags.Parse(args); err != nil {
		return Options{}, err
	}
	if flags.NArg() != 0 {
		return Options{}, fmt.Errorf("不接受位置参数：%v", flags.Args())
	}
	if err := validateOptions(&opts); err != nil {
		return Options{}, err
	}
	return opts, nil
}

func validateOptions(opts *Options) error {
	opts.Root = strings.TrimSpace(opts.Root)
	if opts.Root == "" {
		opts.Root = "."
	}
	opts.Preset = strings.TrimSpace(opts.Preset)
	if err := validatePreset(opts.Preset); err != nil {
		return err
	}
	if opts.Port != 0 && (opts.Port < minExplicitPort || opts.Port > maxExplicitPort) {
		return fmt.Errorf("--port %d 无效：必须为 0 或 %d-%d 之间的整数", opts.Port, minExplicitPort, maxExplicitPort)
	}
	opts.Instance = strings.TrimSpace(opts.Instance)
	if opts.Instance != "" {
		validated, err := launchconfig.ValidateInstance(opts.Instance)
		if err != nil {
			return fmt.Errorf("--instance 无效：%w", err)
		}
		opts.Instance = validated
	}
	if err := validateBinaryOptions(opts); err != nil {
		return err
	}
	if err := normalizePathOption(&opts.DataDir, "--data-dir"); err != nil {
		return err
	}
	if err := normalizePathOption(&opts.ReadyFile, "--ready-file"); err != nil {
		return err
	}
	return nil
}

func validatePreset(preset string) error {
	if preset == "" {
		return errors.New("--preset 不能为空")
	}
	if slices.Contains(supportedPresets, preset) {
		return nil
	}
	return fmt.Errorf("未知预设 %q；可选预设：%s", preset, strings.Join(supportedPresets, ", "))
}

func validateBinaryOptions(opts *Options) error {
	opts.Exe = strings.TrimSpace(opts.Exe)
	if opts.NoBuild && opts.Exe == "" {
		return errors.New("指定 --no-build 时必须通过 --exe 提供已编译的 eucli-box 可执行文件路径")
	}
	if opts.Exe == "" {
		return nil
	}
	absExe, err := filepath.Abs(opts.Exe)
	if err != nil {
		return fmt.Errorf("解析 --exe 路径失败：%w", err)
	}
	info, err := os.Stat(absExe)
	if err != nil {
		return fmt.Errorf("--exe 不可访问（%s）：%w", absExe, err)
	}
	if info.IsDir() {
		return fmt.Errorf("--exe 不能指向目录：%s", absExe)
	}
	opts.Exe = absExe
	return nil
}

func normalizePathOption(field *string, flagName string) error {
	trimmed := strings.TrimSpace(*field)
	if trimmed == "" {
		*field = ""
		return nil
	}
	absPath, err := filepath.Abs(trimmed)
	if err != nil {
		return fmt.Errorf("解析 %s 路径失败：%w", flagName, err)
	}
	*field = filepath.Clean(absPath)
	return nil
}

func printUsage(output io.Writer) {
	_, _ = fmt.Fprintln(output, `dev-preview：eucli-box 独立隔离预览启动工具

用法：
  dev-preview [参数]

参数（全部可选，零参数即可启动）：
  --root <dir>             eucli-box 仓库根目录（默认 .）
  --preset <name>          测试数据预设：studio-showcase | dev-rich | stress | none（默认 studio-showcase）
  --instance <id>          显式实例标识（默认自动生成）
  --data-dir <absPath>     显式隔离根目录（默认自动创建临时目录，显式传入时永不自动删除）
  --keep-data              保留自动创建的临时隔离目录
  --port <0|1024-65535>    HTTP 监听端口（默认 0 自动分配空闲回环端口）
  --no-build               跳过编译（需配合 --exe 使用）
  --exe <absPath>          已编译的 eucli-box 可执行文件路径
  --ready-file <absPath>   原子写入就绪状态 JSON 的路径
  --stop-on-stdin-eof      监听 stdin 的 EOF 或 "stop" 行触发优雅停机`)
}
