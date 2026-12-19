//go:build !windows

package autostart

import "errors"

var errUnsupported = errors.New("当前系统不支持设置开机自启")

// Enabled 在非 Windows 系统上始终返回 false。
func Enabled() (bool, error) { return false, nil }

// Set 在非 Windows 系统上返回错误。
func Set(bool) error { return errUnsupported }

// Refresh 在非 Windows 系统上什么也不做。
func Refresh() error { return nil }
