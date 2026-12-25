package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mfreceiver/mihome-controller/internal/config"
	"github.com/mfreceiver/mihome-controller/internal/daemon"
)

type fakeAuto struct {
	on    bool
	calls []bool
	err   error
}

func (f *fakeAuto) Enabled() (bool, error) { return f.on, f.err }
func (f *fakeAuto) Set(on bool) error {
	f.calls = append(f.calls, on)
	if f.err != nil {
		return f.err
	}
	f.on = on
	return nil
}

func newModel(t *testing.T, raw string) (*Model, *fakeAuto) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "MacActionConfig.json")
	if raw != "" {
		if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	auto := &fakeAuto{}
	return New(config.Open(path, discardLogger{}), auto, filepath.Dir(path)), auto
}

type discardLogger struct{}

func (discardLogger) Infof(string, ...any)  {}
func (discardLogger) Warnf(string, ...any)  {}
func (discardLogger) Errorf(string, ...any) {}

func ruleMACs(m *Model) string {
	var parts []string
	for _, a := range m.Rules() {
		parts = append(parts, a.MAC+"="+a.Action)
	}
	return strings.Join(parts, ",")
}

func TestUpsertAndDeleteRule(t *testing.T) {
	m, _ := newModel(t, `{"actions": [{"mac": "AA:BB:CC:DD:EE:01", "action": "lock"}]}`)

	// 新增：写法容错，默认动作 lock
	if _, err := m.UpsertRule("aabb-ccdd-ee02", "lock"); err != nil {
		t.Fatal(err)
	}
	// 修改已有规则：按规范化 MAC 匹配，保持位置
	if _, err := m.UpsertRule("AA-BB-CC-DD-EE-01", "  Write-Output hi "); err != nil {
		t.Fatal(err)
	}
	// local 规则
	if _, err := m.UpsertRule("LocalMacAction", "lock"); err != nil {
		t.Fatal(err)
	}
	want := "AA:BB:CC:DD:EE:01=Write-Output hi,AA:BB:CC:DD:EE:02=lock,local=lock"
	if got := ruleMACs(m); got != want {
		t.Fatalf("规则表 = %s, want %s", got, want)
	}

	// 非法输入被拒绝，且不改动配置
	for _, mac := range []string{"00:11:22:33:44", "hello"} {
		if _, err := m.UpsertRule(mac, "lock"); err == nil {
			t.Errorf("MAC %q 应报错", mac)
		}
	}
	if _, err := m.UpsertRule("00:11:22:33:44:55", "   "); err == nil {
		t.Error("空动作应报错")
	}
	if got := ruleMACs(m); got != want {
		t.Fatalf("失败的操作不应改动规则表: %s", got)
	}

	// 删除
	if err := m.DeleteRule("AA:BB:CC:DD:EE:02"); err != nil {
		t.Fatal(err)
	}
	if err := m.DeleteRule("local"); err != nil {
		t.Fatal(err)
	}
	if err := m.DeleteRule("AA:BB:CC:DD:EE:02"); err == nil {
		t.Error("删除不存在的规则应报错")
	}
	if got := ruleMACs(m); got != "AA:BB:CC:DD:EE:01=Write-Output hi" {
		t.Fatalf("删除后规则表 = %s", got)
	}

	// 落盘的是新格式，可重新加载
	c, err := config.Load(m.Store().Path())
	if err != nil {
		t.Fatal(err)
	}
	if cmd, ok := c.CommandFor("AABBCCDDEE01"); !ok || cmd != "Write-Output hi" {
		t.Fatalf("磁盘上的规则不对: %v", c.Actions)
	}
}

func TestSaveSettings(t *testing.T) {
	m, _ := newModel(t, "")
	s := Settings{Port: 7, Debounce: 500 * time.Millisecond, Timeout: 5 * time.Second, KeepDays: 0}
	if err := m.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	cfg := m.Config()
	if cfg.Port != 7 || cfg.Debounce != 500*time.Millisecond || cfg.Timeout != 5*time.Second || cfg.KeepDays != 0 {
		t.Fatalf("设置未生效: %+v", cfg)
	}
	if err := m.SaveSettings(Settings{Port: 70000}); err == nil {
		t.Error("非法端口应报错")
	}
	if m.Config().Port != 7 {
		t.Error("失败的保存不应改动配置")
	}
}

