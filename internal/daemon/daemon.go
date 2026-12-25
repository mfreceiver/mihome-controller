// Package daemon 是核心引擎：收包 → 去重 → 查配置 → 执行动作，并把过程以事件形式通知界面。
package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mfreceiver/mihome-controller/internal/config"
	"github.com/mfreceiver/mihome-controller/internal/instance"
	"github.com/mfreceiver/mihome-controller/internal/logging"
	"github.com/mfreceiver/mihome-controller/internal/runner"
	"github.com/mfreceiver/mihome-controller/internal/wol"
)

// EventKind 区分事件类型。
type EventKind int

const (
	EventPacket  EventKind = iota + 1 // 收到魔术包（Duplicate 为 true 表示被去重丢弃）
	EventAction                       // 开始执行动作
	EventDone                         // 动作执行结束（Err 为空表示成功）
	EventTraffic                      // 收到非魔术包（仅嗅探模式）
	EventPort                         // 开始监听端口（Port）
	EventError                        // 运行错误（例如端口被占用）
)

// Event 是引擎通知界面（或测试）的一条进展记录。
type Event struct {
	Time       time.Time
	Kind       EventKind
	MAC        string // 12 位大写；Packet/Action/Done
	IsLocal    bool   // 该 MAC 属于本机网卡
	Source     string // 来源 ip:port；Packet/Traffic
	Port       int    // 收到它的本地端口；Port/Error 为监听端口
	Size       int    // Traffic：数据报字节数
	Duplicate  bool   // Packet：去重窗口内的重复包
	Command    string // 匹配到的命令；未配置时为空
	Configured bool   // 收到时该 MAC 是否在规则表中
	Err        error  // Done/Error
	Msg        string // Error 的说明
}

const timeLayout = "2006-01-02 15:04:05"

const (
	maxConcurrentActions = 16 // 限制同时运行的动作数，避免异常流量下无限拉起子进程；超出的排队等待
)

// relistenRetry 是端口绑定失败（被占用等）时再次尝试的间隔；Run 的 tick 每 2 秒调用一次 applyConfig。
// 变量而非常量只是为了测试能缩短它。
var relistenRetry = 5 * time.Second

// String 返回一行人类可读的描述。
func (e Event) String() string {
	clock := e.Time.Format("15:04:05")
	name := e.MAC
	if len(name) == 12 {
		name = name[0:2] + ":" + name[2:4] + ":" + name[4:6] + ":" + name[6:8] + ":" + name[8:10] + ":" + name[10:12]
	}
	if e.IsLocal {
		name += "（本机网卡）"
	}
	switch e.Kind {
	case EventPacket:
		if e.Duplicate {
			return fmt.Sprintf("%s 收到 %s（重复包，忽略） ← %s（UDP %d）", clock, name, e.Source, e.Port)
		}
		if !e.Configured {
			return fmt.Sprintf("%s 收到 %s ← %s（UDP %d），未配置动作，忽略", clock, name, e.Source, e.Port)
		}
		return fmt.Sprintf("%s 收到 %s ← %s（UDP %d）→ %s", clock, name, e.Source, e.Port, describeCommand(e.Command))
	case EventAction:
		return fmt.Sprintf("%s 执行 %s（%s）", clock, describeCommand(e.Command), name)
	case EventDone:
		if e.Err != nil {
			return fmt.Sprintf("%s %s 执行失败: %v", clock, describeCommand(e.Command), e.Err)
		}
		return fmt.Sprintf("%s %s 执行完成（%s）", clock, describeCommand(e.Command), name)
	case EventTraffic:
		return fmt.Sprintf("%s 非魔术包 %d 字节 ← %s（UDP %d）", clock, e.Size, e.Source, e.Port)
	case EventPort:
		return fmt.Sprintf("%s 监听 UDP %d", clock, e.Port)
	case EventError:
		return fmt.Sprintf("%s %s", clock, e.Msg)
	}
	return e.Msg
}

// describeCommand 把内置动作翻译成中文，自定义命令原样显示（截断）。
func describeCommand(cmd string) string {
	if cmd == config.LockCommand {
		return "锁屏"
	}
	r := []rune(cmd)
	if len(r) > 40 {
		return string(r[:40]) + "…"
	}
	return cmd
}

