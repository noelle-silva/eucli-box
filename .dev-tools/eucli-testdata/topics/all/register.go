// Package all 集中注册 eucli-testdata 的全部标准主题原子，
// 供 eucli-testdata CLI 与 dev-preview 等工具共享单一权威注册入口，避免新增主题后各调用方漂移。
package all

import (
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
