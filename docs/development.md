> 归属：[文档总索引](README.md)

# 开发、构建与测试

本仓库通过 `go.work` 组合主仓（`.`）与开发工具模块（`./.dev-tools`）。应用自述清单以 `fw-app.json` 为准，登记动作以 `eucli-run.json` 为准。

多实例启动配置见 [launch/README.md](../launch/README.md)，AI 工具本地构建铺货见 [tools/README.md](../tools/README.md)，仓内工具全览见 [.dev-tools/README.md](../.dev-tools/README.md)。

## 双模块编译与测试

`.dev-tools` 依赖主仓 `pkg/*` 导出事实；改动导出包时必须同时验证两个模块：

```powershell
# 主业务端内核
go build ./...
go test ./pkg/... ./src/... ./cmd/...

# 开发工具模块
go -C .dev-tools build ./...
go -C .dev-tools test ./...
```

## 常用开发与打包入口

```powershell
# 启动开发盒子（编译并按 launch/launch.local.json 启动普通模式服务）
.dev-tools\dev-box\run-dev-box.cmd

# 校验版本号一致性
go -C .dev-tools run ./eucli-version -root .. -target eucli-box

# 制作 eucli-box 本体发布成品
go -C .dev-tools run ./eucli-release build -root .. -target eucli-box
```

<!-- edm-dep: go.work @ ca1004519327 -->
<!-- edm-dep: fw-app.json @ 6228316dbe9c -->
<!-- edm-dep: eucli-run.json @ 69fba4226ff7 -->