// Options 是引擎的全部运行参数。
type Options struct {
	Port    int           // 覆盖配置中的监听端口（测试或命令行用）；0 表示以配置为准
	Store   *config.Store // 必填
	LogDir  string        // 日志目录；空表示只输出到控制台
	Console io.Writer     // 控制台输出；nil 表示不输出到控制台
	OnEvent func(Event)   // 事件回调；可能在任意 goroutine 中调用，不得阻塞
	// PortOwner 在端口绑定失败时调用，返回占用该端口的进程描述（如 "powershell.exe (PID 1234)"）；
	// 查不到或返回空字符串时只显示「可能被其它程序占用」。只在 Windows 上提供实现。
	PortOwner func(port int) string
}

// Daemon 持有监听器、去重表与日志，并在配置变化时自动应用。
type Daemon struct {
	opts     Options
	log      *logging.Logger
	store    *config.Store
	release  func()
	debounce *wol.Debounce
	wg       sync.WaitGroup // 正在执行（或排队等待）的动作
	sem      chan struct{}  // 同时运行的动作数上限

	mu        sync.Mutex
	listener  *wol.Listener
	bound     int       // 实际监听的端口；0 表示没有
	bindErr   error     // 最近一次绑定失败的原因；绑定成功后清空
	owner     string    // 占用端口的进程描述；绑定成功后清空
	attempted int       // 上一次尝试绑定的端口
	attemptAt time.Time // 上一次尝试的时间
	state     string    // 上次「端口 + 结果」的签名，避免周期性重试刷屏
	closed    bool
	sniff     bool
}

// New 创建日志、单实例锁与监听器；失败时返回错误（ErrAlreadyRunning 表示已有实例）。
func New(opts Options) (*Daemon, error) {
	if opts.Store == nil {
		return nil, errors.New("daemon: 必须提供配置 Store")
	}
	log, err := logging.New(opts.LogDir, opts.Store.Current().KeepDays, opts.Console)
	if err != nil {
		return nil, err
	}
	release, err := instance.Acquire("mihome-controller", opts.LogDir)
	if err != nil {
		log.Errorf("启动失败: %v", err)
		log.Close()
		return nil, err
	}
	d := &Daemon{opts: opts, log: log, store: opts.Store, release: release, debounce: wol.NewDebounce(opts.Store.Current().Debounce),
		sem: make(chan struct{}, maxConcurrentActions)}
	// 端口绑定失败不阻止启动：引擎会每 relistenRetry 重试一次，界面/日志会显示失败原因
	// （随系统启动时若端口被暂时占用，静默退出比带着错误重试更糟）。
	_ = d.applyConfig()
	if locals, err := wol.LocalMACs(); err != nil {
		log.Warnf("枚举本机网卡失败: %v", err)
	} else if len(locals) > 0 {
		log.Infof("本机网卡 MAC: %s", joinKeys(locals))
	}
	log.Infof("mihome-controller 已启动，等待米家的网络唤醒广播…")
	return d, nil
}

// Store 返回引擎使用的配置存储。
func (d *Daemon) Store() *config.Store { return d.store }

// Logger 返回引擎的日志器（文件 + 控制台）。
func (d *Daemon) Logger() *logging.Logger { return d.log }

// Port 返回当前实际监听的端口；没有监听成功时返回 0。
func (d *Daemon) Port() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.bound
}

// BindError 返回最近一次绑定失败的原因（可能为 nil）；界面据此提示「端口被占用」。
func (d *Daemon) BindError() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.bindErr
}

// PortOwner 返回占用端口的进程描述（如 "powershell.exe (PID 1234)"）；没有在失败状态或查不到时为空。
func (d *Daemon) PortOwner() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.owner
}

// Listener 返回当前监听器（可能为 nil），仅供测试与诊断使用。
func (d *Daemon) Listener() *wol.Listener {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.listener
}

// SetSniff 开关嗅探模式：开启后端口上的每个数据报都会产生事件（重复包、非魔术包也会列出），
// 便于把米家发来的 MAC 找出来加进规则。只影响事件，不影响日志与动作。
func (d *Daemon) SetSniff(on bool) {
	d.mu.Lock()
	d.sniff = on
	d.mu.Unlock()
}

// Sniff 报告嗅探模式是否开启。
func (d *Daemon) Sniff() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sniff
}

func (d *Daemon) sniffing() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sniff
}

