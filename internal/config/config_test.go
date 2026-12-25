package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// bufLogger 把日志收进内存，供断言。
type bufLogger struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *bufLogger) logf(f string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Fprintf(&l.b, f+"\n", a...)
}
func (l *bufLogger) Infof(f string, a ...any)  { l.logf(f, a...) }
func (l *bufLogger) Warnf(f string, a ...any)  { l.logf(f, a...) }
func (l *bufLogger) Errorf(f string, a ...any) { l.logf(f, a...) }

func (l *bufLogger) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDefault(t *testing.T) {
	c := Default()
	if c.Port != DefaultPort {
		t.Errorf("默认端口 = %d", c.Port)
	}
	if c.Debounce != time.Second || c.Timeout != 30*time.Second || c.KeepDays != 30 {
		t.Errorf("默认参数不对: %v %v %v", c.Debounce, c.Timeout, c.KeepDays)
	}
	if cmd, ok := c.CommandFor(LocalMAC); !ok || cmd != LockCommand {
		t.Errorf("默认应有 local → lock，得到 %q %v", cmd, ok)
	}
}

func TestLegacyFormatNormalized(t *testing.T) {
	c, err := Parse([]byte(`{
		"aa:bb:cc:dd:ee:01": "lock",
		"AABB-CCDD-EE02": "echo hi",
		"localmacaction": "lock"
	}`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if c.Port != DefaultPort || c.Debounce != time.Second {
		t.Fatalf("旧格式应填入默认参数，得到端口 %d 去重 %v", c.Port, c.Debounce)
	}
	want := map[string]string{"AABBCCDDEE01": "lock", "AABBCCDDEE02": "echo hi", LocalMAC: "lock"}
	if len(c.Actions) != len(want) {
		t.Fatalf("规则数量 = %d, want %d: %v", len(c.Actions), len(want), c.Actions)
	}
	for k, v := range want {
		if got, ok := c.CommandFor(k); !ok || got != v {
			t.Errorf("CommandFor(%q) = %q %v, want %q", k, got, ok, v)
		}
	}
	// 显示用 MAC 应为带冒号大写（顺序不保证，按值查找）
	pretty := map[string]bool{}
	for _, a := range c.Actions {
		pretty[a.MAC] = true
	}
	for _, want := range []string{"AA:BB:CC:DD:EE:01", "AA:BB:CC:DD:EE:02", LocalMAC} {
		if !pretty[want] {
			t.Errorf("MAC 规范化显示不对: 缺少 %s，得到 %v", want, c.Actions)
		}
	}
}

func TestLegacyFormatSkipsBadKeys(t *testing.T) {
	// 旧格式里混入非法键：跳过而不是让程序无法启动
	c, err := Parse([]byte(`{"hello": "lock", "AABBCCDDEE01": "lock"}`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(c.Actions) != 1 {
		t.Fatalf("应只保留合法键，得到 %v", c.Actions)
	}
}

func TestNewFormat(t *testing.T) {
	c, err := Parse([]byte(`{
		"listenPort": 7,
		"debounceMs": 500,
		"timeoutSec": 5,
		"logKeepDays": 0,
		"actions": [
			{"mac": "aabb-ccdd-ee02", "action": "lock"},
			{"mac": "", "action": "lock"},
			{"mac": "AA:BB:CC:DD:EE:FF", "action": "  Write-Output hi  "}
		]
	}`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if c.Port != 7 {
		t.Errorf("端口不对，得到 %d", c.Port)
	}
	if c.Debounce != 500*time.Millisecond || c.Timeout != 5*time.Second || c.KeepDays != 0 {
		t.Errorf("参数不对: %v %v %d", c.Debounce, c.Timeout, c.KeepDays)
	}
	if len(c.Actions) != 3 || c.Actions[0].MAC != "AA:BB:CC:DD:EE:02" || c.Actions[1].MAC != LocalMAC {
		t.Errorf("规则不对: %v", c.Actions)
	}
	if got, _ := c.CommandFor("AABBCCDDEEFF"); got != "Write-Output hi" {
		t.Errorf("命令应去掉首尾空白，得到 %q", got)
	}
}

func TestEmptyObjectUsesDefaults(t *testing.T) {
	c, err := Parse([]byte(`{}`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if c.Port != DefaultPort || len(c.Actions) != 0 {
		t.Errorf("空对象应得到默认参数且无规则: %d %v", c.Port, c.Actions)
	}
}

func TestParseErrors(t *testing.T) {
	bad := map[string]string{
		"不是JSON":     `{`,
		"MAC非法":      `{"actions": [{"mac": "hello", "action": "lock"}]}`,
		"动作 为空":      `{"actions": [{"mac": "AABBCCDDEE01", "action": "  "}]}`,
		"MAC重复":      `{"actions": [{"mac": "AABBCCDDEE01", "action": "lock"}, {"mac": "aa-bb-cc-dd-ee-01", "action": "lock"}]}`,
		"local重复":    `{"actions": [{"mac": "local", "action": "lock"}, {"mac": "", "action": "lock"}]}`,
		"端口越界":       `{"listenPort": 70000}`,
		"端口为0":       `{"listenPort": 0}`,
		"端口类型不对":     `{"listenPort": "7"}`,
		"旧版多端口字段":    `{"listenPorts": [7, 9]}`,
		"超时为0":       `{"timeoutSec": 0}`,
		"日志为负":       `{"logKeepDays": -1}`,
		"规则类型不对":     `{"actions": "lock"}`,
		"null":       `null`,
		"未知字段":       `{"foo": 1}`,
		"新旧混用":       `{"listenPort": 7, "AABBCCDDEE01": "lock"}`,
		"全是字符串但没MAC": `{"foo": "bar"}`,
		"去重溢出":       `{"debounceMs": 1000000000000000}`,
		"超时溢出":       `{"timeoutSec": 99999999999}`,
		"日志天数过大":     `{"logKeepDays": 3651}`,
		"动作含NUL":     `{"actions": [{"mac": "AABBCCDDEE01", "action": "lock\u0000"}]}`,
		"动作含控制字符":    `{"actions": [{"mac": "AABBCCDDEE01", "action": "a\u0001b"}]}`,
		"动作过长":       `{"actions": [{"mac": "AABBCCDDEE01", "action": "` + strings.Repeat("x", maxActionRunes+1) + `"}]}`,
	}
	for name, content := range bad {
		if _, err := Parse([]byte(content)); err == nil {
			t.Errorf("%s：应返回错误", name)
		}
	}
	// 换行、制表符是允许的
	if _, err := Parse([]byte(`{"actions": [{"mac": "AABBCCDDEE01", "action": "a\tb\nc\r"}]}`)); err != nil {
		t.Errorf("含 \\t \\n \\r 的动作应允许: %v", err)
	}
}

func TestLegacyFormatKeepsGoodRules(t *testing.T) {
	// 旧格式里一条坏规则不应让整个文件退回默认配置；重复 MAC 按规范化后的键去重
	c, err := Parse([]byte(`{
		"aa:bb:cc:dd:ee:01": "lock",
		"AABBCCDDEE01": "echo dup",
		"LocalMacAction": "  ",
		"not-a-mac": "lock",
		"AABBCCDDEE02": "echo hi"
	}`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got, ok := c.CommandFor("AABBCCDDEE01"); !ok || (got != "lock" && got != "echo dup") {
		t.Errorf("重复 MAC 应只保留一条，得到 %q %v", got, ok)
	}
	if len(c.Actions) != 2 {
		t.Errorf("应保留 2 条规则（去重后），得到 %v", c.Actions)
	} else if !strings.Contains(strings.Join(c.Warnings, "\n"), "重复") {
		t.Errorf("应记录重复 MAC 的警告，得到 %v", c.Warnings)
	}
	if _, ok := c.CommandFor("AABBCCDDEE02"); !ok {
		t.Errorf("合法规则应保留: %v", c.Actions)
	}
	if _, ok := c.CommandFor(LocalMAC); ok {
		t.Errorf("动作为空的规则应跳过: %v", c.Actions)
	}
	if len(c.Warnings) != 3 {
		t.Errorf("应记录 3 条警告（重复、空动作、非法键），得到 %v", c.Warnings)
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Error("文件不存在应报错")
	}
}

func TestStoreCreatesDefaultAndReloads(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "c.json")

	// 文件缺失：写出默认配置
	s := Open(path, nil)
	if got := s.Current(); got.Port != DefaultPort {
		t.Fatalf("缺失文件应得到默认配置，得到端口 %d", got.Port)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("应已写出默认配置文件: %v", err)
	}
	if s.Path() != path {
		t.Errorf("Path() = %q", s.Path())
	}

	// 用旧格式覆盖：自动加载
	write(t, path, `{"AABBCCDDEE01": "lock"}`)
	got := s.Current()
	if len(got.Actions) != 1 {
		t.Fatalf("覆盖后应重新加载，得到 %v", got.Actions)
	}
	if _, ok := got.CommandFor("AABBCCDDEE01"); !ok {
		t.Fatalf("应能查到 AABBCCDDEE01")
	}

	// 文件损坏：沿用上一份
	write(t, path, `{broken`)
	if got := s.Current(); len(got.Actions) != 1 {
		t.Fatalf("损坏文件应沿用上一份配置，得到 %v", got.Actions)
	}

	// 文件修正（确保 mtime 变化）：重新加载
	time.Sleep(10 * time.Millisecond)
	write(t, path, `{"actions": [{"mac": "AABBCCDDEE02", "action": "echo two"}]}`)
	got = s.Current()
	if cmd, _ := got.CommandFor("AABBCCDDEE02"); cmd != "echo two" || len(got.Actions) != 1 {
		t.Fatalf("修正后应重新加载，得到 %v", got.Actions)
	}
}

// 动作命令可能带凭据：首次加载、保存、热加载写进日志的配置摘要都不应出现命令内容。
func TestStoreLogOmitsActions(t *testing.T) {
	const secret = "S3cr3t-T0ken-9f8e7d6c" // gitleaks:allow 假凭据哨兵，用来断言日志里不出现它
	path := filepath.Join(t.TempDir(), "c.json")
	write(t, path, `{"actions": [{"mac": "AA:BB:CC:DD:EE:01", "action": "lock"},
		{"mac": "AA:BB:CC:DD:EE:02", "action": "net use \\\\nas\\share /user:admin `+secret+`"}]}`)
	var log bufLogger
	s := Open(path, &log)

	err := s.Update(func(c *Config) error {
		c.Actions = append(c.Actions, Action{MAC: "AA:BB:CC:DD:EE:03", Action: "runas /user:admin " + secret})
		return nil
	})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	// 外部修改后热加载（保证 mtime 与缓存不同）
	time.Sleep(10 * time.Millisecond)
	write(t, path, `{"actions": [{"mac": "AA:BB:CC:DD:EE:04", "action": "sshpass -p `+secret+` ssh admin@host"}]}`)
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}
	if got := s.Current(); len(got.Actions) != 1 || got.Actions[0].MAC != "AA:BB:CC:DD:EE:04" {
		t.Fatalf("外部修改后应重新加载，得到 %v", got.Actions)
	}

	out := log.String()
	if strings.Contains(out, secret) {
		t.Errorf("日志不应包含动作命令内容:\n%s", out)
	}
	for _, want := range []string{"AA:BB:CC:DD:EE:01 => 锁屏", "AA:BB:CC:DD:EE:02 => 自定义命令（", "AA:BB:CC:DD:EE:03 => 自定义命令（", "AA:BB:CC:DD:EE:04 => 自定义命令（"} {
		if !strings.Contains(out, want) {
			t.Errorf("日志缺少 %q:\n%s", want, out)
		}
	}
	if n := strings.Count(out, "=> "); n != 6 { // 首次加载 2 条 + 保存后 3 条 + 热加载后 1 条
		t.Errorf("每条规则每次都应有一行摘要，实际 %d 处:\n%s", n, out)
	}
}

func TestStoreOpenBrokenFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	write(t, path, `{broken`)
	s := Open(path, nil)
	if got := s.Current(); got.Port != DefaultPort || len(got.Actions) != 1 {
		t.Fatalf("打开损坏文件应以默认配置运行，得到 %d %v", got.Port, got.Actions)
	}
	// 默认配置不应覆盖用户损坏的文件
	if b, err := os.ReadFile(path); err != nil || string(b) != `{broken` {
		t.Fatalf("损坏的文件不应被覆盖: %q %v", b, err)
	}
}

func TestStoreSaveAndUpdate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	s := Open(path, nil)

	err := s.Update(func(c *Config) error {
		c.Port = 9
		c.Actions = append(c.Actions, Action{MAC: "aabbccddee01", Action: "lock"})
		return nil
	})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	got := s.Current()
	if got.Port != 9 || len(got.Actions) != 2 || got.Actions[1].MAC != "AA:BB:CC:DD:EE:01" {
		t.Fatalf("保存后应立即生效，得到 %d %v", got.Port, got.Actions)
	}

	// fn 返回错误：不保存
	before := got
	if err := s.Update(func(c *Config) error { c.Port = 1; return os.ErrPermission }); err == nil {
		t.Fatal("fn 的错误应返回")
	}
	if after := s.Current(); after.Port != 9 {
		t.Fatal("失败的操作不应改变配置")
	}
	_ = before

	// 非法配置：拒绝保存
	if err := s.Save(&Config{Port: 70000}); err == nil {
		t.Fatal("非法端口应拒绝保存")
	}

	// 磁盘上应为新格式
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	content := string(b)
	for _, want := range []string{`"listenPort"`, `"actions"`, `"mac": "AA:BB:CC:DD:EE:01"`, `"mac": "local"`} {
		if !strings.Contains(content, want) {
			t.Errorf("保存的文件缺少 %s:\n%s", want, content)
		}
	}
	again, err := Load(path)
	if err != nil {
		t.Fatalf("重新读取失败: %v\n%s", err, content)
	}
	if cmd, ok := again.CommandFor("AABBCCDDEE01"); !ok || cmd != "lock" {
		t.Errorf("重新读取后规则不对: %v", again.Actions)
	}
	if again.Port != 9 {
		t.Errorf("重新读取后端口不对: %d", again.Port)
	}
}

func TestCloneIsIndependent(t *testing.T) {
	c := Default()
	cp := c.Clone()
	cp.Port = 1
	cp.Actions[0].Action = "changed"
	if c.Port != DefaultPort || c.Actions[0].Action != LockCommand {
		t.Fatal("Clone 应与原配置无关")
	}
}

// 外部（用户手改）修改后，程序内的 Update 应基于磁盘上的最新内容，而不是用缓存覆盖它。
func TestUpdateSeesExternalEdit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "c.json")
	write(t, path, `{"listenPort": 7000, "actions": [{"mac": "AA:BB:CC:DD:EE:01", "action": "lock"}]}`)
	s := Open(path, nil)
	_ = s.Current()

	// 外部修改：换一个端口，并保证 mtime 与缓存不同
	write(t, path, `{"listenPort": 7001, "actions": [{"mac": "AA:BB:CC:DD:EE:01", "action": "lock"}]}`)
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}

	if err := s.Update(func(c *Config) error {
		if c.Port != 7001 {
			t.Errorf("Update 应看到外部修改后的端口，得到 %d", c.Port)
		}
		c.Actions = append(c.Actions, Action{MAC: "AA:BB:CC:DD:EE:02", Action: "lock"})
		return nil
	}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if got := s.Current(); got.Port != 7001 || len(got.Actions) != 2 {
		t.Fatalf("外部修改应保留: %d %v", got.Port, got.Actions)
	}
}

func TestReplaceFileRetriesOnSharingViolation(t *testing.T) {
	// 非 Windows 上 Rename 基本不会失败；这里只验证成功路径与「非占用类错误不重试」
	dir := t.TempDir()
	tmp := filepath.Join(dir, "tmp.json")
	write(t, tmp, "x")
	if err := replaceFile(tmp, filepath.Join(dir, "target.json")); err != nil {
		t.Fatalf("replaceFile: %v", err)
	}
	// 目标目录不存在：不是共享冲突，应直接失败而不是反复重试
	write(t, tmp, "y")
	if err := replaceFile(tmp, filepath.Join(dir, "missing", "target.json")); err == nil {
		t.Fatal("目标目录不存在应报错")
	}
}
