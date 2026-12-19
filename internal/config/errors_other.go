//go:build !windows

package config

// isSharingViolation 在类 Unix 上恒为 false：替换文件不受其它进程打开的影响。
func isSharingViolation(error) bool { return false }
