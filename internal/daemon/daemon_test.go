package daemon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mfreceiver/mihome-controller/internal/config"
	"github.com/mfreceiver/mihome-controller/internal/instance"
	"github.com/mfreceiver/mihome-controller/internal/wol"
)

const (
	targetMAC  = "00:11:22:33:44:55"
	unknownMAC = "AA:BB:CC:DD:EE:FF" // 配置里没有的 MAC
)

type discardLogger struct{}

func (discardLogger) Infof(string, ...any)  {}
func (discardLogger) Warnf(string, ...any)  {}
func (discardLogger) Errorf(string, ...any) {}

func magicPacket(mac string) []byte {
	m, _ := net.ParseMAC(mac)
	pkt := make([]byte, 0, wol.PacketLen)
	for i := 0; i < wol.MACLen; i++ {
		pkt = append(pkt, 0xFF)
	}
	for i := 0; i < wol.Repeats; i++ {
		pkt = append(pkt, m...)
	}
	return pkt
}

func mustMAC(s string) net.HardwareAddr {
	m, err := net.ParseMAC(s)
	if err != nil {
		panic(err)
	}
	return m
}

func freeUDPPort(t *testing.T) int {
	t.Helper()
	c, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("获取空闲端口失败: %v", err)
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).Port
}

// command 追加写入文件 marker，跨 sh 与 PowerShell 都可用。
func command(marker string) string {
	if runtime.GOOS == "windows" {
		return fmt.Sprintf(`Add-Content -Path '%s' -Value 'x'`, marker)
	}
	return fmt.Sprintf(`echo x >> '%s'`, marker)
}

func waitFor(t *testing.T, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal(msg)
}

func countX(marker string) int {
	b, _ := os.ReadFile(marker)
	return strings.Count(string(b), "x")
}

func sendTo(t *testing.T, port int, data []byte) {
	t.Helper()
	c, err := net.Dial("udp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write(data); err != nil {
		t.Fatal(err)
	}
}

// ruleConfig 生成一份新格式配置：指定端口、去重 300ms、一条规则。
func ruleConfig(port int, mac, cmd string) string {
	return fmt.Sprintf(`{"listenPort": %d, "debounceMs": 300, "actions": [{"mac": %q, "action": %q}]}`,
		port, mac, cmd)
}

type harness struct {
	dir    string
	marker string
	cfg    string
	store  *config.Store
	d      *Daemon
	events chan Event
}

// startDaemon 启动引擎。cfg 收到动作标记文件路径，返回配置内容；port 为 0 表示端口以配置为准；
// extra 可用来补充 Options（如 PortOwner）。
func startDaemon(t *testing.T, port int, cfg func(marker string) string, extra ...func(*Options)) *harness {
	t.Helper()
	dir := t.TempDir()
	h := &harness{
		dir:    dir,
		marker: filepath.Join(dir, "hit.txt"),
		cfg:    filepath.Join(dir, "MacActionConfig.json"),
		events: make(chan Event, 1024),
	}
	if err := os.WriteFile(h.cfg, []byte(cfg(h.marker)), 0o644); err != nil {
		t.Fatal(err)
	}
	h.store = config.Open(h.cfg, discardLogger{})
	opts := Options{
		Port:   port,
		Store:  h.store,
		LogDir: dir,
		OnEvent: func(e Event) {
			select {
			case h.events <- e:
			default:
			}
		},
	}
	for _, f := range extra {
		f(&opts)
	}
	d, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	h.d = d
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Run 返回错误: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("Run 未在超时内退出")
		}
		d.Close()
	})
	return h
}

// waitReady 用未配置的 MAC 探测，直到引擎开始报告事件，并等去重窗口过去。
func (h *harness) waitReady(t *testing.T, port int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		sendTo(t, port, magicPacket(unknownMAC))
		select {
		case <-h.events:
			time.Sleep(350 * time.Millisecond)
			h.drain()
			return
		case <-time.After(100 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatal("引擎未就绪")
		}
	}
}

func (h *harness) drain() {
	for {
		select {
		case <-h.events:
		default:
			return
		}
	}
}

