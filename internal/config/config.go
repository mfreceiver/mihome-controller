// Package config 管理 MacActionConfig.json：监听端口、去重/超时参数以及「MAC → 动作」规则表，
// 并在文件变化时自动重新加载。
//
// 当前格式：
//
//	{
//	  "listenPort": 7,
//	  "debounceMs": 1000,
//	  "timeoutSec": 30,
//	  "logKeepDays": 30,
//	  "actions": [
//	    {"mac": "AA:BB:CC:DD:EE:01", "action": "lock"},
//	    {"mac": "local", "action": "lock"}
//	  ]
//	}
//
// 兼容扁平的旧格式 {"AABBCCDDEE01": "...", "LocalMacAction": "..."}，读入时自动转换。
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/mfreceiver/mihome-controller/internal/logging"
	"github.com/mfreceiver/mihome-controller/internal/runner"
	"github.com/mfreceiver/mihome-controller/internal/wol"
)

// LocalMAC 是规则里表示「本机任意网卡」的保留值（对应旧格式的 LocalMacAction）。
const LocalMAC = "local"

// LockCommand 是内置动作：锁定当前桌面（等价于 Win+L），不需要启动任何子进程。
const LockCommand = "lock"

const (
	defaultDebounce = time.Second
	defaultTimeout  = 30 * time.Second
	defaultKeepDays = 30

	maxDuration    = 24 * time.Hour // 去重窗口与命令超时的上限
	maxDebounceMs  = 24 * 60 * 60 * 1000
	maxTimeoutSec  = 24 * 60 * 60
	maxKeepDays    = 3650
	maxActionRunes = 8000
)

// DefaultPort 是未配置时的监听端口。米家设备实际发到哪个端口并不固定，
// 收不到时可在「嗅探」页观察后改成 9（WoL 的另一个常用端口）。
const DefaultPort = 7

// Action 是一条规则：收到 MAC 为该值的魔术包时执行 Action。
type Action struct {
	MAC    string `json:"mac"`    // 规范化为 AA:BB:CC:DD:EE:FF，或 LocalMAC
	Action string `json:"action"` // LockCommand 或自定义 PowerShell 命令
}

// Config 是已规范化的配置；字段只读，修改请走 Store.Save。
type Config struct {
	Port     int           // 监听的 UDP 端口
	Debounce time.Duration // 同一 MAC 在该时间内的重复包忽略
	Timeout  time.Duration // 单条动作的最长执行时间
	KeepDays int           // 日志保留天数；0 表示不清理
	Actions  []Action      // 与文件中的顺序一致

	Warnings []string          // 加载时发现但不影响使用的问题（例如旧格式里跳过的键），不写入文件
	index    map[string]string // 12 位大写 MAC 或 LocalMAC → 命令
}

// Key 返回规则在查找表里的键（12 位大写 MAC 或 local）。
func (a Action) Key() string {
	if a.MAC == LocalMAC {
		return LocalMAC
	}
	return wol.NormalizeMAC(a.MAC)
}

// CommandFor 按 12 位大写 MAC（或 LocalMAC）查找命令。
func (c *Config) CommandFor(key string) (cmd string, ok bool) {
	cmd, ok = c.index[key]
	return cmd, ok
}

// Clone 返回一份可修改的副本。
func (c *Config) Clone() *Config {
	cp := *c
	cp.Actions = append([]Action(nil), c.Actions...)
	cp.index = nil
	return &cp
}

// Default 返回默认配置：端口 7、去重 1 秒、超时 30 秒、日志保留 30 天，本机网卡 → 锁屏。
func Default() *Config {
	c, err := finalize(&Config{
		Port:     DefaultPort,
		Debounce: defaultDebounce,
		Timeout:  defaultTimeout,
		KeepDays: defaultKeepDays,
		Actions:  []Action{{MAC: LocalMAC, Action: LockCommand}},
	})
	if err != nil {
		panic(err)
	}
	return c
}