// Close 关闭监听器、释放单实例锁并关闭日志。之后不要再调用 Run。
func (d *Daemon) Close() {
	d.mu.Lock()
	l := d.listener
	d.listener, d.bound = nil, 0
	d.closed = true
	d.mu.Unlock()
	if l != nil {
		l.Close()
	}
	if d.release != nil {
		d.release()
	}
	d.log.Close()
}

// Run 阻塞运行直到 ctx 被取消。
func (d *Daemon) Run(ctx context.Context) error {
	ticks := time.NewTicker(2 * time.Second)
	defer ticks.Stop()
	for {
		select {
		case <-ctx.Done():
			d.log.Infof("收到退出信号，mihome-controller 已停止")
			d.waitActions()
			return nil
		case pkt, ok := <-d.packets():
			if !ok {
				// 监听器已被替换或关闭：下一轮 select 会取到新监听器的通道
				continue
			}
			d.handle(ctx, pkt)
		case <-ticks.C:
			_ = d.applyConfig()
		}
	}
}

// waitActions 等待正在执行的动作结束（ctx 已取消，它们很快会返回），最多等 3 秒。
func (d *Daemon) waitActions() {
	done := make(chan struct{})
	go func() {
		d.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}
}

func (d *Daemon) packets() <-chan wol.Packet {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.listener == nil {
		return nil
	}
	return d.listener.Packets()
}

// applyConfig 把配置中的端口、去重窗口、日志保留天数应用到运行时；端口变化时重新监听。
//
// 端口绑定成功后才把它记为 bound；否则（端口被占用等）每 relistenRetry 重试一次，
// 端口释放后自动恢复，不需要重启程序。
func (d *Daemon) applyConfig() error {
	cfg := d.store.Current()
	d.debounce.SetWindow(cfg.Debounce)
	d.log.SetKeepDays(cfg.KeepDays)

	want := cfg.Port
	if d.opts.Port != 0 {
		want = d.opts.Port
	}

	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return errors.New("daemon: 已关闭")
	}
	if d.bound == want {
		d.mu.Unlock()
		return nil
	}
	// 上一次尝试的就是这个端口且没绑上：属于暂时性故障而非配置变化，节流重试
	if d.attempted == want && time.Since(d.attemptAt) < relistenRetry {
		d.mu.Unlock()
		return nil
	}
	d.attempted, d.attemptAt = want, time.Now()
	d.mu.Unlock()
	return d.relisten(want)
}

// relisten 重新绑定端口：先关旧监听器再绑新的。Windows 使用独占绑定（SO_EXCLUSIVEADDRUSE），
// 手里还拿着旧 socket 时无法再绑同一端口，所以不能「先开新的再关旧的」；切换期间的空档只有
// 一次 bind 的时间，相对于 UDP 本身的不可靠性可以忽略。
func (d *Daemon) relisten(port int) error {
	d.mu.Lock()
	old := d.listener
	d.listener, d.bound, d.bindErr, d.owner = nil, 0, nil, ""
	closed := d.closed
	d.mu.Unlock()
	if old != nil {
		old.Close()
	}
	if closed {
		return errors.New("daemon: 已关闭")
	}

	nl, err := wol.Listen(port)
	var owner string
	if err != nil && d.opts.PortOwner != nil {
		owner = strings.TrimSpace(d.opts.PortOwner(port))
	}
	return d.install(port, nl, err, owner)
}

// install 装入新的监听结果；日志与事件只在「实际监听状态」变化时产生，端口被占用时的周期性重试不会刷屏。
func (d *Daemon) install(port int, nl *wol.Listener, err error, owner string) error {
	signature := fmt.Sprintf("%d:ok", port)
	if err != nil {
		signature = fmt.Sprintf("%d:fail:%s", port, owner)
	}

	d.mu.Lock()
	changed := signature != d.state
	d.state = signature
	if d.closed {
		d.mu.Unlock()
		if nl != nil {
			nl.Close()
		}
		return errors.New("daemon: 已关闭")
	}
	if err == nil {
		d.listener, d.bound = nl, port
	} else {
		d.bindErr, d.owner = err, owner
	}
	d.mu.Unlock()

	if !changed {
		return nil
	}
	if err != nil {
		var msg string
		if owner != "" {
			d.log.Errorf("端口 %d 已被 %s 占用，无法监听（将自动重试）: %v", port, owner, err)
			msg = fmt.Sprintf("端口 %d 已被 %s 占用，将自动重试", port, owner)
		} else {
			d.log.Errorf("端口 %d 无法监听: %v（将自动重试）", port, err)
			msg = fmt.Sprintf("端口 %d 无法监听（可能被其它程序占用），将自动重试", port)
		}
		d.emit(Event{Time: time.Now(), Kind: EventError, Port: port, Err: err, Msg: msg})
		return fmt.Errorf("监听端口 %d 失败: %w", port, err)
	}
	d.log.Infof("正在监听 UDP 端口: %d", port)
	d.emit(Event{Time: time.Now(), Kind: EventPort, Port: port, Msg: fmt.Sprintf("监听 UDP %d", port)})
	return nil
}