func TestRecentAndSubscribe(t *testing.T) {
	m, _ := newModel(t, "")
	if len(m.Recent()) != 0 {
		t.Fatal("初始应为空")
	}
	hits := 0
	cancel := m.Subscribe(func() { hits++ })
	m.Record(daemon.Event{Time: time.Now(), Kind: daemon.EventPacket, MAC: "001122334455", Configured: true, Command: "lock"})
	m.Record(daemon.Event{Time: time.Now(), Kind: daemon.EventDone, MAC: "001122334455", Command: "lock"})
	cancel()
	m.Record(daemon.Event{Time: time.Now(), Kind: daemon.EventPort, Port: 7})
	if hits != 2 {
		t.Fatalf("订阅者应被通知 2 次，实际 %d", hits)
	}
	rs := m.Recent()
	if len(rs) != 3 {
		t.Fatalf("应有 3 条记录，实际 %d", len(rs))
	}
	// 新的在前；只有魔术包事件带 MAC
	if rs[0].MAC != "" || !strings.Contains(rs[0].Text, "监听 UDP 7") {
		t.Errorf("第一条不对: %+v", rs[0])
	}
	if rs[1].MAC != "" || !strings.Contains(rs[1].Text, "执行完成") {
		t.Errorf("第二条不对: %+v", rs[1])
	}
	if rs[2].MAC != "001122334455" || !rs[2].Configured || !strings.Contains(rs[2].Text, "锁屏") {
		t.Errorf("第三条不对: %+v", rs[2])
	}
	// 超过上限时截断
	for i := 0; i < maxRecent+10; i++ {
		m.Record(daemon.Event{Time: time.Now(), Kind: daemon.EventPort, Port: 7})
	}
	if n := len(m.Recent()); n != maxRecent {
		t.Errorf("应截断到 %d 条，实际 %d", maxRecent, n)
	}
}

func TestAutostartDelegation(t *testing.T) {
	m, auto := newModel(t, "")
	if on, _ := m.Autostart(); on {
		t.Fatal("初始应为未启用")
	}
	if err := m.SetAutostart(true); err != nil {
		t.Fatal(err)
	}
	if on, _ := m.Autostart(); !on {
		t.Fatal("应已启用")
	}
	auto.err = errors.New("boom")
	if err := m.SetAutostart(false); err == nil {
		t.Fatal("应返回实现的错误")
	}
	// nil 实现：不支持
	bare := New(config.Open(filepath.Join(t.TempDir(), "c.json"), discardLogger{}), nil, "")
	if on, err := bare.Autostart(); on || err != nil {
		t.Errorf("nil 实现: %v %v", on, err)
	}
	if err := bare.SetAutostart(true); err == nil {
		t.Error("nil 实现 Set 应报错")
	}
}

func TestStatusAndRuleText(t *testing.T) {
	m, _ := newModel(t, `{"actions": [{"mac": "local", "action": "lock"}, {"mac": "AA:BB:CC:DD:EE:FF", "action": "echo hi"}]}`)
	s := m.StatusText(9, 9, false, "")
	for _, want := range []string{"监听 UDP 9", "规则 2 条"} {
		if !strings.Contains(s, want) {
			t.Errorf("状态文字缺少 %q: %s", want, s)
		}
	}
	if strings.Contains(s, "无法绑定") {
		t.Errorf("没有失败端口时不应提示绑定失败: %s", s)
	}
	// 绑定失败：提示正在重试；知道占用者时直接点名
	s = m.StatusText(0, 9, true, "")
	for _, want := range []string{"未在监听任何端口", "端口 9 无法绑定", "正在重试"} {
		if !strings.Contains(s, want) {
			t.Errorf("状态文字缺少 %q: %s", want, s)
		}
	}
	s = m.StatusText(0, 7, true, "powershell.exe (PID 1234)")
	for _, want := range []string{"端口 7 被 powershell.exe (PID 1234) 占用", "正在重试"} {
		if !strings.Contains(s, want) {
			t.Errorf("状态文字缺少 %q: %s", want, s)
		}
	}
	// 全部失败
	if got := RuleText(m.Rules()[0]); got != "本机网卡（local）  →  锁屏" {
		t.Errorf("RuleText = %q", got)
	}
	if got := RuleText(m.Rules()[1]); got != "AA:BB:CC:DD:EE:FF  →  echo hi" {
		t.Errorf("RuleText = %q", got)
	}
}