// fileConfig 是磁盘上的 JSON 形状；指针字段用来区分「没写」与「写了 0」。
type fileConfig struct {
	Port        *int     `json:"listenPort"`
	DebounceMs  *int     `json:"debounceMs"`
	TimeoutSec  *int     `json:"timeoutSec"`
	LogKeepDays *int     `json:"logKeepDays"`
	Actions     []Action `json:"actions"`
}

func (c *Config) toFile() fileConfig {
	d, t, k := int(c.Debounce/time.Millisecond), int(c.Timeout/time.Second), c.KeepDays
	return fileConfig{
		Port:        &c.Port,
		DebounceMs:  &d,
		TimeoutSec:  &t,
		LogKeepDays: &k,
		Actions:     append([]Action(nil), c.Actions...),
	}
}

// Parse 解析配置文件内容（自动识别新旧两种格式）。
func Parse(raw []byte) (*Config, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("配置文件为空")
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &probe); err != nil {
		return nil, fmt.Errorf("解析配置 JSON 失败: %w", err)
	}
	if probe == nil {
		return nil, fmt.Errorf("配置内容不是 JSON 对象（只写了 null？）")
	}
	if len(probe) == 0 {
		return finalize(&Config{
			Port:     DefaultPort,
			Debounce: defaultDebounce,
			Timeout:  defaultTimeout,
			KeepDays: defaultKeepDays,
		})
	}

	// 旧版扁平格式：所有值都是字符串，且至少有一个键是 MAC 或 LocalMacAction
	legacy := true
	hasKey := false
	for k, v := range probe {
		if len(v) == 0 || v[0] != '"' {
			legacy = false
			break
		}
		if strings.EqualFold(k, "LocalMacAction") || wol.NormalizeMAC(k) != "" {
			hasKey = true
		}
	}
	if legacy && !hasKey {
		legacy = false
	}
	if legacy {
		var m map[string]string
		if err := json.Unmarshal(trimmed, &m); err != nil {
			return nil, fmt.Errorf("解析配置 JSON 失败: %w", err)
		}
		return FromLegacy(m), nil
	}

	// 新格式：不允许未知字段，避免把旧版写法的规则悄悄丢掉
	for k := range probe {
		switch k {
		case "listenPort", "debounceMs", "timeoutSec", "logKeepDays", "actions":
		default:
			return nil, fmt.Errorf("无法识别字段 %q：新格式只接受 listenPort、debounceMs、timeoutSec、logKeepDays、actions，"+
				"且不能与旧版的 \"MAC\": \"命令\" 写法混用", k)
		}
	}

	var fc fileConfig
	if err := json.Unmarshal(trimmed, &fc); err != nil {
		return nil, fmt.Errorf("解析配置 JSON 失败: %w", err)
	}
	c := &Config{Debounce: defaultDebounce, Timeout: defaultTimeout, KeepDays: defaultKeepDays, Port: DefaultPort}
	if fc.Port != nil {
		if *fc.Port < 1 || *fc.Port > 65535 {
			return nil, fmt.Errorf("listenPort 必须在 1-65535 之间")
		}
		c.Port = *fc.Port
	}
	if fc.DebounceMs != nil {
		if *fc.DebounceMs < 0 || *fc.DebounceMs > maxDebounceMs {
			return nil, fmt.Errorf("debounceMs 必须在 0-%d 之间（毫秒）", maxDebounceMs)
		}
		c.Debounce = time.Duration(*fc.DebounceMs) * time.Millisecond
	}
	if fc.TimeoutSec != nil {
		if *fc.TimeoutSec <= 0 || *fc.TimeoutSec > maxTimeoutSec {
			return nil, fmt.Errorf("timeoutSec 必须在 1-%d 之间（秒）", maxTimeoutSec)
		}
		c.Timeout = time.Duration(*fc.TimeoutSec) * time.Second
	}
	if fc.LogKeepDays != nil {
		if *fc.LogKeepDays < 0 || *fc.LogKeepDays > maxKeepDays {
			return nil, fmt.Errorf("logKeepDays 必须在 0-%d 之间（天，0 表示不清理）", maxKeepDays)
		}
		c.KeepDays = *fc.LogKeepDays
	}
	c.Actions = fc.Actions
	return finalize(c)
}

