//go:build !windows

package wol

import "syscall"

// configureSocket 设置 SO_REUSEADDR。类 Unix 系统上 UDP 不存在 TIME_WAIT，这个选项只是让
// 监听器快速重建（例如切换端口）时不会被残留状态影响；它不允许两个程序共享同一端口。
func configureSocket(fd uintptr) error {
	return syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
}
