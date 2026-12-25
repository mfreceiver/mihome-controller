// Package app 把配置、引擎、开机自启与端口占用查询整合成界面使用的「模型」；
// Windows 下还提供托盘窗体界面（ui_windows.go）。
package app

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mfreceiver/mihome-controller/internal/autostart"
	"github.com/mfreceiver/mihome-controller/internal/config"
	"github.com/mfreceiver/mihome-controller/internal/daemon"
	"github.com/mfreceiver/mihome-controller/internal/runner"
)

// Autostarter 是「随系统启动」开关的实现（Windows 为当前用户的注册表启动项）。
type Autostarter interface {
	Enabled() (bool, error)
	Set(enabled bool) error
}

// Recent 是「嗅探」列表里的一行。
type Recent struct {
	Time       time.Time
	Text       string // 人类可读的一行（来自 Event.String）
	MAC        string // 12 位大写；只有收到魔术包的事件才有
	Configured bool   // 收到时是否已在规则表中
}

const maxRecent = 200

// Model 是界面与配置之间的桥梁：所有写入都经过 Store 落盘，所有读取都返回副本，
// 因此可以在任意 goroutine 调用；订阅者回调在调用 Record 的 goroutine 中执行。
type Model struct {
	store  *config.Store
	auto   Autostarter
	logDir string

	mu        sync.Mutex
	recent    []Recent
	listeners map[int]func()
	nextID    int
}

// New 创建模型。auto 可为 nil（视为不支持开机自启）。
func New(store *config.Store, auto Autostarter, logDir string) *Model {
	return &Model{store: store, auto: auto, logDir: logDir, listeners: map[int]func(){}}
}

// EngineOptions 是创建引擎所需的参数。
type EngineOptions struct {
	ConfigPath string
	LogDir     string                // 日志目录；空表示只输出到控制台
	Port       int                   // 覆盖配置中的监听端口；0 表示以配置为准
	Console    io.Writer             // 控制台输出；nil 表示不输出到控制台
	PortOwner  func(port int) string // 端口绑定失败时查询占用者；nil 表示不查询
}

// Start 打开配置并创建引擎（尚未运行）。已有实例在运行时返回 instance.ErrAlreadyRunning。
// 引擎事件会自动送入返回的模型；调用方负责 d.Run(ctx) 与 d.Close()。
func Start(opts EngineOptions) (*Model, *daemon.Daemon, error) {
	store := config.Open(opts.ConfigPath, nil)
	var m *Model
	d, err := daemon.New(daemon.Options{
		Port:      opts.Port,
		Store:     store,
		LogDir:    opts.LogDir,
		Console:   opts.Console,
		PortOwner: opts.PortOwner,
		OnEvent: func(e daemon.Event) {
			if m != nil {
				m.Record(e)
			}
		},
	})
	if err != nil {
		return nil, nil, err
	}
	store.SetLogger(d.Logger())
	m = New(store, systemAutostart{}, opts.LogDir)
	if err := autostart.Refresh(); err != nil {
		d.Logger().Warnf("刷新开机自启项失败: %v", err)
	}
	return m, d, nil
}

// systemAutostart 把包级开关适配成 Autostarter 接口。
type systemAutostart struct{}

func (systemAutostart) Enabled() (bool, error) { return autostart.Enabled() }
func (systemAutostart) Set(on bool) error      { return autostart.Set(on) }

// Config 返回当前配置。返回值是 Store 内部快照，调用方不得修改。
func (m *Model) Config() *config.Config { return m.store.Current() }

// Store 返回底层配置存储。
func (m *Model) Store() *config.Store { return m.store }

// LogDir 返回日志目录（空表示不写文件）。
func (m *Model) LogDir() string { return m.logDir }

// Record 由引擎回调（可能在任意 goroutine）：记录事件并通知订阅者。
func (m *Model) Record(e daemon.Event) {
	r := Recent{Time: e.Time, Text: e.String(), MAC: e.MAC, Configured: e.Configured}
	if e.Kind != daemon.EventPacket {
		r.MAC = ""
	}
	m.mu.Lock()
	m.recent = append([]Recent{r}, m.recent...)
	if len(m.recent) > maxRecent {
		m.recent = m.recent[:maxRecent]
	}
	ls := make([]func(), 0, len(m.listeners))
	for _, fn := range m.listeners {
		ls = append(ls, fn)
	}
	m.mu.Unlock()
	for _, fn := range ls {
		fn()
	}
}

