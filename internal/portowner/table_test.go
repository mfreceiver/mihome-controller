package portowner

import (
	"encoding/binary"
	"reflect"
	"testing"
)

// table 构造 MIB_UDPTABLE_OWNER_PID；port 按网络字节序写入 dwLocalPort 的低 16 位。
func table(rows [][3]uint32) []byte {
	buf := make([]byte, 4+len(rows)*mibUDPRowOwnerPIDLen)
	binary.LittleEndian.PutUint32(buf[:4], uint32(len(rows)))
	off := 4
	for _, r := range rows {
		binary.LittleEndian.PutUint32(buf[off:off+4], r[0])
		binary.BigEndian.PutUint16(buf[off+4:off+6], uint16(r[1]))
		binary.LittleEndian.PutUint32(buf[off+8:off+12], r[2])
		off += mibUDPRowOwnerPIDLen
	}
	return buf
}

func TestParseUDPPIDs(t *testing.T) {
	buf := table([][3]uint32{
		{0, 7, 1234},          // 0.0.0.0:7
		{0, 9, 1234},          // 同一进程的另一个端口
		{0x0100007F, 7, 5678}, // 127.0.0.1:7
		{0, 7, 0},             // PID 0：系统未归属的条目，忽略
		{0, 7, 1234},          // 重复
		{0, 70000 & 0xFFFF, 9},
	})
	got, err := parseUDPPIDs(buf, 7)
	if err != nil {
		t.Fatal(err)
	}
	if want := []uint32{1234, 5678}; !reflect.DeepEqual(got, want) {
		t.Errorf("port 7: got %v want %v", got, want)
	}
	if got, _ := parseUDPPIDs(buf, 9); !reflect.DeepEqual(got, []uint32{1234}) {
		t.Errorf("port 9: got %v", got)
	}
	if got, _ := parseUDPPIDs(buf, 70000&0xFFFF); !reflect.DeepEqual(got, []uint32{9}) {
		t.Errorf("large port: got %v", got)
	}
	if got, _ := parseUDPPIDs(buf, 12345); len(got) != 0 {
		t.Errorf("unknown port should be empty, got %v", got)
	}
}

func TestParseUDPPIDsTruncated(t *testing.T) {
	buf := table([][3]uint32{{0, 7, 1}, {0, 7, 2}})
	for _, n := range []int{0, 3, 5, 15} {
		if _, err := parseUDPPIDs(buf[:n], 7); err == nil {
			t.Errorf("buf[:%d] 应报错", n)
		}
	}
	if _, err := parseUDPPIDs(nil, 7); err == nil {
		t.Error("nil 应报错")
	}
}
