# AGENTS.md

本文件是 AI 代理与协作者的入口约定。

## 提交前

- 运行 `go test ./...` 与 `GOOS=windows go vet ./...`（Windows 专用代码在其它系统上只做静态检查）。
- 提交信息格式见 [docs/RELEASING.md](docs/RELEASING.md)。

## 约定

- 不提交运行时文件：`MacActionConfig.json`、`MacActionConfig.local.json`、`dist/`、`Log/`、`*.exe`、`*.log`（均已在 `.gitignore` 中）。仓库里跟踪的示例配置是 `MacActionConfig.example.json`，只放 `AA:BB:CC:DD:EE:xx` 这类占位值。
- 日志里不要输出动作命令的内容，统一使用 `runner.Summary` / `app.RuleLogText` 的脱敏摘要；安全边界见 [SECURITY.md](SECURITY.md)。
- 新增依赖或升级版本时同步更新 `THIRD_PARTY_NOTICES.md`。
