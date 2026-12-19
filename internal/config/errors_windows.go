//go:build windows

package config

import (
	"errors"

	"golang.org/x/sys/windows"
)

// isSharingViolation 报告错误是否为 Windows 的「文件正被其它进程使用」（共享冲突）。
func isSharingViolation(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_USER_MAPPED_FILE) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}