// next 等待下一个指定类型的事件，返回前收到的其它事件（用于断言它们不该出现）。
func (h *harness) next(t *testing.T, kind EventKind, msg string) (Event, []Event) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var others []Event
	for {
		if time.Now().After(deadline) {
			t.Fatalf("%s（已收到 %d 个其它事件）", msg, len(others))
		}
		select {
		case e := <-h.events:
			if e.Kind == kind {
				return e, others
			}
			others = append(others, e)
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// collectPacketActionDone 按顺序等待一个已配置 MAC 的完整事件序列 Packet → Action → Done。
func (h *harness) collectPacketActionDone(t *testing.T, port int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var seen [3]bool
	for !seen[0] || !seen[1] || !seen[2] {
		if time.Now().After(deadline) {
			t.Fatalf("事件不完整: packet=%v action=%v done=%v", seen[0], seen[1], seen[2])
		}
		select {
		case e := <-h.events:
			switch e.Kind {
			case EventPacket:
				if e.MAC == "001122334455" && e.Port == port && e.Configured && !e.Duplicate && e.Command == command(h.marker) && e.Source != "" {
					seen[0] = true
				}
			case EventAction:
				if e.MAC == "001122334455" {
					seen[1] = true
				}
			case EventDone:
				if e.MAC == "001122334455" {
					if e.Err != nil {
						t.Errorf("动作应成功: %v", e.Err)
					}
					seen[2] = true
				}
			}
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func TestDaemonExecutesAndDebounces(t *testing.T) {
	port := freeUDPPort(t)
	h := startDaemon(t, 0, func(marker string) string { return ruleConfig(port, targetMAC, command(marker)) })
	h.waitReady(t, port)
	if got := h.d.Port(); got != port {
		t.Fatalf("应监听配置里的端口 %d，得到 %d", port, got)
	}
	if n := countX(h.marker); n != 0 {
		t.Fatalf("探测阶段不应执行动作，实际执行 %d 次", n)
	}

	// 窗口内连发两次只执行一次
	sendTo(t, port, magicPacket(targetMAC))
	sendTo(t, port, magicPacket(targetMAC))
	h.collectPacketActionDone(t, port)
	time.Sleep(500 * time.Millisecond)
	if n := countX(h.marker); n != 1 {
		t.Fatalf("去重失败：期望执行 1 次，实际 %d 次", n)
	}

	// 未配置的 MAC：产生 packet 事件但不执行
	time.Sleep(350 * time.Millisecond)
	h.drain()
	sendTo(t, port, magicPacket(unknownMAC))
	e, _ := h.next(t, EventPacket, "未收到未配置 MAC 的 packet 事件")
	if e.MAC != "AABBCCDDEEFF" {
		t.Fatalf("事件 MAC 不对: %+v", e)
	}
	if e.Configured || e.Command != "" {
		t.Errorf("未配置的 MAC 不应标记为已配置: %+v", e)
	}
	if n := countX(h.marker); n != 1 {
		t.Fatalf("未配置的 MAC 不应触发动作，实际执行 %d 次", n)
	}

	// 日志文件应有记录
	name := time.Now().Format("2006-01-02") + ".log"
	logs, err := os.ReadFile(filepath.Join(h.dir, name))
	if err != nil {
		t.Fatalf("读取日志失败: %v", err)
	}
	s := string(logs)
	key := wol.FormatMAC(mustMAC(targetMAC))
	for _, want := range []string{"[MAC地址] " + key, "匹配: " + key + " → ", "未在配置文件中找到此 MAC：AABBCCDDEEFF", "正在监听 UDP 端口: " + fmt.Sprint(port)} {
		if !strings.Contains(s, want) {
			t.Errorf("日志缺少 %q:\n%s", want, s)
		}
	}
}

// 动作命令可能带凭据：日志只记录「哪个 MAC → 什么类型的动作」，不出现命令内容。
func TestDaemonLogOmitsCommand(t *testing.T) {
	const secret = "S3cr3t-T0ken-9f8e7d6c" // gitleaks:allow 假凭据哨兵，用来断言日志里不出现它
	port := freeUDPPort(t)
	h := startDaemon(t, 0, func(marker string) string {
		return ruleConfig(port, targetMAC, command(marker)+" # "+secret)
	})
	h.waitReady(t, port)

	sendTo(t, port, magicPacket(targetMAC))
	h.next(t, EventDone, "未收到动作完成事件")
	if n := countX(h.marker); n != 1 {
		t.Fatalf("动作应执行 1 次，实际 %d 次", n)
	}

	logs, err := os.ReadFile(filepath.Join(h.dir, time.Now().Format("2006-01-02")+".log"))
	if err != nil {
		t.Fatalf("读取日志失败: %v", err)
	}
	s := string(logs)
	if strings.Contains(s, secret) {
		t.Errorf("日志不应包含命令内容:\n%s", s)
	}
	key := wol.FormatMAC(mustMAC(targetMAC))
	for _, want := range []string{"匹配: " + key + " → 自定义命令（", "执行动作: 自定义命令（", "命令完成"} {
		if !strings.Contains(s, want) {
			t.Errorf("日志缺少 %q:\n%s", want, s)
		}
	}
}

func TestDaemonLegacyConfigAndPortOverride(t *testing.T) {
	port := freeUDPPort(t)
	// 旧版扁平配置 + 命令行端口覆盖（配置里没有端口字段）
	h := startDaemon(t, port, func(marker string) string {
		return fmt.Sprintf(`{"%s": %q, "LocalMacAction": "lock"}`, targetMAC, command(marker))
	})
	h.waitReady(t, port)
	if got := h.d.Port(); got != port {
		t.Fatalf("命令行端口应覆盖配置，得到 %d", got)
	}
	if _, ok := h.store.Current().CommandFor(config.LocalMAC); !ok {
		t.Fatal("旧版 LocalMacAction 应转换为 local 规则")
	}
	time.Sleep(350 * time.Millisecond)
	sendTo(t, port, magicPacket(targetMAC))
	waitFor(t, func() bool { return countX(h.marker) >= 1 }, "旧版配置的动作未执行")
}

func TestDaemonRejectsNonMagic(t *testing.T) {
	port := freeUDPPort(t)
	h := startDaemon(t, 0, func(marker string) string { return ruleConfig(port, targetMAC, command(marker)) })
	h.waitReady(t, port)
	fake := append([]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFE}, magicPacket(targetMAC)[6:]...)
	for i := 0; i < 3; i++ {
		sendTo(t, port, fake)
		sendTo(t, port, []byte("junk"))
	}
	time.Sleep(300 * time.Millisecond)
	if _, err := os.Stat(h.marker); err == nil {
		t.Fatal("非魔术包不应触发动作")
	}
	// 嗅探关闭时，非魔术包不产生任何事件
	select {
	case e := <-h.events:
		t.Fatalf("非魔术包不应产生事件: %+v", e)
	default:
	}
}

func TestDaemonSniffShowsEverything(t *testing.T) {
	port := freeUDPPort(t)
	h := startDaemon(t, 0, func(marker string) string { return ruleConfig(port, targetMAC, command(marker)) })
	h.waitReady(t, port)
	h.d.SetSniff(true)

	// 非魔术包：报告来源与长度，但不执行动作
	junk := []byte("junk")
	sendTo(t, port, junk)
	e, _ := h.next(t, EventTraffic, "嗅探模式下应报告非魔术包")
	if e.Size != len(junk) || e.Port != port || e.Source == "" || e.MAC != "" {
		t.Fatalf("非魔术包事件不对: %+v", e)
	}
	time.Sleep(200 * time.Millisecond)
	if _, err := os.Stat(h.marker); err == nil {
		t.Fatal("非魔术包不应触发动作")
	}

	// 连发两个魔术包：第一个走完整流程，第二个作为重复包列出，且不再执行
	sendTo(t, port, magicPacket(targetMAC))
	sendTo(t, port, magicPacket(targetMAC))
	var seenPacket, seenDup, seenDone bool
	deadline := time.Now().Add(5 * time.Second)
	for !seenPacket || !seenDup || !seenDone {
		if time.Now().After(deadline) {
			t.Fatalf("嗅探事件不完整: packet=%v duplicate=%v done=%v", seenPacket, seenDup, seenDone)
		}
		select {
		case e := <-h.events:
			switch e.Kind {
			case EventPacket:
				if e.MAC != "001122334455" {
					continue
				}
				if e.Duplicate {
					seenDup = true
					if !e.Configured || e.Command != command(h.marker) {
						t.Errorf("重复包事件应带上匹配到的动作: %+v", e)
					}
				} else {
					seenPacket = true
				}
			case EventDone:
				if e.MAC == "001122334455" {
					if e.Err != nil {
						t.Errorf("动作应成功: %v", e.Err)
					}
					seenDone = true
				}
			}
		case <-time.After(50 * time.Millisecond):
		}
	}
	time.Sleep(300 * time.Millisecond)
	if n := countX(h.marker); n != 1 {
		t.Fatalf("重复包不应再次执行：期望执行 1 次，实际 %d 次", n)
	}

	// 关闭嗅探后，重复包与非魔术包都不再产生事件
	h.d.SetSniff(false)
	time.Sleep(350 * time.Millisecond)
	h.drain()
	sendTo(t, port, junk)
	sendTo(t, port, magicPacket(targetMAC))
	sendTo(t, port, magicPacket(targetMAC))
	h.collectPacketActionDone(t, port)
	time.Sleep(300 * time.Millisecond)
	select {
	case e := <-h.events:
		t.Fatalf("嗅探关闭后不应有额外事件: %+v", e)
	default:
	}
}

func TestDaemonPortHotSwitch(t *testing.T) {
	portA := freeUDPPort(t)
	h := startDaemon(t, 0, func(marker string) string { return ruleConfig(portA, targetMAC, command(marker)) })
	h.waitReady(t, portA)
	if got := h.d.Port(); got != portA {
		t.Fatalf("应监听配置里的端口 %d，得到 %d", portA, got)
	}

	// 改端口：不重启，最迟一个 tick 后切到新端口
	portB := freeUDPPort(t)
	if err := h.store.Update(func(c *config.Config) error {
		c.Port = portB
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	h.drain()
	e, _ := h.next(t, EventPort, "端口切换超时")
	if e.Port != portB {
		t.Fatalf("切换事件应为 %d，得到 %d", portB, e.Port)
	}
	if got := h.d.Port(); got != portB {
		t.Fatalf("切换后应监听 %d，得到 %d", portB, got)
	}
	h.drain()
	time.Sleep(350 * time.Millisecond)
	sendTo(t, portB, magicPacket(targetMAC))
	h.collectPacketActionDone(t, portB)
	waitFor(t, func() bool { return countX(h.marker) >= 1 }, "新端口上的包应触发动作")

	// 旧端口不再监听：向旧端口发包不会产生事件
	h.drain()
	time.Sleep(350 * time.Millisecond)
	sendTo(t, portA, magicPacket(targetMAC))
	time.Sleep(300 * time.Millisecond)
	select {
	case e := <-h.events:
		t.Fatalf("旧端口不应再收到包: %+v", e)
	default:
	}
}

func TestDaemonSingleInstance(t *testing.T) {
	port := freeUDPPort(t)
	h := startDaemon(t, port, func(marker string) string { return ruleConfig(port, targetMAC, command(marker)) })
	h.waitReady(t, port)
	release, err := instance.Acquire("mihome-controller", h.dir)
	if !errors.Is(err, instance.ErrAlreadyRunning) {
		release()
		t.Fatalf("第二个实例应报 ErrAlreadyRunning，得到 %v", err)
	}
}

func TestNewRequiresStore(t *testing.T) {
	if _, err := New(Options{}); err == nil {
		t.Fatal("没有 Store 应报错")
	}
}

func TestEventString(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 21, 33, 0, time.Local)
	cases := []struct {
		e    Event
		want string
	}{
		{Event{Time: now, Kind: EventPacket, MAC: "001122334455", Source: "192.0.2.1:47808", Port: 9, Command: "lock", Configured: true},
			"10:21:33 收到 00:11:22:33:44:55 ← 192.0.2.1:47808（UDP 9）→ 锁屏"},
		{Event{Time: now, Kind: EventPacket, MAC: "001122334455", IsLocal: true, Source: "1.2.3.4:5", Port: 7},
			"10:21:33 收到 00:11:22:33:44:55（本机网卡） ← 1.2.3.4:5（UDP 7），未配置动作，忽略"},
		{Event{Time: now, Kind: EventPacket, MAC: "001122334455", Source: "1.2.3.4:5", Port: 9, Duplicate: true},
			"10:21:33 收到 00:11:22:33:44:55（重复包，忽略） ← 1.2.3.4:5（UDP 9）"},
		{Event{Time: now, Kind: EventTraffic, Size: 4, Source: "1.2.3.4:5", Port: 9},
			"10:21:33 非魔术包 4 字节 ← 1.2.3.4:5（UDP 9）"},
		{Event{Time: now, Kind: EventAction, MAC: "001122334455", Command: "lock"}, "10:21:33 执行 锁屏（00:11:22:33:44:55）"},
		{Event{Time: now, Kind: EventDone, MAC: "001122334455", Command: "lock"}, "10:21:33 锁屏 执行完成（00:11:22:33:44:55）"},
		{Event{Time: now, Kind: EventDone, MAC: "001122334455", Command: "lock", Err: errors.New("命令失败（退出码 1）")}, "10:21:33 锁屏 执行失败: 命令失败（退出码 1）"},
		{Event{Time: now, Kind: EventPort, Port: 9}, "10:21:33 监听 UDP 9"},
		{Event{Time: now, Kind: EventError, Msg: "端口 9 无法监听（可能被其它程序占用），将自动重试"},
			"10:21:33 端口 9 无法监听（可能被其它程序占用），将自动重试"},
	}
	for _, c := range cases {
		if got := c.e.String(); got != c.want {
			t.Errorf("String() = %q, want %q", got, c.want)
		}
	}
}

// TestDaemonRecoversOccupiedPort：端口被其它程序占用时报告失败并继续重试，重试不刷事件，
// 端口释放后自动恢复，无需重启。
func TestDaemonRecoversOccupiedPort(t *testing.T) {
	oldRetry := relistenRetry
	relistenRetry = time.Second
	defer func() { relistenRetry = oldRetry }()

	occupied, err := net.ListenPacket("udp4", fmt.Sprintf(":%d", freeUDPPort(t)))
	if err != nil {
		t.Fatalf("占用端口失败: %v", err)
	}
	defer occupied.Close()
	busy := occupied.LocalAddr().(*net.UDPAddr).Port

	h := startDaemon(t, 0, func(string) string { return ruleConfig(busy, targetMAC, "lock") },
		func(o *Options) {
			// 模拟查到占用者（前后带空白，引擎应去掉）
			o.PortOwner = func(port int) string {
				if port != busy {
					return ""
				}
				return "  tester.exe (PID 1)  "
			}
		})

	// 启动时就应报告绑定失败，并带上占用者
	e, _ := h.next(t, EventError, "端口被占用时应报告错误")
	if e.Port != busy || e.Err == nil {
		t.Fatalf("失败事件应指向端口 %d: %+v", busy, e)
	}
	want := fmt.Sprintf("端口 %d 已被 tester.exe (PID 1) 占用，将自动重试", busy)
	if e.Msg != want {
		t.Fatalf("错误消息应包含占用者：得到 %q，期望 %q", e.Msg, want)
	}
	if got := h.d.PortOwner(); got != "tester.exe (PID 1)" {
		t.Fatalf("PortOwner()=%q，期望 tester.exe (PID 1)", got)
	}
	if got := h.d.Port(); got != 0 {
		t.Fatalf("被占用时不应有监听端口，得到 %d", got)
	}
	if h.d.BindError() == nil {
		t.Fatal("BindError() 应报告失败原因")
	}

	// 占用期间：至少经历两轮重试，但状态没变，不应再产生任何事件
	time.Sleep(2*relistenRetry + 2*time.Second)
	select {
	case e := <-h.events:
		t.Fatalf("端口仍被占用时不应重复发事件: %+v", e)
	default:
	}

	// 释放端口后自动恢复
	occupied.Close()
	e, _ = h.next(t, EventPort, "端口释放后没有自动恢复监听")
	if e.Port != busy {
		t.Fatalf("恢复后应监听 %d，事件为 %+v", busy, e)
	}
	if got := h.d.Port(); got != busy || h.d.BindError() != nil {
		t.Fatalf("恢复后 Port()=%d BindError()=%v，期望 %d / nil", got, h.d.BindError(), busy)
	}
	if got := h.d.PortOwner(); got != "" {
		t.Fatalf("恢复后不应再有占用者，得到 %q", got)
	}
	h.drain()
	sendTo(t, busy, magicPacket(unknownMAC))
	e, _ = h.next(t, EventPacket, "恢复后在原被占用端口上收不到包")
	if e.Port != busy {
		t.Fatalf("应在 %d 上收到包，事件为 %+v", busy, e)
	}
}
