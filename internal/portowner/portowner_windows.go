//go:build windows

// Package portowner 查询是哪个进程占用了指定的 UDP 端口。
//
// 监听端口绑定失败（通常是 WSAEADDRINUSE）时，用户最想知道的是「谁占着端口」。
// 这里用 iphlpapi 的 GetExtendedUdpTable 读取系统 UDP 表（带 PID），再用
// QueryFullProcessImageName 取进程路径；占用者是 svchost.exe 时进一步用
// tasklist 列出它承载的服务（Windows 的「简单 TCP/IP 服务」会占用 UDP 7/9/13/17/19）。
package portowner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	iphlpapi                = syscall.NewLazyDLL("iphlpapi.dll")
	procGetExtendedUdpTable = iphlpapi.NewProc("GetExtendedUdpTable")

	// ErrNoOwner 表示系统 UDP 表里没有进程绑定该端口（绑定失败另有原因）。
	ErrNoOwner = errors.New("没有进程绑定该端口")
)

// Info 描述一个绑定了端口的进程。
type Info struct {
	Port     int
	PID      uint32
	Exe      string   // 进程映像完整路径；取不到时为空
	Name     string   // 映像文件名，如 powershell.exe；取不到时为空
	Services []string // 占用者是 svchost.exe 时列出它承载的服务
}

// String 返回适合显示在状态栏里的简短描述，如 "powershell.exe (PID 1234)"。
func (i Info) String() string {
	name := i.Name
	if name == "" {
		name = "未知进程"
	}
	s := fmt.Sprintf("%s (PID %d)", name, i.PID)
	if len(i.Services) > 0 {
		s += "，服务: " + strings.Join(i.Services, ", ")
	}
	return s
}

// Lookup 返回当前绑定了 port 的进程（同一个端口可能被多个进程以 SO_REUSEADDR 共享）。
func Lookup(port int) ([]Info, error) {
	pids, err := udpOwners(port)
	if err != nil {
		return nil, err
	}
	if len(pids) == 0 {
		return nil, ErrNoOwner
	}
	infos := make([]Info, 0, len(pids))
	for _, pid := range pids {
		infos = append(infos, describe(pid, port))
	}
	return infos, nil
}

// Describe 返回端口占用者的文字描述；查不到时返回空字符串。
func Describe(port int) string {
	infos, err := Lookup(port)
	if err != nil {
		return ""
	}
	parts := make([]string, len(infos))
	for i, in := range infos {
		parts[i] = in.String()
	}
	return strings.Join(parts, "、")
}

// udpOwners 返回绑定了 port 的进程 PID（已去重、已排序），不含 PID 0。
func udpOwners(port int) ([]uint32, error) {
	size := uint32(0)
	// 第一次调用只是为了拿到需要的缓冲区大小
	ret, _, _ := procGetExtendedUdpTable.Call(0, uintptr(unsafe.Pointer(&size)), 0, af_INET, udpTableOwnerPID, 0)
	if ret == 0 || ret == uintptr(windows.ERROR_NOT_FOUND) {
		// 系统 UDP 表为空：没有进程绑定任何端口
		return nil, nil
	}
	if ret != uintptr(windows.ERROR_INSUFFICIENT_BUFFER) {
		return nil, fmt.Errorf("GetExtendedUdpTable: 错误码 %d", ret)
	}
	for attempt := 0; attempt < 3; attempt++ {
		buf := make([]byte, size)
		ret, _, _ = procGetExtendedUdpTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, af_INET, udpTableOwnerPID, 0)
		if ret == 0 {
			return parseUDPPIDs(buf, port)
		}
		if ret != uintptr(windows.ERROR_INSUFFICIENT_BUFFER) {
			return nil, fmt.Errorf("GetExtendedUdpTable: 错误码 %d", ret)
		}
	}
	return nil, errors.New("GetExtendedUdpTable: UDP 表一直在变化，读取失败")
}

// describe 取进程的映像路径；svchost.exe 再列出承载的服务。
func describe(pid uint32, port int) Info {
	info := Info{Port: port, PID: pid}
	info.Exe = imagePath(pid)
	if i := strings.LastIndexByte(info.Exe, '\\'); i >= 0 {
		info.Name = info.Exe[i+1:]
	}
	if strings.EqualFold(info.Name, "svchost.exe") {
		info.Services = svchostServices(pid)
	}
	return info
}

func imagePath(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_PATH)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:size])
}

// svchostServices 用 tasklist 列出某个 svchost 进程承载的服务；失败时返回 nil。
func svchostServices(pid uint32) []string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "tasklist.exe", "/svc", "/FI", fmt.Sprintf("PID eq %d", pid), "/FO", "CSV", "/NH")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW, HideWindow: true}
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	// 输出形如："svchost.exe","1234","Services","0","12,345 K","Serv1,Serv2"
	for _, line := range bytes.Split(out, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if !bytes.HasPrefix(line, []byte(`"`)) {
			continue
		}
		fields := bytes.Split(line, []byte(`","`))
		if len(fields) < 6 {
			continue
		}
		last := strings.TrimSuffix(strings.Trim(string(fields[len(fields)-1]), `"`), `"`)
		var services []string
		for _, s := range strings.Split(last, ",") {
			if s = strings.TrimSpace(s); s != "" {
				services = append(services, s)
			}
		}
		return services
	}
	return nil
}
