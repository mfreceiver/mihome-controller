//go:build windows

package runner

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"syscall"

	"github.com/mfreceiver/mihome-controller/internal/logging"
)

var (
	user32              = syscall.NewLazyDLL("user32.dll")
	procLockWorkStation = user32.NewProc("LockWorkStation")
)

// runBuiltin 处理内置动作；command 不是内置动作时返回 handled=false。
// 守护进程运行在已登录用户的交互式会话中，因此 LockWorkStation 能作用于当前桌面。
func runBuiltin(ctx context.Context, command string, log logging.Interface) (handled bool, err error) {
	if !strings.EqualFold(strings.TrimSpace(command), BuiltinLock) {
		return false, nil
	}
	if err := ctx.Err(); err != nil {
		return true, errors.New("程序退出，动作被中止")
	}
	log.Infof("执行内置动作: lock（user32!LockWorkStation）")
	r, _, callErr := procLockWorkStation.Call()
	if r == 0 {
		log.Errorf("LockWorkStation 调用失败: %v", callErr)
		return true, fmt.Errorf("LockWorkStation 调用失败: %v", callErr)
	}
	// LockWorkStation 只是提交请求，真正的锁定由系统异步完成
	log.Infof("已发起锁屏请求")
	return true, nil
}
