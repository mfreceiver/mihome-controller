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
