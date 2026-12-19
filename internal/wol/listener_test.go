package wol

import (
	"net"
	"testing"
	"time"
)

// freeUDPPort 取一个当前空闲的本地 UDP 端口（仅用于测试）。
func freeUDPPort(t *testing.T) int {
	t.Helper()
	c, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("获取空闲端口失败: %v", err)
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).Port
}

func TestListenDeliversEverything(t *testing.T) {
	p := freeUDPPort(t)
	l, err := Listen(p)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer l.Close()
	if l.Port() != p {
		t.Fatalf("Port() = %d，期望 %d", l.Port(), p)
	}

	sender, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	dst := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: p}

	if _, err := sender.WriteTo(magicPacket("00:11:22:33:44:55"), dst); err != nil {
		t.Fatal(err)
	}
	select {
	case pkt := <-l.Packets():
		if !pkt.Magic() || FormatMAC(pkt.MAC) != "001122334455" || pkt.Port != p || pkt.Size != PacketLen || pkt.Source == nil {
			t.Fatalf("收到意外的包: %+v", pkt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("超时未收到魔术包")
	}

	// 非魔术包同样被送出（嗅探需要），只是 MAC 为空
	junk := []byte("hello")
	if _, err := sender.WriteTo(junk, dst); err != nil {
		t.Fatal(err)
	}
	select {
	case pkt := <-l.Packets():
		if pkt.Magic() || pkt.MAC != nil || pkt.Size != len(junk) {
			t.Fatalf("非魔术包不应带 MAC: %+v", pkt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("超时未收到非魔术包")
	}
}

func TestListenRejectsBadPort(t *testing.T) {
	for _, p := range []int{-1, 0, 65536} {
		if l, err := Listen(p); err == nil {
			l.Close()
			t.Errorf("Listen(%d) 应返回错误", p)
		}
	}
}
