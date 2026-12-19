// Package console 让 Windows 控制台以 UTF-8 显示/输入中文。
package console

// Init 设置当前控制台的输入输出代码页为 UTF-8（仅 Windows 有效，其他平台为空操作）。
func Init() { initConsole() }