// FromLegacy 把旧版扁平映射 {"MAC": "命令", "LocalMacAction": "命令"} 转换为当前格式。
// 旧文件里可能有非法键或重复的 MAC：能转换的都保留，转换不了的跳过并记进 Warnings，
// 不会因为一条坏规则让整个文件退回默认配置。
func FromLegacy(m map[string]string) *Config {
	c := &Config{
		Port:     DefaultPort,
		Debounce: defaultDebounce,
		Timeout:  defaultTimeout,
		KeepDays: defaultKeepDays,
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	seen := make(map[string]bool, len(m))
	for _, k := range keys {
		action := strings.TrimSpace(m[k])
		if action == "" {
			c.Warnings = append(c.Warnings, fmt.Sprintf("旧配置 %q 的动作为空，已跳过", k))
			continue
		}
		mac := strings.TrimSpace(k)
		if strings.EqualFold(mac, "LocalMacAction") {
			mac = LocalMAC
		} else if wol.NormalizeMAC(mac) == "" {
			c.Warnings = append(c.Warnings, fmt.Sprintf("旧配置的键 %q 不是 MAC 地址，已跳过", k))
			continue
		}
		rule, key, err := NormalizeRule(mac, action)
		if err != nil {
			c.Warnings = append(c.Warnings, fmt.Sprintf("旧配置 %q 无法使用（%v），已跳过", k, err))
			continue
		}
		if seen[key] {
			c.Warnings = append(c.Warnings, fmt.Sprintf("旧配置里 MAC %s 重复，只保留第一条", rule.MAC))
			continue
		}
		seen[key] = true
		c.Actions = append(c.Actions, rule)
	}
	out, err := finalize(c)
	if err != nil {
		// 到这里只可能是时长/端口等固定默认值出错，实际上不会发生
		panic(fmt.Sprintf("config: 默认参数不合法: %v", err))
	}
	return out
}

// finalize 校验并规范化一份配置：MAC 写法统一、端口与时长范围，并建立查找表。
func finalize(c *Config) (*Config, error) {
	out := &Config{Debounce: c.Debounce, Timeout: c.Timeout, KeepDays: c.KeepDays, Warnings: c.Warnings}

	if c.Port == 0 {
		c.Port = DefaultPort
	}
	if c.Port < 1 || c.Port > 65535 {
		return nil, fmt.Errorf("监听端口 %d 超出范围（1-65535）", c.Port)
	}
	out.Port = c.Port
	if c.Debounce < 0 {
		return nil, fmt.Errorf("去重窗口不能为负数")
	}
	if c.Debounce > maxDuration {
		return nil, fmt.Errorf("去重窗口不能超过 24 小时")
	}
	if c.Debounce == 0 {
		out.Debounce = defaultDebounce
	}
	if c.Timeout <= 0 {
		return nil, fmt.Errorf("命令超时必须大于 0")
	}
	if c.Timeout > maxDuration {
		return nil, fmt.Errorf("命令超时不能超过 24 小时")
	}
	if c.KeepDays < 0 {
		return nil, fmt.Errorf("日志保留天数不能为负数")
	}
	if c.KeepDays > maxKeepDays {
		return nil, fmt.Errorf("日志保留天数不能超过 %d", maxKeepDays)
	}

	out.index = make(map[string]string, len(c.Actions))
	for i, a := range c.Actions {
		rule, key, err := NormalizeRule(a.MAC, a.Action)
		if err != nil {
			return nil, fmt.Errorf("第 %d 条规则的%s", i+1, err)
		}
		if _, dup := out.index[key]; dup {
			return nil, fmt.Errorf("规则中 MAC %s 重复", rule.MAC)
		}
		out.index[key] = rule.Action
		out.Actions = append(out.Actions, rule)
	}
	return out, nil
}

// NormalizeRule 校验并规范化一条规则：MAC 写法容错（冒号/横线/大小写），local 表示本机网卡，
// 动作去首尾空白且不能含控制字符（否则送进界面控件会出问题）。返回规范化后的规则及其查找键
// （12 位大写 MAC 或 local）。错误信息以 "MAC …" 或 "动作 …" 开头，便于调用方加上序号。
func NormalizeRule(mac, action string) (rule Action, key string, err error) {
	rule.Action = strings.TrimSpace(action)
	if rule.Action == "" {
		return Action{}, "", fmt.Errorf("动作 为空")
	}
	if n := utf8.RuneCountInString(rule.Action); n > maxActionRunes {
		return Action{}, "", fmt.Errorf("动作 过长（%d 个字符，上限 %d）", n, maxActionRunes)
	}
	for _, r := range rule.Action {
		if (r < 0x20 && r != '\t' && r != '\n' && r != '\r') || r == 0x7f {
			return Action{}, "", fmt.Errorf("动作 含有控制字符（U+%04X）", r)
		}
	}
	mac = strings.TrimSpace(mac)
	if mac == "" || strings.EqualFold(mac, LocalMAC) || strings.EqualFold(mac, "LocalMacAction") {
		return Action{MAC: LocalMAC, Action: rule.Action}, LocalMAC, nil
	}
	key = wol.NormalizeMAC(mac)
	if key == "" {
		return Action{}, "", fmt.Errorf("MAC %q 不是合法的 MAC 地址（也可填 local 表示本机网卡）", mac)
	}
	rule.MAC = prettyKey(key)
	return rule, key, nil
}

// ErrRuleChanged 表示界面正在编辑的规则在保存前已被外部修改或删除（例如用户手改了配置文件）。
var ErrRuleChanged = errors.New("这条规则在编辑期间已被修改或删除，请重新选择后再保存")

// Load 读取并校验配置文件。
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取配置文件失败: %w", err)
	}
	c, err := Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return c, nil
}

