//go:build windows

package instance

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

var (
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	procCreateMutexW = kernel32.NewProc("CreateMutexW")
)

// acquire 用命名互斥量实现：Local\ 命名空间在同一登录会话内可见，不需要额外权限。
func acquire(name, _ string) (func(), error) {
	ptr, err := syscall.UTF16PtrFromString(`Local\` + name)
	if err != nil {
		return nil, err
	}
	h, _, callErr := procCreateMutexW.Call(0, 1, uintptr(unsafe.Pointer(ptr)))
	runtime.KeepAlive(ptr)
	if h == 0 {
		return nil, fmt.Errorf("CreateMutex 失败: %v", callErr)
	}
	if errors.Is(callErr, syscall.ERROR_ALREADY_EXISTS) {
		_ = syscall.CloseHandle(syscall.Handle(h))
		return nil, ErrAlreadyRunning
	}
	return func() { _ = syscall.CloseHandle(syscall.Handle(h)) }, nil
}
