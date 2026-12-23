package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"devtools/common/toolruntime"
)

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("pack-box", flag.ContinueOnError)
	rootValue := flags.String("root", ".", "repository root")
	workRoot := flags.String("work-root", "", "build workspace root")
	outputRoot := flags.String("output-root", "", "artifact output root")
	resultFile := flags.String("result-file", "", "write result JSON")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("pack-box 不接受位置参数：%v", flags.Args())
	}
	root, err := toolruntime.ValidateRepositoryRoot(*rootValue)
	if err != nil {
		return err
	}
	if err := toolruntime.ValidateWorkLocation(root, *workRoot, *outputRoot); err != nil {
		return err
	}
	runtimeRoot, err := toolruntime.EnsureRoot(root, "pack-box")
	if err != nil {
		return err
	}
	resolvedWorkRoot := strings.TrimSpace(*workRoot)
	if resolvedWorkRoot == "" {
		resolvedWorkRoot, err = toolruntime.PrepareRunDir(runtimeRoot, "work", "pack")
		if err != nil {
			return err
		}
	}
	resolvedOutputRoot := filepath.Join(runtimeRoot, "output")
	if strings.TrimSpace(*outputRoot) != "" {
		resolvedOutputRoot = strings.TrimSpace(*outputRoot)
	}
	result, err := PackBox(ctx, PackBoxOptions{
		Root:       root,
		WorkRoot:   resolvedWorkRoot,
		OutputRoot: resolvedOutputRoot,
	})
	if err != nil {
		return err
	}
	if err := toolruntime.WriteScorecard(runtimeRoot, "pack", result); err != nil {
		return err
	}
	if path := strings.TrimSpace(*resultFile); path != "" {
		if err := writeJSONFile(path, result); err != nil {
			return err
		}
	}
	return printJSON(result)
}

func writeJSONFile(path string, value any) error {
	payload, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	temporary := path + ".temporary"
	if err := os.WriteFile(temporary, payload, 0o644); err != nil {
		return err
	}
	if err := os.Rename(temporary, path); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	return nil
}

func printJSON(value any) error {
	payload, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(payload))
	return nil
}
