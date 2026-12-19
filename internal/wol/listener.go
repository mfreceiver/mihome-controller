package wol

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"syscall"
	"time"
)

// Packet 是监听端口上收到的一个 UDP 数据报。嗅探功能需要看到端口上的全部流量，
// 所以非魔术包也会被送出，由上层决定如何处理。
type Packet struct {
	MAC    net.HardwareAddr // 合法魔术包的目标 MAC；非魔术包为 nil
	Size   int              // 数据报字节数
	Source *net.UDPAddr     // 来源地址
	Port   int              // 收到它的本地端口
}

// Magic 报告数据报是否为合法的 WoL 魔术包。
func (p Packet) Magic() bool { return p.MAC != nil }

// Listener 在单个 UDP 端口上接收数据报。
type Listener struct {
	conn    *net.UDPConn
	port    int
	packets chan Packet
	done    chan struct{}
	once    sync.Once
	wg      sync.WaitGroup
}

// Listen 绑定 UDP 端口 port（所有网卡）。端口被其它程序占用时返回错误。
// Windows 使用独占绑定（SO_EXCLUSIVEADDRUSE），不会与其它程序共享同一端口。
func Listen(port int) (*Listener, error) {
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("无效的端口 %d（应在 1-65535 之间）", port)
	}
	lc := net.ListenConfig{
		Control: func(_, _ string, c syscall.RawConn) error {
			var serr error
			if err := c.Control(func(fd uintptr) { serr = configureSocket(fd) }); err != nil {
				return err
			}
			return serr
		},
	}
	pc, err := lc.ListenPacket(context.Background(), "udp4", fmt.Sprintf("0.0.0.0:%d", port))
	if err != nil {
		return nil, fmt.Errorf("UDP %d: %w", port, err)
	}
	l := &Listener{
		conn:    pc.(*net.UDPConn),
		port:    port,
		packets: make(chan Packet, 64),
		done:    make(chan struct{}),
	}
	l.wg.Add(1)
	go l.readLoop()
	return l, nil
}

// Port 返回监听的端口。
func (l *Listener) Port() int { return l.port }

// Packets 返回数据报通道；Close 后通道里剩余的数据报仍可读取，读完后关闭。
func (l *Listener) Packets() <-chan Packet { return l.packets }

func (l *Listener) readLoop() {
	defer l.wg.Done()
	buf := make([]byte, 65535)
	for {
		n, src, err := l.conn.ReadFromUDP(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(20 * time.Millisecond)
			continue
		}
		p := Packet{Size: n, Source: src, Port: l.port}
		p.MAC, _ = ParseMagicPacket(buf[:n])
		select {
		case l.packets <- p:
		case <-l.done:
			return
		}
	}
}

// Close 停止接收并关闭套接字；可重复调用。
func (l *Listener) Close() {
	l.once.Do(func() {
		close(l.done)
		l.conn.Close()
		l.wg.Wait()
		close(l.packets)
	})
}