func TestPrettyMACAndClear(t *testing.T) {
	if got := PrettyMAC("001122334455"); got != "00:11:22:33:44:55" {
		t.Errorf("PrettyMAC = %q", got)
	}
	if got := PrettyMAC("local"); got != "local" {
		t.Errorf("PrettyMAC(local) = %q", got)
	}
	m, _ := newModel(t, "")
	hits := 0
	m.Subscribe(func() { hits++ })
	m.Record(daemon.Event{Time: time.Now(), Kind: daemon.EventPort, Port: 7})
	m.ClearRecent()
	if len(m.Recent()) != 0 || hits != 2 {
		t.Errorf("ClearRecent: 剩余 %d 条，通知 %d 次", len(m.Recent()), hits)
	}
}

func TestReplaceRuleReplacesInPlace(t *testing.T) {
	m, _ := newModel(t, `{"actions": [{"mac": "AA:AA:AA:AA:AA:AA", "action": "lock"}, {"mac": "BB:BB:BB:BB:BB:BB", "action": "echo b"}]}`)
	// 改了第一条的 MAC：原位置替换，而不是追加
	rule, err := m.ReplaceRule(config.Action{MAC: "AA:AA:AA:AA:AA:AA", Action: "lock"}, "CC:CC:CC:CC:CC:CC", "echo c")
	if err != nil || rule.MAC != "CC:CC:CC:CC:CC:CC" {
		t.Fatalf("ReplaceRule = %v, %v", rule, err)
	}
	if got := ruleMACs(m); got != "CC:CC:CC:CC:CC:CC=echo c,BB:BB:BB:BB:BB:BB=echo b" {
		t.Fatalf("规则表 = %s", got)
	}
	// 改成已有的 MAC → 重复，拒绝
	if _, err := m.ReplaceRule(config.Action{MAC: "CC:CC:CC:CC:CC:CC", Action: "echo c"}, "bb-bb-bb-bb-bb-bb", "lock"); err == nil {
		t.Fatal("重复 MAC 应报错")
	}
	// 编辑期间原规则被外部删除 → 不追加，报 ErrRuleChanged
	external := config.Action{MAC: "DD:DD:DD:DD:DD:DD", Action: "lock"}
	if _, err := m.ReplaceRule(external, "EE:EE:EE:EE:EE:EE", "lock"); !errors.Is(err, config.ErrRuleChanged) {
		t.Fatalf("原规则不存在应报 ErrRuleChanged，得到 %v", err)
	}
	// 编辑期间原规则被外部改动 → 不覆盖
	if _, err := m.ReplaceRule(config.Action{MAC: "BB:BB:BB:BB:BB:BB", Action: "stale"}, "BB:BB:BB:BB:BB:BB", "lock"); !errors.Is(err, config.ErrRuleChanged) {
		t.Fatalf("原规则被改动应报 ErrRuleChanged，得到 %v", err)
	}
	if got := ruleMACs(m); got != "CC:CC:CC:CC:CC:CC=echo c,BB:BB:BB:BB:BB:BB=echo b" {
		t.Fatalf("失败的替换不应改变规则表: %s", got)
	}
	// old.MAC 为空 = 新建，走 Upsert
	if _, err := m.ReplaceRule(config.Action{}, "bb:bb:bb:bb:bb:bb", "lock"); err != nil {
		t.Fatalf("Upsert 应成功: %v", err)
	}
	if got := ruleMACs(m); got != "CC:CC:CC:CC:CC:CC=echo c,BB:BB:BB:BB:BB:BB=lock" {
		t.Fatalf("Upsert 应原位替换: %s", got)
	}
}

