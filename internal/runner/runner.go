// Package runner 执行配置中的动作命令。
package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/mfreceiver/mihome-controller/internal/logging"
)

// BuiltinLock 是内置锁屏动作名：Windows 直接调用 user32!LockWorkStation，其它系统用 loginctl。
const BuiltinLock = "lock"

const (
	maxOutputLines = 8
	maxLineRunes   = 300
)

// Run 执行一条动作命令，并把过程与结果写入日志。
//
//   - command 为 "lock"（不区分大小写）时：Windows 上直接调用 user32!LockWorkStation；其他平台原样交给 shell。
//   - 其他命令：Windows 上通过 PowerShell 执行（与在 PowerShell 提示符里直接输入这条命令一致），类 Unix 上通过 sh -c。
//
// 命令超过 timeout 未结束会被终止（Windows 上连同它启动的子进程）；stdout/stderr 的尾部会写入日志。
// 程序正在退出（ctx 已取消）时不再执行新动作。
//
// 日志里不会出现命令本身（见 Summary），但会保留命令输出的末尾几行：动作命令不要把密码、token 打印到输出里。
func Run(ctx context.Context, command string, timeout time.Duration, log logging.Interface) error {
	if err := ctx.Err(); err != nil {
		log.Warnf("程序正在退出，跳过动作: %s", Summary(command))
		return errors.New("程序退出，动作被中止")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if handled, err := runBuiltin(ctx, command, log); handled {
		return err
	}

	name, args := shellCommand(command)
	log.Infof("执行动作: %s", Summary(command))
	start := time.Now()
	cmd := exec.CommandContext(ctx, name, args...)
	hideWindow(cmd)
	killOnDone(cmd)
	// 被终止的 shell 可能留下仍持有管道的孙进程；WaitDelay 保证 Wait 最多再等这么久
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.CombinedOutput()
	elapsed := time.Since(start).Round(time.Millisecond)
	for _, line := range tailLines(out) {
		log.Infof("  输出: %s", line)
	}
	switch {
	case ctx.Err() == context.DeadlineExceeded:
		log.Errorf("命令执行超时（上限 %s），已终止", timeout)
		return errors.New("命令执行超时")
	case ctx.Err() != nil:
		log.Errorf("程序退出，命令被中止，已运行 %s", elapsed)
		return errors.New("程序退出，动作被中止")
	case err != nil:
		code := exitCode(err)
		log.Errorf("命令失败: 退出码 %d，耗时 %s，错误: %v", code, elapsed, err)
		return fmt.Errorf("命令失败（退出码 %d）", code)
	default:
		log.Infof("命令完成: 退出码 0，耗时 %s", elapsed)
		return nil
	}
}

func exitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}

// Summary 返回动作的脱敏摘要，用于日志：内置动作显示名称；自定义命令只说明由哪个程序执行、
// 有多少字符，绝不包含命令内容（命令里可能带密码、token 等参数）。
func Summary(command string) string {
	if isBuiltin(command) {
		return "锁屏"
	}
	return fmt.Sprintf("自定义命令（%s，%d 字符）", shellName, len([]rune(strings.TrimSpace(command))))
}

// isBuiltin 判断 command 是否为内置动作（不区分大小写与首尾空白）。
func isBuiltin(command string) bool {
	return strings.EqualFold(strings.TrimSpace(command), BuiltinLock)
}

// tailLines 取输出末尾的若干非空行，并限制单行长度。
func tailLines(out []byte) []string {
	if len(bytes.TrimSpace(out)) == 0 {
		return nil
	}
	all := strings.Split(strings.TrimSpace(string(out)), "\n")
	// 先去掉空行再截取，避免末尾的空行挤掉有用的输出
	filtered := make([]string, 0, len(all))
	for _, ln := range all {
		if ln = strings.TrimRight(ln, "\r"); strings.TrimSpace(ln) != "" {
			filtered = append(filtered, ln)
		}
	}
	all = filtered
	if len(all) > maxOutputLines {
		all = all[len(all)-maxOutputLines:]
	}
	res := make([]string, 0, len(all))
	for _, ln := range all {
		if r := []rune(ln); len(r) > maxLineRunes {
			ln = string(r[:maxLineRunes]) + "…"
		}
		res = append(res, ln)
	}
	return res
}
