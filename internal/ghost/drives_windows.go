//go:build windows

package ghost

import "golang.org/x/sys/windows"

// localFixedDrives enumerates mounted fixed local drives (C: through Z:),
// skipping missing, removable, optical, and remote network drives to avoid stalls.
func localFixedDrives() []string {
	mask, err := windows.GetLogicalDrives()
	if err != nil || mask == 0 {
		return []string{"C:"}
	}
	var drives []string
	for letter := byte('C'); letter <= byte('Z'); letter++ {
		bit := uint32(1) << uint(letter-'A')
		if mask&bit == 0 {
			continue
		}
		root := string(letter) + `:\`
		rootPtr, ptrErr := windows.UTF16PtrFromString(root)
		if ptrErr != nil {
			continue
		}
		if windows.GetDriveType(rootPtr) == windows.DRIVE_FIXED {
			drives = append(drives, string(letter)+":")
		}
	}
	if len(drives) == 0 {
		return []string{"C:"}
	}
	return drives
}
