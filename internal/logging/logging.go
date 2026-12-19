// Package logging 提供一个同时写控制台与按天滚动日志文件的简单记录器。
package logging

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

// Interface 是各组件需要的最小日志接口。
type Interface interface {
	Infof(format string, args ...any)
	Warnf(format string, args ...any)
	Errorf(format string, args ...any)
}

const (
	dayLayout  = "2006-01-02"
	lineLayout = "2006-01-02 15:04:05"
)

var logName = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}\.log$`)

// Logger 把日志写到控制台（可为 nil）和 dir 下的 YYYY-MM-DD.log；dir 为空时不写文件。
// 它是并发安全的。
type Logger struct {
	mu       sync.Mutex
	console  io.Writer
	dir      string
	keepDays int
	file     *os.File
	day      string
}

// New 创建记录器。dir 非空时会创建目录并清理超过 keepDays 天的旧日志（keepDays<=0 不清理）。
func New(dir string, keepDays int, console io.Writer) (*Logger, error) {
	l := &Logger{console: console, dir: dir, keepDays: keepDays}
	if dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("创建日志目录失败: %w", err)
		}
		l.prune(time.Now())
	}
	return l, nil
}

// Infof / Warnf / Errorf 记录一条日志。
func (l *Logger) Infof(format string, args ...any)  { l.write("INFO", fmt.Sprintf(format, args...)) }
func (l *Logger) Warnf(format string, args ...any)  { l.write("WARN", fmt.Sprintf(format, args...)) }
func (l *Logger) Errorf(format string, args ...any) { l.write("ERROR", fmt.Sprintf(format, args...)) }

func (l *Logger) write(level, msg string) {
	now := time.Now()
	line := now.Format(lineLayout) + " [" + level + "] " + msg + "\n"

	l.mu.Lock()
	defer l.mu.Unlock()

	if l.console != nil {
		// 无控制台时（windowsgui 构建）写入会失败，直接忽略
		_, _ = io.WriteString(l.console, line)
	}
	if l.dir == "" {
		return
	}
	if day := now.Format(dayLayout); l.file == nil || day != l.day {
		rolled := l.file != nil
		if rolled {
			_ = l.file.Close()
			l.file = nil
		}
		f, err := os.OpenFile(filepath.Join(l.dir, day+".log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err == nil {
			l.file = f
		}
		l.day = day
		if rolled {
			l.prune(now)
		}
		if l.file == nil {
			return
		}
	}
	_, _ = l.file.WriteString(line)
}

// SetKeepDays 更新日志保留天数并立即清理；并发安全。
func (l *Logger) SetKeepDays(days int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if days == l.keepDays {
		return
	}
	l.keepDays = days
	if l.dir != "" {
		l.prune(time.Now())
	}
}

// prune 删除超过保留期的旧日志；失败静默忽略。
func (l *Logger) prune(now time.Time) {
	if l.keepDays <= 0 {
		return
	}
	entries, err := os.ReadDir(l.dir)
	if err != nil {
		return
	}
	cutoff := now.AddDate(0, 0, -l.keepDays)
	for _, e := range entries {
		if e.IsDir() || !logName.MatchString(e.Name()) {
			continue
		}
		if info, err := e.Info(); err == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(l.dir, e.Name()))
		}
	}
}

// Close 关闭当前日志文件。
func (l *Logger) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
}
