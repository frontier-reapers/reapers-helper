//go:build windows

package procwatch

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// isClientRunningOS enumerates Windows processes via CreateToolhelp32Snapshot
// without spawning tasklist.exe or flashing a console window.
func isClientRunningOS() bool {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(snap)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return false
	}
	for {
		name := windows.UTF16ToString(entry.ExeFile[:])
		if isTargetExe(name) {
			return true
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	return false
}