// 写进日志的规则摘要：MAC 保留（日志靠它区分规则），动作只给脱敏摘要。
func TestRuleLogText(t *testing.T) {
	const secret = "S3cr3t-T0ken-9f8e7d6c" // gitleaks:allow 假凭据哨兵，用来断言日志里不出现它
	cases := []struct {
		action config.Action
		want   string
	}{
		{config.Action{MAC: "AA:BB:CC:DD:EE:01", Action: "lock"}, "AA:BB:CC:DD:EE:01 => 锁屏"},
		{config.Action{MAC: config.LocalMAC, Action: "lock"}, "local => 锁屏"},
	}
	for _, c := range cases {
		if got := RuleLogText(c.action); got != c.want {
			t.Errorf("RuleLogText(%v) = %q, want %q", c.action, got, c.want)
		}
	}
	got := RuleLogText(config.Action{MAC: "AA:BB:CC:DD:EE:02", Action: "net use \\\\nas\\share /user:admin " + secret})
	if !strings.HasPrefix(got, "AA:BB:CC:DD:EE:02 => 自定义命令（") || !strings.HasSuffix(got, "字符）") {
		t.Errorf("RuleLogText 自定义命令 = %q", got)
	}
	if strings.Contains(got, secret) || strings.Contains(got, "net use") {
		t.Errorf("RuleLogText 不应包含命令内容: %q", got)
	}
	// 界面显示文字不受影响（界面本来就能看到并编辑命令）
	if RuleText(config.Action{MAC: "AA:BB:CC:DD:EE:02", Action: "echo hi"}) != "AA:BB:CC:DD:EE:02  →  echo hi" {
		t.Errorf("RuleText 不应被脱敏: %q", RuleText(config.Action{MAC: "AA:BB:CC:DD:EE:02", Action: "echo hi"}))
	}
}

func TestParsersBounds(t *testing.T) {
	for _, bad := range []string{"86400001", "99999999999999999999"} {
		if _, err := ParseMilliseconds(bad); err == nil {
			t.Errorf("毫秒 %q 应报错", bad)
		}
	}
	if _, err := ParseSeconds("86401"); err == nil {
		t.Error("超过 24 小时的秒数应报错")
	}
	if _, err := ParseDays("3651"); err == nil {
		t.Error("天数 3651 应报错")
	}
}

func TestParsers(t *testing.T) {
	if p, err := ParsePortText(" 9 "); err != nil || p != 9 {
		t.Errorf("ParsePortText = %v %v", p, err)
	}
	for _, bad := range []string{"", "0", "70000", "-1", "a", "7,9"} {
		if _, err := ParsePortText(bad); err == nil {
			t.Errorf("端口 %q 应报错", bad)
		}
	}
	if d, err := ParseMilliseconds(" 500 "); err != nil || d != 500*time.Millisecond {
		t.Errorf("ParseMilliseconds = %v %v", d, err)
	}
	for _, bad := range []string{"0", "-1", "x", ""} {
		if _, err := ParseMilliseconds(bad); err == nil {
			t.Errorf("毫秒 %q 应报错", bad)
		}
	}
	if d, err := ParseSeconds("45"); err != nil || d != 45*time.Second {
		t.Errorf("ParseSeconds = %v %v", d, err)
	}
	if _, err := ParseSeconds("0"); err == nil {
		t.Error("秒数 0 应报错")
	}
	if n, err := ParseDays("0"); err != nil || n != 0 {
		t.Errorf("ParseDays(0) = %v %v", n, err)
	}
	if n, err := ParseDays("30"); err != nil || n != 30 {
		t.Errorf("ParseDays(30) = %v %v", n, err)
	}
	if _, err := ParseDays("-1"); err == nil {
		t.Error("天数 -1 应报错")
	}
}
