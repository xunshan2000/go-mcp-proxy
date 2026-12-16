package main

import (
	"encoding/binary"
	"net/netip"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var getExtendedTCPTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

// Match the client side of the exact loopback connection, not the server socket.
func localDashboardOwner(client, server netip.AddrPort) bool {
	if !client.Addr().Is4() || !server.Addr().Is4() {
		return false
	}
	const tcpTableOwnerPIDConnections = 4
	const established = 5
	size := uint32(16384)
	for range 3 {
		table := make([]byte, size)
		rc, _, _ := getExtendedTCPTable.Call(uintptr(unsafe.Pointer(&table[0])), uintptr(unsafe.Pointer(&size)),
			0, windows.AF_INET, tcpTableOwnerPIDConnections, 0)
		if rc == uintptr(windows.ERROR_INSUFFICIENT_BUFFER) {
			continue
		}
		if rc != 0 {
			return false
		}
		// MIB_TCPTABLE_OWNER_PID: DWORD count followed by six-DWORD rows.
		count := binary.LittleEndian.Uint32(table)
		for row := table[4:]; count > 0 && len(row) >= 24; row, count = row[24:], count-1 {
			if binary.LittleEndian.Uint32(row) == established &&
				[4]byte(row[4:8]) == client.Addr().As4() && binary.BigEndian.Uint16(row[8:]) == client.Port() &&
				[4]byte(row[12:16]) == server.Addr().As4() && binary.BigEndian.Uint16(row[16:]) == server.Port() {
				return sameUserBrowser(binary.LittleEndian.Uint32(row[20:]))
			}
		}
		break
	}
	return false
}

func sameUserBrowser(pid uint32) bool {
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(process)
	// Local tunnels and reverse proxies may also run under the gateway account.
	var image [1024]uint16
	size := uint32(len(image))
	if windows.QueryFullProcessImageName(process, 0, &image[0], &size) != nil {
		return false
	}
	switch strings.ToLower(filepath.Base(windows.UTF16ToString(image[:size]))) {
	case "chrome.exe", "msedge.exe", "firefox.exe", "brave.exe", "opera.exe", "vivaldi.exe", "msedgewebview2.exe":
	default:
		return false
	}
	var token windows.Token
	if windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token) != nil {
		return false
	}
	defer token.Close()
	peer, err := token.GetTokenUser()
	if err != nil {
		return false
	}
	self, err := windows.GetCurrentProcessToken().GetTokenUser()
	return err == nil && self.User.Sid.Equals(peer.User.Sid)
}
