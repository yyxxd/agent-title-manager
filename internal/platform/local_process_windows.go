package platform

import (
	"encoding/binary"
	"net/netip"
	"unsafe"

	"golang.org/x/sys/windows"
)

// LocalProcess pins a host across PID reuse. Started is the raw Windows
// creation FILETIME.
type LocalProcess struct {
	Image   string
	PID     uint32
	Started uint64
}

func (p LocalProcess) Matches() bool {
	if p.PID == 0 || p.Started == 0 || p.Image == "" {
		return false
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, p.PID)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(process)
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(process, &created, &exited, &kernel, &user) != nil ||
		uint64(created.HighDateTime)<<32|uint64(created.LowDateTime) != p.Started ||
		exited.HighDateTime != 0 || exited.LowDateTime != 0 {
		return false
	}
	name := make([]uint16, 32768)
	size := uint32(len(name))
	if windows.QueryFullProcessImageName(process, 0, &name[0], &size) != nil || !SamePath(windows.UTF16ToString(name[:size]), p.Image) {
		return false
	}
	var token windows.Token
	if windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token) != nil {
		return false
	}
	defer token.Close()
	owner, err := token.GetTokenUser()
	self, selfErr := windows.GetCurrentProcessToken().GetTokenUser()
	return err == nil && selfErr == nil && owner.User.Sid.Equals(self.User.Sid)
}

var tcpTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

func LocalTCPProcess(address string, owner LocalProcess) bool {
	endpoint, err := netip.ParseAddrPort(address)
	if err != nil || endpoint.Addr() != netip.AddrFrom4([4]byte{127, 0, 0, 1}) || endpoint.Port() == 0 || !owner.Matches() {
		return false
	}
	const listenOwnerPID = 3
	var size uint32
	_, _, _ = tcpTable.Call(0, uintptr(unsafe.Pointer(&size)), 0, windows.AF_INET, listenOwnerPID, 0)
	if size < 4 || size > 4<<20 {
		return false
	}
	table := make([]byte, size)
	code, _, _ := tcpTable.Call(uintptr(unsafe.Pointer(&table[0])), uintptr(unsafe.Pointer(&size)), 0, windows.AF_INET, listenOwnerPID, 0)
	const rowSize = 24
	if code != 0 || size > uint32(len(table)) || size < 4 || binary.LittleEndian.Uint32(table) > (size-4)/rowSize {
		return false
	}
	count := int(binary.LittleEndian.Uint32(table))
	for i := 0; i < count; i++ {
		row := table[4+i*rowSize:]
		if binary.LittleEndian.Uint32(row[4:8]) == 0x0100007f && binary.BigEndian.Uint16(row[8:10]) == endpoint.Port() &&
			binary.LittleEndian.Uint32(row[20:24]) == owner.PID {
			return owner.Matches()
		}
	}
	return false
}