// handle 处理一个数据报：
// 1. 非魔术包：只在嗅探模式下通知界面；2. 去重；3. 先按 MAC 查规则，没有再按「本机网卡」规则；
// 4. 未配置只记录日志；5. 后台执行动作。
func (d *Daemon) handle(ctx context.Context, pkt wol.Packet) {
	now := time.Now()
	src := ""
	if pkt.Source != nil {
		src = pkt.Source.String()
	}
	if !pkt.Magic() {
		if d.sniffing() {
			d.emit(Event{Time: now, Kind: EventTraffic, Source: src, Port: pkt.Port, Size: pkt.Size})
		}
		return
	}

	cfg := d.store.Current()
	key := wol.FormatMAC(pkt.MAC)
	locals, _ := wol.LocalMACs()
	_, isLocal := locals[key]
	cmd, ok := cfg.CommandFor(key)
	if !ok && isLocal {
		cmd, ok = cfg.CommandFor(config.LocalMAC)
	}

	d.log.Infof("-------- %s --------", now.Format(timeLayout))
	d.log.Infof("[MAC地址] %s  来源 %s  端口 %d", key, src, pkt.Port)
	if !d.debounce.Allow(key, now) {
		d.log.Infof("%s 内的重复包，忽略", d.debounce.Window())
		if d.sniffing() {
			d.emit(Event{Time: now, Kind: EventPacket, MAC: key, IsLocal: isLocal, Source: src, Port: pkt.Port, Command: cmd, Configured: ok, Duplicate: true})
		}
		return
	}

	e := Event{Time: now, Kind: EventPacket, MAC: key, IsLocal: isLocal, Source: src, Port: pkt.Port, Command: cmd, Configured: ok}
	d.emit(e)
	if !ok {
		if isLocal {
			d.log.Infof("该 MAC 为本机网卡，但配置中没有 %s 规则，忽略", config.LocalMAC)
		} else {
			d.log.Infof("未在配置文件中找到此 MAC：%s 对应的动作，忽略", key)
		}
		return
	}
	// 日志只记录脱敏摘要（动作类型与长度），不写命令本身：命令里可能带密码、token 等参数
	d.log.Infof("匹配: %s → %s", key, runner.Summary(cmd))
	e.Kind = EventAction
	d.emit(e)

	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		d.sem <- struct{}{} // 限制同时运行的动作数，超出的排队
		defer func() { <-d.sem }()
		// 动作是异步执行的，日志里带上 MAC，避免与后续数据包的日志混在一起分不清
		err := runner.Run(ctx, cmd, cfg.Timeout, taggedLogger{Interface: d.log, tag: "[" + key + "]"})
		e.Kind, e.Time, e.Err = EventDone, time.Now(), err
		d.emit(e)
	}()
}

// taggedLogger 给每条日志加上前缀，用来标记它属于哪个动作。
type taggedLogger struct {
	logging.Interface
	tag string
}

func (l taggedLogger) Infof(format string, args ...any) {
	l.Interface.Infof("%s "+format, append([]any{l.tag}, args...)...)
}
func (l taggedLogger) Warnf(format string, args ...any) {
	l.Interface.Warnf("%s "+format, append([]any{l.tag}, args...)...)
}
func (l taggedLogger) Errorf(format string, args ...any) {
	l.Interface.Errorf("%s "+format, append([]any{l.tag}, args...)...)
}

func (d *Daemon) emit(e Event) {
	if d.opts.OnEvent != nil {
		d.opts.OnEvent(e)
	}
}

func joinKeys(m map[string]net.HardwareAddr) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, ", ")
}
