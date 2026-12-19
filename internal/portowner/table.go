package portowner

import (
	"encoding/binary"
	"errors"
)

const (
	af_INET              = 2
	udpTableOwnerPID     = 1
	mibUDPRowOwnerPIDLen = 12 // dwLocalAddr + dwLocalPort + dwOwningPid
)

// parseUDPPIDs 解析 MIB_UDPTABLE_OWNER_PID：dwNumEntries 后跟若干 12 字节的行。
// dwLocalPort 以网络字节序存放（低 16 位），直接按大端读那两个字节就是端口号。
func parseUDPPIDs(buf []byte, port int) ([]uint32, error) {
	if len(buf) < 4 {
		return nil, errors.New("UDP 表数据不完整")
	}
	n := binary.LittleEndian.Uint32(buf[:4])
	if uint32(len(buf)-4) < n*mibUDPRowOwnerPIDLen {
		return nil, errors.New("UDP 表数据不完整")
	}
	seen := map[uint32]bool{}
	var pids []uint32
	off := 4
	for i := uint32(0); i < n; i++ {
		row := buf[off : off+mibUDPRowOwnerPIDLen]
		off += mibUDPRowOwnerPIDLen
		if int(binary.BigEndian.Uint16(row[4:6])) != port {
			continue
		}
		pid := binary.LittleEndian.Uint32(row[8:12])
		if pid == 0 || seen[pid] {
			continue
		}
		seen[pid] = true
		pids = append(pids, pid)
	}
	return pids, nil
}
