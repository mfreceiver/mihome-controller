package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"
)

type bufLogger struct{ bytes.Buffer }

func (b *bufLogger) Infof(f string, a ...any)  { fmt.Fprintf(&b.Buffer, "INFO "+f+"\n", a...) }
func (b *bufLogger) Warnf(f string, a ...any)  { fmt.Fprintf(&b.Buffer, "WARN "+f+"\n", a...) }
func (b *bufLogger) Errorf(f string, a ...any) { fmt.Fprintf(&b.Buffer, "ERROR "+f+"\n", a...) }

func TestRunSuccess(t *testing.T) {
	log := &bufLogger{}
	if err := Run(context.Background(), `echo hello`, 30*time.Second, log); err != nil {
		t.Fatalf("Run: %v", log.Buffer.String())
	}
	if !strings.Contains(log.Buffer.String(), "hello") {
		t.Errorf("日志应包含命令输出:\n%s", log.Buffer.String())
	}
}

func TestRunFailure(t *testing.T) {
	log := &bufLogger{}
	err := Run(context.Background(), `exit 3`, 30*time.Second, log)
	if err == nil || !strings.Contains(err.Error(), "3") {
		t.Fatalf("退出码 3 应返回包含退出码的错误，得到 %v", err)
	}
	if !strings.Contains(log.Buffer.String(), "ERROR") {
		t.Errorf("失败应记录 ERROR 日志:\n%s", log.Buffer.String())
	}
}

func TestRunTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 上 PowerShell 启动本身较慢，跳过严格超时断言")
	}
	log := &bufLogger{}
	start := time.Now()
	err := Run(context.Background(), `sleep 5`, 300*time.Millisecond, log)
	if err == nil || !strings.Contains(err.Error(), "超时") {
		t.Fatalf("应返回超时错误，得到 %v", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("超时后应及时返回，实际耗时 %s", elapsed)
	}
}

func TestRunContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Run(ctx, `echo x`, time.Second, &bufLogger{}); err == nil {
		t.Fatal("已取消的 ctx 应导致错误")
	}
}

// 执行过程中 ctx 被取消（程序退出）与超时的错误信息不同，但都应结束命令。
func TestRunCancelledWhileRunning(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(200 * time.Millisecond)
		cancel()
	}()
	err := Run(ctx, `sleep 5`, 10*time.Second, &bufLogger{})
	if err == nil || err.Error() != "程序退出，动作被中止" {
		t.Fatalf("执行中被取消应返回中止错误，得到 %v", err)
	}
}

// 动作命令里可能带密码、token 之类的参数：日志里只能出现脱敏摘要（执行方式与长度）。
func TestSummaryOmitsCommand(t *testing.T) {
	shell := "sh"
	if runtime.GOOS == "windows" {
		shell = "PowerShell"
	}
	const cmd = `net use \\nas\share /user:admin S3cr3t-T0ken-9f8e7d6c`
	want := fmt.Sprintf("自定义命令（%s，%d 字符）", shell, len([]rune(cmd)))
	if got := Summary("  " + cmd + "\n"); got != want {
		t.Errorf("Summary = %q, want %q", got, want)
	}
	if got := Summary("  LOCK "); got != "锁屏" {
		t.Errorf("内置动作应显示名称，得到 %q", got)
	}
	for _, s := range []string{cmd, "admin", "nas", "S3cr3t", "net use"} {
		if strings.Contains(Summary(cmd), s) {
			t.Errorf("Summary 不应包含命令片段 %q", s)
		}
	}
}

// 正常执行与「程序退出时跳过」两条路径的日志都不应出现命令内容，但保留命令输出。
func TestRunLogOmitsCommand(t *testing.T) {
	const secret = "S3cr3t-T0ken-9f8e7d6c" // gitleaks:allow 假凭据哨兵，用来断言日志里不出现它
	log := &bufLogger{}
	if err := Run(context.Background(), "echo ok # "+secret, 30*time.Second, log); err != nil {
		t.Fatalf("Run: %v（日志:\n%s）", err, log.Buffer.String())
	}
	if out := log.Buffer.String(); !strings.Contains(out, "输出: ok") {
		t.Errorf("日志应保留命令输出:\n%s", out)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Run(ctx, "echo ok # "+secret, time.Second, log); err == nil {
		t.Fatal("已取消的 ctx 应导致错误")
	}
	out := log.Buffer.String()
	if strings.Contains(out, secret) {
		t.Errorf("日志不应包含命令内容:\n%s", out)
	}
	if !strings.Contains(out, "跳过动作: 自定义命令") {
		t.Errorf("跳过动作时仍应记录脱敏摘要:\n%s", out)
	}
}

func TestTailLines(t *testing.T) {
	var out bytes.Buffer
	for i := 0; i < 20; i++ {
		out.WriteString(strings.Repeat("x", 400) + "\n")
	}
	out.WriteString("  \n\r\nlast\r\n")
	lines := tailLines(out.Bytes())
	if len(lines) != maxOutputLines {
		t.Fatalf("应截取末尾 %d 行，得到 %d", maxOutputLines, len(lines))
	}
	if lines[len(lines)-1] != "last" {
		t.Errorf("最后一行应为 last（去掉 \\r），得到 %q", lines[len(lines)-1])
	}
	if r := []rune(lines[0]); len(r) != maxLineRunes+1 { // +1 是省略号
		t.Errorf("单行应被截断到 %d 字符+…，得到 %d", maxLineRunes, len(r))
	}
	if tailLines([]byte("   \n")) != nil {
		t.Error("空白输出应返回 nil")
	}
}

func TestExitCode(t *testing.T) {
	if exitCode(errors.New("x")) != -1 {
		t.Error("非 ExitError 应返回 -1")
	}
}
