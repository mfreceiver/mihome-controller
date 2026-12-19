package wol

import (
	"sync"
	"time"
)

// 去重表的大小控制：超过 pruneBelow 时清理过期项；清理后仍超过 hardLimit（窗口内被灌入海量
// 不同 MAC）时整表重置——这种流量下去重本身已没有意义，优先保证内存有界。
const (
	pruneBelow = 256
	hardLimit  = 4096
)

// Debounce 在时间窗口内对同一个键去重：米家传感器会连发两次魔术包以降低丢包率。
type Debounce struct {
	window time.Duration
	mu     sync.Mutex
	last   map[string]time.Time
}

func NewDebounce(window time.Duration) *Debounce {
	return &Debounce{window: window, last: make(map[string]time.Time)}
}

// Window 返回去重时间窗口。
func (d *Debounce) Window() time.Duration { return d.window }

// SetWindow 调整去重时间窗口；并发安全。
func (d *Debounce) SetWindow(window time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if window > 0 {
		d.window = window
	}
}

// Len 返回表中记录数（测试用）。
func (d *Debounce) Len() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.last)
}

// Allow 判断 key 在 now 这一刻是否应当放行；放行时记录本次时间。
func (d *Debounce) Allow(key string, now time.Time) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if t, ok := d.last[key]; ok && now.Sub(t) < d.window {
		return false
	}
	if len(d.last) >= pruneBelow {
		for k, t := range d.last {
			if now.Sub(t) >= d.window {
				delete(d.last, k)
			}
		}
		if len(d.last) >= hardLimit {
			d.last = make(map[string]time.Time)
		}
	}
	d.last[key] = now
	return true
}