// prettyKey 把 12 位大写 MAC 转成 AA:BB:CC:DD:EE:FF。
func prettyKey(key string) string {
	var b strings.Builder
	for i := 0; i+1 < len(key); i += 2 {
		if i > 0 {
			b.WriteByte(':')
		}
		b.WriteString(key[i : i+2])
	}
	return b.String()
}

// Save 校验并把配置写到 path（先写临时文件再替换，避免写坏），返回规范化后的配置。
func Save(path string, c *Config) (*Config, error) {
	c, err := finalize(c)
	if err != nil {
		return nil, err
	}
	data, err := json.MarshalIndent(c.toFile(), "", "  ")
	if err != nil {
		return nil, fmt.Errorf("序列化配置失败: %w", err)
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".MacActionConfig-*.tmp")
	if err != nil {
		return nil, fmt.Errorf("创建临时文件失败: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return nil, fmt.Errorf("写入配置失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return nil, fmt.Errorf("写入配置失败: %w", err)
	}
	if err := os.Chmod(tmpName, 0o644); err != nil && !os.IsPermission(err) {
		return nil, fmt.Errorf("设置配置文件权限失败: %w", err)
	}
	if err := replaceFile(tmpName, path); err != nil {
		return nil, err
	}
	return c, nil
}

// replaceFile 用临时文件替换配置文件。Windows 上文件被别的程序（编辑器、同步工具）打开时替换会失败，
// 稍等后重试几次仍然失败才报错。
func replaceFile(tmpName, path string) error {
	var err error
	for i, delay := range []time.Duration{0, 50 * time.Millisecond, 150 * time.Millisecond, 300 * time.Millisecond} {
		if delay > 0 {
			time.Sleep(delay)
		}
		if err = os.Rename(tmpName, path); err == nil {
			return nil
		}
		if i == 0 && !errors.Is(err, os.ErrPermission) && !isSharingViolation(err) {
			break // 不是「被占用」类错误，重试没有意义
		}
	}
	return fmt.Errorf("替换配置文件失败（文件可能正被其它程序打开，请关闭后重试）: %w", err)
}

// Store 持有当前配置，并在文件变化后自动重新加载；重新加载失败时继续使用上一份成功的配置。
type Store struct {
	path string
	log  logging.Interface

	mu   sync.Mutex
	cfg  *Config
	mod  time.Time
	size int64
}

// Open 立即加载一次配置。文件不存在时写出默认配置；格式错误时记录警告并以默认配置运行，
// 之后文件修正会自动加载。log 可为 nil（稍后用 SetLogger 补上）。
func Open(path string, log logging.Interface) *Store {
	if log == nil {
		log = discardLogger{}
	}
	s := &Store{path: path, log: log, cfg: Default(), size: -1}
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			s.writeDefault()
			return s
		}
		log.Warnf("无法访问配置文件 %s: %v（使用默认配置）", path, err)
		return s
	}
	if err := s.reload(info, true); err != nil {
		log.Warnf("%v（使用默认配置继续运行）", err)
	}
	return s
}

