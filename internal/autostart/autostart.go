// Package autostart 管理「随系统启动」开关：把本程序登记到当前用户的启动项中，无需管理员权限。
//
// Windows 实现写入注册表 HKCU\Software\Microsoft\Windows\CurrentVersion\Run，
// 启动参数为 -hidden（启动后不显示窗口，只在托盘出现）。其它系统暂不支持。
package autostart

// Name 是启动项的名称（注册表值名）。
const Name = "mihome-controller"
