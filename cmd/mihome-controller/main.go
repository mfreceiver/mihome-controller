//go:build windows

// mihome-controller 监听局域网内的 WoL 魔术包，并按 MAC 地址执行预设动作（默认锁屏）。
// 它是带托盘图标的 Windows 窗体程序，监听端口与规则都在界面里修改。
//
// 用法：mihome-controller [-config MacActionConfig.json] [-log-dir Log] [-listen 9] [-hidden] [-version]
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/mfreceiver/mihome-controller/internal/app"
	"github.com/mfreceiver/mihome-controller/internal/console"
)

var version = "dev"

// options 是命令行解析结果。
type options struct {
	config string
	logDir string
	port   int  // 0 表示以配置文件为准
	hidden bool // 启动后不显示窗口，只在托盘运行（随系统启动时使用）
}

// executableDir 返回 exe 所在目录；失败时退回当前工作目录。
func executableDir() string {
	exe, err := os.Executable()
	if err != nil {
		wd, _ := os.Getwd()
		return wd
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return filepath.Dir(exe)
}

func main() {
	console.Init()

	dir := executableDir()
	var (
		port    = flag.Int("listen", 0, "监听的 UDP 端口；0 表示以配置文件为准")
		config  = flag.String("config", filepath.Join(dir, "MacActionConfig.json"), "配置文件路径（监听端口与 MAC → 动作）")
		logDir  = flag.String("log-dir", filepath.Join(dir, "Log"), "日志目录；留空表示不写日志文件")
		hidden  = flag.Bool("hidden", false, "启动后不显示窗口，只在托盘运行（随系统启动时使用）")
		showVer = flag.Bool("version", false, "打印版本并退出")
	)
	flag.Parse()

	if *showVer {
		fmt.Println("mihome-controller", version)
		return
	}

	err := app.Run(app.Options{
		ConfigPath: *config,
		LogDir:     *logDir,
		Port:       *port,
		Hidden:     *hidden,
		Version:    version,
	})
	if err != nil {
		// 失败原因 app.Run 已经用对话框提示过；windowsgui 程序没有控制台可写
		os.Exit(1)
	}
}
