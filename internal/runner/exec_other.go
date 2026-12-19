//go:build !windows

package runner

import "os/exec"

func shellCommand(command string) (string, []string) {
	return "sh", []string{"-c", command}
}

func hideWindow(*exec.Cmd) {}

// killOnDone 在类 Unix 上不需要：ctx 结束时 exec 会直接给进程发 SIGKILL。
func killOnDone(*exec.Cmd) {}
