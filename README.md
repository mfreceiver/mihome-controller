# 米家 WoL 控制器（mihome-controller）

[![Release](https://img.shields.io/github/v/release/mfreceiver/mihome-controller?display_name=tag&sort=semver)](https://github.com/mfreceiver/mihome-controller/releases)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

把米家的「网络唤醒」动作当成 **米家 → 电脑** 的信号通道：Windows 电脑上常驻一个托盘小程序，收到局域网里的 WoL 魔术包后，按包里的 MAC 地址执行预设动作（默认 **锁屏**，也可以是任意 PowerShell 命令）。

典型用法：在米家自动化里加一条「条件满足 → 网络唤醒」，目标 MAC 填 `AA:BB:CC:DD:EE:01`；电脑上的本程序收到这个 MAC 的唤醒包后立即锁屏。

> **非官方项目**：本项目是个人开发的第三方开源工具，与小米 / 米家（Xiaomi、Mijia）及其关联公司没有任何隶属、授权或合作关系。「米家」「小米」等名称与商标归其各自权利人所有，此处仅用于说明本工具适配的设备。
>
> **使用前请先读 [SECURITY.md](SECURITY.md)**：魔术包没有认证——同一局域网内 **任何设备** 都能伪造一个已配置的 MAC 来触发对应动作。请只在受信任的家庭网络中使用，用防火墙限制来源网段，并且不要在动作里配置破坏性命令或明文凭据。

- **下载**：[Releases](https://github.com/mfreceiver/mihome-controller/releases) 里的 `mihome-controller.exe`（免安装，仅支持 Windows）；也可以按下文「从源码构建」自己编译。
- **许可证**：[MIT](LICENSE)；第三方依赖的许可证与版权声明见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。

## 功能

- Windows 托盘程序：有配置界面，最小化 / 点关闭都会隐藏到托盘，右键托盘图标可以 **随系统启动**（写入当前用户的注册表 Run 项，不需要管理员）。
- 配置界面可以修改：监听 UDP 端口、监听的 MAC 及对应动作（锁屏为默认动作，可自定义命令）、去重时间、命令超时、日志保留天数。
- 内置 **嗅探** 页：进入该页即开始列出监听端口上收到的每个数据包（唤醒包、重复包、其它数据）及其来源，带 MAC 的条目可以一键加入规则——用它确认米家到底发了哪个 MAC、发到哪个端口；离开该页自动停止。
- 严格校验魔术包（6×0xFF + 16 组 MAC），同一 MAC 在去重时间（默认 1 s）内只执行一次——米家设备会连发多个唤醒包。
- 本机网卡的 MAC 走 `local` 规则；显式写了 MAC 的规则优先。
- 规则保存即生效（配置文件热加载），也可以直接用文本编辑器改 `MacActionConfig.json`。
- 自定义命令由 PowerShell 隐藏窗口执行（以 `-EncodedCommand` 传入，支持 `param(...)` 与多行脚本）；非 0 退出码、超时都会记为失败，超时后会结束整个进程树。
- 日志按天写在程序同目录的 `Log\` 下，保留 30 天（可改）。日志只记录动作的摘要（如 `锁屏`、`自定义命令（PowerShell，42 字符）`），不记录命令本身。
- 端口被别的程序占用时，状态栏直接显示占用者（程序名和 PID，例如 `powershell.exe (PID 1234)`），并每隔几秒自动重试。
- 单实例：重复启动会提示「已在运行」。

## 快速开始

1. 把 `mihome-controller.exe` 放到一个 **当前用户可写** 的目录（程序会在同目录生成配置与日志），例如 `D:\Programs\mihome-controller\`。
   - 配置文件 `MacActionConfig.json` 是可选的：没有的话首次启动会自动生成默认配置。想事先写好，可以参考仓库里的示例 `MacActionConfig.example.json`，改成自己的规则后以 `MacActionConfig.json` 的名字放到 exe 同目录。
2. 双击 `mihome-controller.exe`。
3. 「动作规则」页：点「新建」，填 MAC（如 `AA:BB:CC:DD:EE:01`），动作选「锁屏」，保存。
4. 首次监听时 Windows 会弹出「允许访问」提示，勾选「专用网络」并点「允许访问」。否则局域网内的广播可能被 Windows 拦截。
5. 需要开机自启：勾选「随系统启动」，或右键托盘图标 → 「随系统启动」。
6. 米家 App → 自动化 → 新建：条件满足时执行 **网络唤醒**，目标设备填同一个 MAC。

> 锁屏只对程序所在的登录会话生效。程序必须运行在 **需要锁屏的那个 Windows 账户** 下（不是以服务 / 其它账户运行）。

## 配置文件

程序同目录的 `MacActionConfig.json`，界面里保存的就是它（与仓库里的示例 `MacActionConfig.example.json` 相同）：

```json
{
  "listenPort": 7,
  "debounceMs": 1000,
  "timeoutSec": 30,
  "logKeepDays": 30,
  "actions": [
    { "mac": "AA:BB:CC:DD:EE:01", "action": "lock" },
    { "mac": "AA:BB:CC:DD:EE:02", "action": "lock" },
    { "mac": "local", "action": "lock" }
  ]
}
```

| 字段 | 说明 |
| --- | --- |
| `listenPort` | 监听的 UDP 端口，1–65535。默认 7；米家设备实际使用的端口不一定，收不到时按「常见问题」用嗅探页确认后修改。 |
| `debounceMs` | 同一 MAC 的去重时间，0 视为 1000，上限 86,400,000（24 小时）。 |
| `timeoutSec` | 单条自定义命令的最长执行时间，1–86,400（24 小时）。 |
| `logKeepDays` | 日志保留天数，0 = 不清理，上限 3650。 |
| `actions[].mac` | MAC 地址，`AA:BB:CC:DD:EE:01`、`aa-bb-cc-dd-ee-01`、`AABBCCDDEE01` 都可以；`local`（或留空）表示本机所有网卡的 MAC。 |
| `actions[].action` | `lock` = 锁屏；其它内容作为 PowerShell 命令执行，例如 `rundll32.exe powrprof.dll,SetSuspendState 0,1,0`（睡眠）或 `Stop-Computer`（关机）。最长 8000 字符，不支持 `using` 语句。 |

- 兼容扁平的旧格式 `{"AABBCCDDEE01": "rundll32.exe user32.dll,LockWorkStation", "LocalMacAction": "..."}`，加载时自动转换，下次保存会写成上面的新格式。旧格式里非法的键会被跳过并记入日志，不影响其它规则。
- 旧格式里的 `LocalMacAction` 对应新格式的 `mac: "local"`。
- 新旧格式不能混用：新格式里出现无法识别的字段、或写成 `"某个MAC": "命令"`，都会报错并沿用上一份配置。
- 文件改坏时程序沿用上一份有效配置并在日志里记录错误，不会覆盖你的文件。

## 托盘与窗口

- 关闭按钮 / 最小化 → 隐藏到托盘；左键托盘图标 → 重新显示。
- 右键托盘图标：打开主窗口、随系统启动（可勾选）、打开日志文件夹、退出。
- 登录时资源管理器可能还没准备好，托盘图标创建失败会自动重试几次；仍失败则改为普通窗口方式运行并提示（关闭窗口即退出），不会静默消失。
- 「嗅探」页是一个临时状态：进入该页就开始列出端口上收到的每个数据包——唤醒包显示 MAC、来源 IP:端口、UDP 端口以及匹配到的动作；同一 MAC 的重复包标注「重复包，忽略」；不是唤醒包的数据显示为「非魔术包 N 字节」。动作的执行结果也记在这里。选中一条带 MAC 的记录，点「把选中的 MAC 加入规则」即可新建规则。离开该页后停止嗅探，但收到的唤醒包和执行记录仍会保留在列表里。
- 随系统启动的命令行是 `mihome-controller.exe -hidden`（启动后不显示窗口，只在托盘出现）。

## 命令行参数

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `-config <路径>` | exe 同目录 `MacActionConfig.json` | 配置文件路径 |
| `-log-dir <目录>` | exe 同目录 `Log` | 日志目录；留空不写日志文件 |
| `-listen <端口>` | 以配置为准 | 强制监听端口（会覆盖配置里的端口，界面里会标注） |
| `-hidden` | 关 | 启动后不显示窗口，只在托盘运行 |
| `-version` | | 打印版本 |

## 常见问题

**收不到广播**

- 米家设备（路由器 / 手机 / 小爱音箱）必须与本电脑在 **同一网段**；访客网络、AP 隔离、不同 VLAN 都收不到。
- 检查 Windows 防火墙是否放行了本程序：首次监听时的「允许访问」提示点了「取消」的话，到「设置 → 网络和 Internet → 防火墙 → 允许应用通过防火墙」里手动勾上 `mihome-controller.exe`。
- 多网卡电脑：确认与米家设备同网段的那块网卡已连接。
- 打开「嗅探」页看有没有记录：有唤醒包但没反应，说明规则里的 MAC 没对上（直接选中那条记录加入规则）；一条记录都没有，就是网络或防火墙问题，或者米家发到了别的端口——把「设置」页的监听端口在 7 和 9 之间换一下再试。
- 状态栏若显示「端口 N 被 xxx.exe (PID n) 占用，正在重试」，说明端口被别的程序占了，程序已经查出了是谁：常见的是你以前用过的 WoL 监听脚本（例如 `MI-Controller.ps1` 这类 PowerShell 脚本）还在运行（在任务管理器里结束它，或取消它的计划任务），或者 Windows 的「简单 TCP/IP 服务」功能（显示为 `svchost.exe` 并附带服务名，可在「启用或关闭 Windows 功能」里关掉）。也可以直接在「设置」页换一个端口。

**收到广播但没锁屏**

- 程序是否运行在当前登录的账户下（不是以管理员身份给其它账户启动的）。
- 「嗅探」页会显示匹配结果和执行错误；`lock` 动作不需要 PowerShell，失败会提示 `LockWorkStation 调用失败`。

**锁屏后偶尔鼠标指针消失**

这是 Windows 的已知小问题，按 `Ctrl+Shift+Esc` 打开任务管理器再按 `Esc` 即可恢复。

**首次双击出现 SmartScreen 提示**

程序没有数字签名。点「更多信息」→「仍要运行」即可。

## 从源码构建

需要 Go 1.23+（本项目在 Go 1.26 上开发），在 Linux / macOS 上交叉编译不需要额外工具链：

```bash
./build.sh
```

产物在 `dist/windows/amd64/`：`mihome-controller.exe`、示例配置 `MacActionConfig.example.json`、`README.md`（`dist/` 已被 `.gitignore` 忽略，不会提交入库）。修改 `cmd/mihome-controller/app.manifest` 或图标后运行 `tools/make-resources.sh` 重新生成资源文件。

### 目录结构

```
cmd/mihome-controller/   主程序入口（Windows 托盘程序）
internal/wol/            魔术包解析、UDP 监听、去重
internal/config/         配置文件读写与热加载
internal/runner/         动作执行（lock 内置 / PowerShell）
internal/daemon/         引擎：收包 → 匹配规则 → 执行 → 事件
internal/app/            界面模型（可测试）+ Windows 托盘界面（walk）
internal/autostart/      随系统启动（HKCU Run 注册表项）
internal/portowner/      查询是哪个进程占用了监听端口
internal/logging/        按天滚动的文件日志
internal/instance/       单实例锁
internal/console/        控制台代码页设置
tools/                   图标与资源生成脚本
```

程序只在 Windows 上运行；`internal/` 里少数带 `!windows` 构建标签的文件只是空实现，用来在其它系统上跑测试。

### 测试

```bash
go test ./...
GOOS=windows go vet ./...
```

## 安全

威胁模型、使用建议与漏洞报告方式见 [SECURITY.md](SECURITY.md)。要点：魔术包没有认证，局域网内任何设备都能触发已配置的动作，所以请只在受信任的家庭网络中使用、用防火墙限制来源网段，并且不要在动作里配置破坏性命令或明文凭据；提交 Issue 时请给配置、日志、MAC 与 IP 脱敏。

## 许可证

本项目以 [MIT 许可证](LICENSE) 发布。所依赖的第三方组件（walk、win、golang.org/x/sys、govaluate 等）保留各自的许可证与版权声明，完整列表与许可证全文见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。

## 致谢

界面使用 [lxn/walk](https://github.com/lxn/walk)（Win32 原生控件，纯 Go，无 CGO）。
