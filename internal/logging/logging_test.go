package logging

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLoggerWritesFileAndConsole(t *testing.T) {
	dir := t.TempDir()
	var console strings.Builder
	l, err := New(dir, 30, &console)
	if err != nil {
		t.Fatal(err)
	}
	l.Infof("你好 %s", "世界")
	l.Warnf("warn")
	l.Errorf("err")
	l.Close()

	name := time.Now().Format(dayLayout) + ".log"
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("日志文件 %s 不存在: %v", name, err)
	}
	s := string(data)
	for _, want := range []string{"[INFO] 你好 世界", "[WARN] warn", "[ERROR] err"} {
		if !strings.Contains(s, want) {
			t.Errorf("日志文件缺少 %q:\n%s", want, s)
		}
	}
	if !strings.Contains(console.String(), "[INFO] 你好 世界") {
		t.Errorf("控制台未收到日志: %q", console.String())
	}
	if !strings.Contains(s, time.Now().Format("2006-01-02")+" ") {
		t.Errorf("日志行应以日期时间开头:\n%s", s)
	}
}

func TestLoggerNoDir(t *testing.T) {
	l, err := New("", 30, nil)
	if err != nil {
		t.Fatal(err)
	}
	l.Infof("no dir") // 不应 panic
	l.Close()
}

func TestLoggerPrune(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().AddDate(0, 0, -40).Format(dayLayout) + ".log"
	recent := time.Now().AddDate(0, 0, -5).Format(dayLayout) + ".log"
	other := "notes.txt"
	for _, n := range []string{old, recent, other} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// 把旧文件的 mtime 改到 40 天前
	past := time.Now().AddDate(0, 0, -40)
	if err := os.Chtimes(filepath.Join(dir, old), past, past); err != nil {
		t.Fatal(err)
	}
	l, err := New(dir, 30, nil)
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	if _, err := os.Stat(filepath.Join(dir, old)); !os.IsNotExist(err) {
		t.Errorf("超过保留期的日志应被删除（err=%v）", err)
	}
	for _, n := range []string{recent, other} {
		if _, err := os.Stat(filepath.Join(dir, n)); err != nil {
			t.Errorf("%s 不应被删除: %v", n, err)
		}
	}
}

func TestLoggerConcurrent(t *testing.T) {
	l, err := New(t.TempDir(), 30, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				l.Infof("g%d n%d", i, j)
			}
		}(i)
	}
	wg.Wait()
}
