//go:build windows

package procwatch

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// detectClientOS enumerates Windows processes via CreateToolhelp32Snapshot
// without spawning tasklist.exe or flashing a console window, and queries the
// matching process image path when permitted.
func detectClientOS() (bool, string) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false, ""
	}
	defer windows.CloseHandle(snap)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return false, ""
	}

	foundRunning := false
	for {
		name := windows.UTF16ToString(entry.ExeFile[:])
		if isTargetExe(name) {
			foundRunning = true
			if exePath := queryProcessImagePath(entry.ProcessID); exePath != "" {
				return true, exePath
			}
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	return foundRunning, ""
}

func queryProcessImagePath(pid uint32) string {
	if pid == 0 {
		return ""
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(handle)

	for _, bufLen := range []uint32{1024, 32768} {
		buf := make([]uint16, bufLen)
		size := bufLen
		if err := windows.QueryFullProcessImageName(handle, 0, &buf[0], &size); err == nil && size > 0 {
			return windows.UTF16ToString(buf[:size])
		}
	}
	return ""
}
