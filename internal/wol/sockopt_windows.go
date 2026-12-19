//go:build windows

package wol

import "syscall"

// SO_EXCLUSIVEADDRUSE 在 Go 的 syscall 包里没有定义；winsock.h 中它的值是 ~SO_REUSEADDR（int）。
const soExclusiveAddrUse = -5

// configureSocket 设置 SO_EXCLUSIVEADDRUSE：端口已被其它程序占用时 bind 直接失败并报告出来，
// 而不是靠 SO_REUSEADDR 「共享」端口——Winsock 对共享端口的 UDP 分发并不确定，可能两边都收不全。
// 因此控制器运行期间，其它程序（比如原来的探测脚本）不能在同一端口上同时监听，会得到「地址已被占用」的错误；
// 探测功能已经整合在控制器的「嗅探」页里。
func configureSocket(fd uintptr) error {
	return syscall.SetsockoptInt(syscall.Handle(fd), syscall.SOL_SOCKET, soExclusiveAddrUse, 1)
}
