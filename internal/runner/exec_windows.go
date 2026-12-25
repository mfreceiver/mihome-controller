//go:build windows

package runner

import (
	"os/exec"
	"strconv"
	"syscall"
)

// CREATE_NO_WINDOW：子进程不分配控制台。配合 HideWindow，从无窗口的守护进程里
// 启动 PowerShell 等控制台程序时不会闪出黑色窗口。
const createNoWindow = 0x08000000

// shellName 是自定义命令的实际执行者，只用于日志里的脱敏摘要。
const shellName = "PowerShell"

func shellCommand(command string) (string, []string) {
	return "powershell.exe", []string{
		"-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden",
		"-EncodedCommand", encodeCommand(wrapScript(command)),
	}
}

// hideWindow 让子进程不带控制台窗口运行。
func hideWindow(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= createNoWindow
}

// killOnDone 让 ctx 结束时结束整个进程树：PowerShell 启动的子进程不会因为父进程被杀而自动退出，
// 所以先用 taskkill /T /F，再结束 PowerShell 自己兜底。
func killOnDone(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		killTree(cmd.Process.Pid)
		return cmd.Process.Kill()
	}
}

// killTree 用 taskkill 结束进程及其全部子进程。
func killTree(pid int) {
	kill := exec.Command("taskkill.exe", "/PID", strconv.Itoa(pid), "/T", "/F")
	hideWindow(kill)
	_ = kill.Run()
}
