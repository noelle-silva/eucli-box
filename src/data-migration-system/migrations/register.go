// Package migrations 是 eucli-box 本体正式数据迁移步骤的唯一登记处。
//
// 架构约定（写给未来的维护者与 AI）：
//   - 迁移引擎位于父包 src/data-migration-system，只管通用调度、备份与崩溃回滚，
//     不自带任何业务迁移步骤，保持测试替身与验证程序彻底隔离；
//   - 每一级正式数据版本升级（例如 1.0.0 -> 1.1.0）各自独立成文件，严格声明
//     ID / FromVersion / ToVersion / Scope / Precheck / Apply / Verify；
//   - 历史步骤永久保留、只增不改；业务层与存储层只认当前最新数据版本，绝不混入旧版兜底补丁；
//   - Box 只迁移 Box 自身拥有的数据，绝不触碰 AI 工具与系统插件各自自治的私有数据与版本记录。
package migrations

import (
	"sync"

	datamigration "eucli-box/src/data-migration-system"
)

// TargetDataVersion 是当前生产迁移链的终点版本，须与 internal/boxrelease/release.json 的 dataVersion 一致。
const TargetDataVersion = "1.4.0"

var (
	registerOnce sync.Once
	registerErr  error
)

// Steps 按数据版本升序返回 eucli-box 本体全部正式迁移步骤。
// 新增数据版本时，在末尾追加下一级步骤，并同步提升 TargetDataVersion 与 release.json 的 dataVersion。
func Steps() []datamigration.Step {
	return []datamigration.Step{
		stepV100ToV110(),
		stepV110ToV120(),
		stepV120ToV130(),
		stepV130ToV140(),
	}
}

// RegisterAll 把全部正式迁移步骤幂等地登记到数据迁移引擎中。
// 由 cmd/eucli-box 启动入口在 datamigration.Prepare 之前显式调用。
func RegisterAll() error {
	registerOnce.Do(func() {
		for _, step := range Steps() {
			if err := datamigration.Register(step); err != nil {
				registerErr = err
				return
			}
		}
	})
	return registerErr
}
