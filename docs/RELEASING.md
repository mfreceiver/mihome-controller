# 发版流程

## 提交信息

格式固定为 `<type>(<scope>): <subject>`。

- `type` 必填，只允许：`feat`（新功能）、`fix`（产生 diff 并直接修复问题）、`to`（只产生 diff、暂不自动修复，最终修复用 `fix`）、`docs`（文档）、`style`（不影响代码运行的格式变动）、`refactor`（非新增功能、非修 bug 的代码重构）、`perf`（性能/体验优化）、`test`（增加测试）、`chore`（构建过程或辅助工具变动）、`revert`（回滚到上一版本）、`merge`（代码合并）、`sync`（同步主线或分支的 Bug）。
- `scope` 可选，说明影响范围；影响不止一个范围时用 `*`。
- `subject` 必填，简短描述不超过 50 个字符，使用中文。

## 发布产物

`./build.sh` 把 Windows 版本构建到 `dist/windows/amd64/`，共三个文件：`mihome-controller.exe`、示例配置 `MacActionConfig.example.json`、`README.md`。发布到 GitHub Release 时附上这三个文件即可。

- `dist/` 不提交入库（已在 `.gitignore` 中）。
- 不要上传本机的 `MacActionConfig.json`、`MacActionConfig.local.json` 或日志文件：里面可能有真实的 MAC、动作命令和局域网 IP。
- 升级依赖版本后同步更新 `THIRD_PARTY_NOTICES.md`。