type discardLogger struct{}

func (discardLogger) Infof(string, ...any)  {}
func (discardLogger) Warnf(string, ...any)  {}
func (discardLogger) Errorf(string, ...any) {}

// SetLogger 替换用于记录配置变更的日志器（例如界面程序在引擎创建后再接上文件日志）。
func (s *Store) SetLogger(log logging.Interface) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if log != nil {
		s.log = log
	}
}

func (s *Store) writeDefault() {
	c, err := Save(s.path, s.cfg)
	if err != nil {
		s.log.Warnf("找不到配置文件 %s，且写出默认配置失败: %v", s.path, err)
		return
	}
	s.cfg = c
	s.record(os.Stat(s.path))
	s.log.Infof("未找到配置文件，已生成默认配置: %s", s.path)
}

// Path 返回配置文件路径。
func (s *Store) Path() string { return s.path }

// Current 返回当前配置；若文件在上次加载后被修改，会先重新加载。
func (s *Store) Current() *Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.currentLocked()
}

// currentLocked 读取磁盘上的最新状态；调用方必须持有 s.mu。
func (s *Store) currentLocked() *Config {
	if info, err := os.Stat(s.path); err == nil && (info.ModTime() != s.mod || info.Size() != s.size) {
		_ = s.reload(info, false)
	}
	return s.cfg
}

// Save 校验并保存一份新配置，同时立即生效。
func (s *Store) Save(c *Config) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked(c)
}

// Update 在当前配置上做修改并保存；fn 返回错误时不保存。
// 修改前会先检查文件是否被外部改过，避免用旧的缓存覆盖用户手改的内容。
func (s *Store) Update(fn func(c *Config) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.currentLocked().Clone()
	if err := fn(c); err != nil {
		return err
	}
	return s.saveLocked(c)
}

func (s *Store) saveLocked(c *Config) error {
	c, err := Save(s.path, c)
	if err != nil {
		return err
	}
	s.cfg = c
	s.record(os.Stat(s.path))
	s.log.Infof("配置已保存: %s", s.path)
	s.describe(c)
	return nil
}

func (s *Store) record(info os.FileInfo, err error) {
	if err != nil || info == nil {
		return
	}
	s.mod, s.size = info.ModTime(), info.Size()
}

func (s *Store) reload(info os.FileInfo, first bool) error {
	c, err := Load(s.path)
	// 无论成败都记下文件状态：失败的文件在下次修改前不再反复重试
	s.mod, s.size = info.ModTime(), info.Size()
	if err != nil {
		if first {
			return err
		}
		s.log.Errorf("%v（继续使用上一份配置）", err)
		return err
	}
	s.cfg = c
	if first {
		s.log.Infof("已从 %s 读取到以下配置：", s.path)
	} else {
		s.log.Infof("检测到配置文件变化，已重新加载：")
	}
	s.describe(c)
	for _, w := range c.Warnings {
		s.log.Warnf("  %s", w)
	}
	return nil
}

// describe 把配置摘要写进日志。动作只写脱敏摘要（类型与长度）：自定义命令里可能带密码、token 等参数。
func (s *Store) describe(c *Config) {
	s.log.Infof("  监听端口 %d  去重 %s  超时 %s  日志保留 %d 天",
		c.Port, c.Debounce, c.Timeout, c.KeepDays)
	for _, a := range c.Actions {
		s.log.Infof("  %s => %s", a.MAC, runner.Summary(a.Action))
	}
}
