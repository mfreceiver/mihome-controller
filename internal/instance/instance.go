// Package instance 保证同一时刻只运行一个守护进程实例，避免重复执行动作。
package instance

import "errors"

// ErrAlreadyRunning 表示已有另一个实例在运行。
var ErrAlreadyRunning = errors.New("已有另一个 mihome-controller 实例在运行")

// Acquire 获取名为 name 的实例锁。dir 是类 Unix 平台存放锁文件的目录。
// 成功时返回释放函数。
func Acquire(name, dir string) (release func(), err error) {
	return acquire(name, dir)
}
