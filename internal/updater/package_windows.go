//go:build windows

package updater

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modKernel32                   = windows.NewLazySystemDLL("kernel32.dll")
	procGetCurrentPackageFullName = modKernel32.NewProc("GetCurrentPackageFullName")
)

// isPackagedMSIX reports whether the current Windows process has MSIX / Store package
// identity. GetCurrentPackageFullName returns ERROR_INSUFFICIENT_BUFFER (122) or
// ERROR_SUCCESS (0) when packaged, and APPMODEL_ERROR_NO_PACKAGE (15700) when unpackaged.
func isPackagedMSIX() bool {
	if err := procGetCurrentPackageFullName.Find(); err != nil {
		return false
	}
	var length uint32
	ret, _, _ := procGetCurrentPackageFullName.Call(uintptr(unsafe.Pointer(&length)), 0)
	return ret == uintptr(windows.ERROR_SUCCESS) || ret == uintptr(windows.ERROR_INSUFFICIENT_BUFFER)
}