// Recent 返回最近事件（新的在前）。
func (m *Model) Recent() []Recent {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Recent(nil), m.recent...)
}

// Subscribe 登记事件到达时的回调，返回取消函数。回调在 Record 的调用方 goroutine 中执行。
func (m *Model) Subscribe(fn func()) (cancel func()) {
	m.mu.Lock()
	id := m.nextID
	m.nextID++
	m.listeners[id] = fn
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		delete(m.listeners, id)
		m.mu.Unlock()
	}
}

// Rules 返回规则表副本。
func (m *Model) Rules() []config.Action {
	return m.store.Current().Clone().Actions
}

// UpsertRule 新增或修改一条规则：按规范化后的 MAC 查重，已有则原位替换，否则追加。
func (m *Model) UpsertRule(mac, action string) (config.Action, error) {
	rule, key, err := config.NormalizeRule(mac, action)
	if err != nil {
		return config.Action{}, err
	}
	err = m.store.Update(func(c *config.Config) error {
		for i, a := range c.Actions {
			if a.Key() == key {
				c.Actions[i] = rule
				return nil
			}
		}
		c.Actions = append(c.Actions, rule)
		return nil
	})
	if err != nil {
		return config.Action{}, err
	}
	return rule, nil
}

// ReplaceRule 用新内容替换正在编辑的规则。old 是编辑开始时的原规则（old.MAC 为空表示新建）：
// 原规则在这期间被外部删除或改动时返回 config.ErrRuleChanged，不会覆盖别人的修改。
func (m *Model) ReplaceRule(old config.Action, mac, action string) (config.Action, error) {
	if old.MAC == "" {
		return m.UpsertRule(mac, action)
	}
	rule, key, err := config.NormalizeRule(mac, action)
	if err != nil {
		return config.Action{}, err
	}
	oldKey := old.Key()
	err = m.store.Update(func(c *config.Config) error {
		oldIdx := -1
		for i, a := range c.Actions {
			if k := a.Key(); k == oldKey {
				oldIdx = i
			} else if k == key {
				return fmt.Errorf("MAC %s 已经有一条规则了，请直接修改那一条", PrettyMAC(key))
			}
		}
		if oldIdx < 0 || c.Actions[oldIdx].Action != old.Action {
			return config.ErrRuleChanged
		}
		c.Actions[oldIdx] = rule
		return nil
	})
	if err != nil {
		return config.Action{}, err
	}
	return rule, nil
}

// DeleteRule 删除指定 MAC 的规则（mac 可为任何容错写法或 local）。
func (m *Model) DeleteRule(mac string) error {
	rule, key, err := config.NormalizeRule(mac, config.LockCommand)
	if err != nil {
		return err
	}
	return m.store.Update(func(c *config.Config) error {
		for i, a := range c.Actions {
			if a.Key() == key {
				c.Actions = append(c.Actions[:i], c.Actions[i+1:]...)
				return nil
			}
		}
		return fmt.Errorf("没有 MAC %s 的规则", rule.MAC)
	})
}

// Settings 是设置页里的参数。
type Settings struct {
	Port     int
	Debounce time.Duration
	Timeout  time.Duration
	KeepDays int
}

// SaveSettings 保存端口、去重窗口、超时与日志保留天数。
func (m *Model) SaveSettings(s Settings) error {
	return m.store.Update(func(c *config.Config) error {
		c.Port = s.Port
		c.Debounce = s.Debounce
		c.Timeout = s.Timeout
		c.KeepDays = s.KeepDays
		return nil
	})
}

// Autostart 报告是否已设置随系统启动；不支持时返回 false。
func (m *Model) Autostart() (bool, error) {
	if m.auto == nil {
		return false, nil
	}
	return m.auto.Enabled()
}

// SetAutostart 设置随系统启动。
func (m *Model) SetAutostart(on bool) error {
	if m.auto == nil {
		return errors.New("当前系统不支持设置开机自启")
	}
	return m.auto.Set(on)
}

