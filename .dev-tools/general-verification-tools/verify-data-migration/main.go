// Command verify-data-migration 通过仓内自隔离会话拉起真实业务端，验证数据迁移全部场景。
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"devtools/common/localinst"
	"devtools/general-verification-tools/verify-data-migration/migrationverify"
)

const supportedMode = "default"

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("verify-data-migration", flag.ContinueOnError)
	rootValue := flags.String("root", ".", "仓库根目录")
	modeValue := flags.String("mode", supportedMode, "验证模式")
	if err := flags.Parse(args); err != nil {
		return err
	}
	mode := strings.TrimSpace(*modeValue)
	if mode == "" {
		mode = supportedMode
	}
	if mode != supportedMode {
		return fmt.Errorf("数据迁移验证模式只接受 %s", supportedMode)
	}
	repoRoot, err := localinst.FindRepoRoot(*rootValue)
	if err != nil {
		return err
	}
	return migrationverify.Run(ctx, repoRoot)
}
