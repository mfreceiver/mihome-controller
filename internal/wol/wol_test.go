package wol

import (
	"fmt"
	"net"
	"testing"
	"time"
)

func magicPacket(mac string) []byte {
	m, _ := net.ParseMAC(mac)
	pkt := make([]byte, 0, PacketLen)
	for i := 0; i < MACLen; i++ {
		pkt = append(pkt, 0xFF)
	}
	for i := 0; i < Repeats; i++ {
		pkt = append(pkt, m...)
	}
	return pkt
}

func TestParseMagicPacket(t *testing.T) {
	mac, ok := ParseMagicPacket(magicPacket("aa:bb:cc:dd:ee:01"))
	if !ok || FormatMAC(mac) != "AABBCCDDEE01" {
		t.Fatalf("合法魔术包应解析出 AABBCCDDEE01，得到 ok=%v mac=%s", ok, mac)
	}

	// 尾部附带字节（如 SecureOn）仍应识别
	withTail := append(magicPacket("00:11:22:33:44:55"), 1, 2, 3)
	if mac, ok = ParseMagicPacket(withTail); !ok || FormatMAC(mac) != "001122334455" {
		t.Fatalf("带尾部字节的魔术包应被识别，得到 ok=%v mac=%s", ok, mac)
	}

	bad := map[string][]byte{
		"太短":              magicPacket("00:11:22:33:44:55")[:PacketLen-1],
		"头部错误":            append([]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x00}, magicPacket("00:11:22:33:44:55")[6:]...),
		"重复次数不足(第16组被填充)": append(magicPacket("00:11:22:33:44:55")[:PacketLen-6], make([]byte, 6)...),
		"MAC 不一致(乱序)": func() []byte { // 原 PS 脚本用无序比较会误放行的情形
			p := magicPacket("00:11:22:33:44:55")
			copy(p[6:12], []byte{0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0xFF})
			return p
		}(),
		"空包": {},
	}
	for name, data := range bad {
		if _, ok := ParseMagicPacket(data); ok {
			t.Errorf("%s：不应被识别为魔术包", name)
		}
	}
}

func TestNormalizeMAC(t *testing.T) {
	cases := map[string]string{
		"AABBCCDDEE01":         "AABBCCDDEE01",
		"aa:bb:cc:dd:ee:01":    "AABBCCDDEE01",
		" aa-bb-cc-dd-ee-01 ":  "AABBCCDDEE01",
		"AA.BB.CC.DD.EE.01":    "AABBCCDDEE01",
		"aabb_ccdd_ee01":       "AABBCCDDEE01",
		"":                     "",
		"AABBCCDDEE":           "",
		"AABBCCDDEE0100":       "",
		"AABBCCDDEE0G":         "",
		"AABBCCDDEE01\u200b":   "",
		"LocalMacAction":       "",
		"AA:BB:CC:DD:EE:01:AA": "",
	}
	for in, want := range cases {
		if got := NormalizeMAC(in); got != want {
			t.Errorf("NormalizeMAC(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPrettyMAC(t *testing.T) {
	mac, _ := net.ParseMAC("aa:bb:cc:dd:ee:01")
	if got := PrettyMAC(mac); got != "aa:bb:cc:dd:ee:01" {
		t.Errorf("PrettyMAC = %q", got)
	}
}

func TestDebounce(t *testing.T) {
	d := NewDebounce(time.Second)
	t0 := time.Now()
	if !d.Allow("A", t0) {
		t.Fatal("首次应放行")
	}
	if d.Allow("A", t0.Add(500*time.Millisecond)) {
		t.Fatal("窗口内应拦截")
	}
	if !d.Allow("A", t0.Add(time.Second)) {
		t.Fatal("到达窗口边界应放行")
	}
	if !d.Allow("B", t0) {
		t.Fatal("不同 MAC 互不影响")
	}
	if d.Window() != time.Second {
		t.Fatal("Window() 应返回构造时的窗口")
	}
}

func TestDebounceStaysBounded(t *testing.T) {
	d := NewDebounce(time.Second)
	t0 := time.Now()
	for i := 0; i < pruneBelow+50; i++ {
		if !d.Allow(fmt.Sprintf("K%03d", i), t0) {
			t.Fatalf("键 %d 首次出现应放行", i)
		}
	}
	if got := d.Len(); got != pruneBelow+50 {
		t.Fatalf("窗口内的键不应被清理: len=%d", got)
	}
	if !d.Allow("NEW", t0.Add(2*time.Second)) {
		t.Fatal("NEW 首次出现应放行")
	}
	if got := d.Len(); got != 1 {
		t.Fatalf("过期项应被清理: len=%d", got)
	}
	for i := 0; i < hardLimit*2; i++ {
		d.Allow(fmt.Sprintf("F%05d", i), t0.Add(2*time.Second))
	}
	if got := d.Len(); got > hardLimit {
		t.Fatalf("同一时刻灌入海量不同 MAC 时表大小应有界: len=%d", got)
	}
}
