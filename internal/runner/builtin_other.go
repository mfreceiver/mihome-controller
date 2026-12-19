//go:build !windows

package runner

import (
	"context"
	"errors"
	"strings"

	"github.com/mfreceiver/mihome-controller/internal/logging"
)

// runBuiltin 处理内置动作；command 不是内置动作时返回 handled=false。
// 锁屏只在 Windows 上实现；其它平台保留这个桩只为让 go test ./... 能在开发机上编译。
func runBuiltin(_ context.Context, command string, _ logging.Interface) (handled bool, err error) {
	if !strings.EqualFold(strings.TrimSpace(command), BuiltinLock) {
		return false, nil
	}
	return true, errors.New("锁屏动作只支持 Windows")
}
