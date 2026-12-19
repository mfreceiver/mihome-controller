// Package wol 负责：解析 Wake-on-LAN 魔术包、规范化 MAC 地址、枚举本机网卡、监听 UDP 广播、去重。
package wol

import (
	"bytes"
	"encoding/hex"
	"net"
	"strings"
)

const (
	// MACLen 是以太网 MAC 地址的字节数。
	MACLen = 6
	// Repeats 是魔术包中目标 MAC 重复的次数。
	Repeats = 16
	// PacketLen 是标准魔术包长度：6 字节 0xFF + MAC × 16 = 102 字节。
	PacketLen = MACLen + MACLen*Repeats
)

var (
	header  = bytes.Repeat([]byte{0xFF}, MACLen)
	zeroMAC = make(net.HardwareAddr, MACLen)
)

// ParseMagicPacket 判断 data 是否为标准 WoL 魔术包（6×0xFF + 目标 MAC 连续 16 次），
// 是则返回目标 MAC。尾部允许附带额外字节（例如 SecureOn 密码）。
func ParseMagicPacket(data []byte) (net.HardwareAddr, bool) {
	if len(data) < PacketLen || !bytes.Equal(data[:MACLen], header) {
		return nil, false
	}
	mac := data[MACLen : MACLen+MACLen]
	for i := 1; i < Repeats; i++ {
		off := MACLen + i*MACLen
		if !bytes.Equal(mac, data[off:off+MACLen]) {
			return nil, false
		}
	}
	// 复制一份，避免引用接收缓冲区
	out := make(net.HardwareAddr, MACLen)
	copy(out, mac)
	return out, true
}

// FormatMAC 把 MAC 规范化为 12 位大写无分隔符的字符串，例如 "AABBCCDDEE01"。
func FormatMAC(mac net.HardwareAddr) string {
	return strings.ToUpper(hex.EncodeToString(mac))
}

// PrettyMAC 以 AA:BB:CC:DD:EE:01 的形式显示 MAC。
func PrettyMAC(mac net.HardwareAddr) string {
	return mac.String()
}

// NormalizeMAC 把任意常见写法的 MAC（带冒号/横线/点/下划线、小写、首尾空白）规范化，
// 非法输入返回空字符串。
func NormalizeMAC(s string) string {
	var b strings.Builder
	for _, c := range strings.TrimSpace(s) {
		switch {
		case c == ':' || c == '-' || c == '.' || c == '_' || c == ' ':
			continue
		case (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F'):
			b.WriteRune(c)
		default:
			return ""
		}
	}
	out := strings.ToUpper(b.String())
	if len(out) != MACLen*2 {
		return ""
	}
	return out
}

// LocalMACs 返回本机所有网卡的 MAC（已规范化）。每次调用都重新枚举，以反映网卡插拔/启用状态。
func LocalMACs() (map[string]net.HardwareAddr, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	m := make(map[string]net.HardwareAddr)
	for _, ifi := range ifaces {
		if len(ifi.HardwareAddr) == MACLen && !bytes.Equal(ifi.HardwareAddr, zeroMAC) {
			m[FormatMAC(ifi.HardwareAddr)] = ifi.HardwareAddr
		}
	}
	return m, nil
}