// StatusText 返回状态栏文字：监听端口、规则数，以及绑定失败正在重试的端口。
// listening 是实际监听的端口（0 表示没有）；bindFailed 为 true 表示 want 端口绑定失败正在重试，
// owner 非空时是占用端口的进程描述（如 "powershell.exe (PID 1234)"）。
func (m *Model) StatusText(listening, want int, bindFailed bool, owner string) string {
	n := len(m.store.Current().Actions)
	var b strings.Builder
	if listening > 0 {
		fmt.Fprintf(&b, "监听 UDP %d", listening)
	} else {
		b.WriteString("未在监听任何端口")
	}
	fmt.Fprintf(&b, " · 规则 %d 条", n)
	if bindFailed {
		if owner != "" {
			fmt.Fprintf(&b, " · 端口 %d 被 %s 占用，正在重试", want, owner)
		} else {
			fmt.Fprintf(&b, " · 端口 %d 无法绑定（可能被其它程序占用），正在重试", want)
		}
	}
	return b.String()
}

// ClearRecent 清空最近事件列表并通知订阅者。
func (m *Model) ClearRecent() {
	m.mu.Lock()
	m.recent = nil
	ls := make([]func(), 0, len(m.listeners))
	for _, fn := range m.listeners {
		ls = append(ls, fn)
	}
	m.mu.Unlock()
	for _, fn := range ls {
		fn()
	}
}

// PrettyMAC 把 12 位无分隔的 MAC 转成带冒号的大写形式；长度不是 12 时原样返回。
func PrettyMAC(key string) string {
	if len(key) != 12 {
		return key
	}
	parts := make([]string, 6)
	for i := range parts {
		parts[i] = key[i*2 : i*2+2]
	}
	return strings.ToUpper(strings.Join(parts, ":"))
}

// RuleText 返回规则在列表里的显示文字。
func RuleText(a config.Action) string {
	name := a.MAC
	if a.MAC == config.LocalMAC {
		name = "本机网卡（local）"
	}
	return fmt.Sprintf("%s  →  %s", name, ActionText(a.Action))
}

// ActionText 返回动作的显示文字。
func ActionText(action string) string {
	if action == config.LockCommand {
		return "锁屏"
	}
	return action
}

// RuleLogText 返回写进日志的规则摘要：MAC 保留（日志靠它区分规则），动作只给脱敏摘要，
// 因为自定义命令里可能带密码、token 等参数。
func RuleLogText(a config.Action) string {
	return fmt.Sprintf("%s => %s", a.MAC, runner.Summary(a.Action))
}

// ParsePortText 解析设置页的端口输入，要求 1-65535 的整数。
func ParsePortText(s string) (int, error) {
	n, err := parseUint(s)
	if err != nil || n < 1 || n > 65535 {
		return 0, errors.New("监听端口必须是 1-65535 之间的整数")
	}
	return int(n), nil
}

// ParseMilliseconds 解析毫秒数（必须大于 0，不超过 24 小时）。
func ParseMilliseconds(s string) (time.Duration, error) {
	n, err := parseUint(s)
	if err != nil || n <= 0 {
		return 0, errors.New("去重时间必须是大于 0 的整数（毫秒）")
	}
	if n > 86_400_000 {
		return 0, errors.New("去重时间不能超过 24 小时")
	}
	return time.Duration(n) * time.Millisecond, nil
}

// ParseSeconds 解析秒数（必须大于 0，不超过 24 小时）。
func ParseSeconds(s string) (time.Duration, error) {
	n, err := parseUint(s)
	if err != nil || n <= 0 {
		return 0, errors.New("超时时间必须是大于 0 的整数（秒）")
	}
	if n > 86_400 {
		return 0, errors.New("超时时间不能超过 24 小时")
	}
	return time.Duration(n) * time.Second, nil
}

// ParseDays 解析天数（允许 0，表示不清理；上限 3650）。
func ParseDays(s string) (int, error) {
	n, err := parseUint(s)
	if err != nil {
		return 0, errors.New("日志保留天数必须是不小于 0 的整数（0 表示不清理）")
	}
	if n > 3650 {
		return 0, errors.New("日志保留天数不能超过 3650")
	}
	return int(n), nil
}

func parseUint(s string) (int64, error) {
	n, err := strconv.ParseUint(strings.TrimSpace(s), 10, 64)
	return int64(n), err
}
