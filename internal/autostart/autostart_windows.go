//go:build windows

package autostart

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows/registry"
)

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`

// command 返回启动项里应写入的命令行："<exe 路径>" -hidden
func command() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("获取程序路径失败: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return `"` + exe + `" -hidden`, nil
}

// Enabled 报告是否已登记随系统启动。
func Enabled() (bool, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("读取启动项失败: %w", err)
	}
	defer k.Close()
	_, _, err = k.GetStringValue(Name)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("读取启动项失败: %w", err)
	}
	return true, nil
}

// Set 登记或取消随系统启动。登记时总是写入当前的程序路径，这样移动 exe 后下次运行会自动修正。
func Set(enabled bool) error {
	if !enabled {
		k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // Run 键都不存在，自然没有启动项
			}
			return fmt.Errorf("打开启动项失败: %w", err)
		}
		defer k.Close()
		if err := k.DeleteValue(Name); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return fmt.Errorf("删除启动项失败: %w", err)
		}
		return nil
	}
	cmd, err := command()
	if err != nil {
		return err
	}
	// Run 键可能不存在（被精简过的系统），CreateKey 在缺失时创建
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("打开启动项失败: %w", err)
	}
	defer k.Close()
	if err := k.SetStringValue(Name, cmd); err != nil {
		return fmt.Errorf("写入启动项失败: %w", err)
	}
	return nil
}

// Refresh 在已登记时把启动项更新为当前程序路径（程序被移动过的情况）。未登记时什么也不做。
func Refresh() error {
	enabled, err := Enabled()
	if err != nil || !enabled {
		return err
	}
	return Set(true)
}
