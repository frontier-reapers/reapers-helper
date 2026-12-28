//go:build windows

package main

import (
	_ "embed"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

//go:embed build/windows/icon.ico
var windowsAppIconICO []byte

var (
	modUser32                 = windows.NewLazySystemDLL("user32.dll")
	procGetSystemMetrics      = modUser32.NewProc("GetSystemMetrics")
	procCreateIconFromResEx   = modUser32.NewProc("CreateIconFromResourceEx")
	procEnumWindows           = modUser32.NewProc("EnumWindows")
	procGetWindowThreadProcID = modUser32.NewProc("GetWindowThreadProcessId")
	procGetClassNameW         = modUser32.NewProc("GetClassNameW")
	procSendMessageW          = modUser32.NewProc("SendMessageW")
	procDestroyIcon           = modUser32.NewProc("DestroyIcon")
	procShowWindow            = modUser32.NewProc("ShowWindow")
	procIsIconic              = modUser32.NewProc("IsIconic")
	procBringWindowToTop      = modUser32.NewProc("BringWindowToTop")
	procSetForegroundWindow   = modUser32.NewProc("SetForegroundWindow")
)

const (
	smCxIcon   = 11
	smCyIcon   = 12
	smCxSmIcon = 49
	smCySmIcon = 50

	wmSetIcon = 0x0080
	iconSmall = 0
	iconBig   = 1

	iconResourceFormatVer = 0x00030000
	wailsWindowClassName  = "wailsWindow"

	swShow    = 5
	swRestore = 9
)

func getSystemMetricOr(index, fallback int) int {
	val, _, _ := procGetSystemMetrics.Call(uintptr(index))
	if val == 0 {
		return fallback
	}
	return int(val)
}

func findWailsWindowHWND() uintptr {
	targetPID := windows.GetCurrentProcessId()
	var found uintptr
	cb := windows.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		var pid uint32
		procGetWindowThreadProcID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		if pid != targetPID {
			return 1
		}
		var buf [64]uint16
		n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if n > 0 && syscall.UTF16ToString(buf[:n]) == wailsWindowClassName {
			found = hwnd
			return 0
		}
		return 1
	})
	procEnumWindows.Call(cb, 0)
	return found
}

func createIconForSize(w, h int) uintptr {
	target := w
	if h > target {
		target = h
	}
	data, err := selectICOEntry(windowsAppIconICO, target)
	if err != nil || len(data) == 0 {
		return 0
	}
	hIcon, _, _ := procCreateIconFromResEx.Call(
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)),
		1,
		iconResourceFormatVer,
		uintptr(w),
		uintptr(h),
		0,
	)
	runtime.KeepAlive(data)
	return hIcon
}

func prepareWindowIcon() {}

// applyWindowIcon attaches small and large application icons directly to the
// Wails main window via WM_SETICON so icons still appear in non-packaged builds
// (such as plain `go build` or `wails dev`) and both ICON_SMALL/ICON_BIG are set.
func applyWindowIcon() func() {
	hwnd := findWailsWindowHWND()
	if hwnd == 0 {
		return nil
	}

	smW := getSystemMetricOr(smCxSmIcon, 16)
	smH := getSystemMetricOr(smCySmIcon, 16)
	bgW := getSystemMetricOr(smCxIcon, 32)
	bgH := getSystemMetricOr(smCyIcon, 32)

	hSmall := createIconForSize(smW, smH)
	if hSmall != 0 {
		procSendMessageW.Call(hwnd, wmSetIcon, iconSmall, hSmall)
	}
	hBig := createIconForSize(bgW, bgH)
	if hBig != 0 {
		procSendMessageW.Call(hwnd, wmSetIcon, iconBig, hBig)
	}

	if hSmall == 0 && hBig == 0 {
		return nil
	}
	return func() {
		if hSmall != 0 {
			procDestroyIcon.Call(hSmall)
		}
		if hBig != 0 {
			procDestroyIcon.Call(hBig)
		}
	}
}

func focusMainWindow() {
	hwnd := findWailsWindowHWND()
	if hwnd == 0 {
		return
	}
	iconic, _, _ := procIsIconic.Call(hwnd)
	if iconic != 0 {
		procShowWindow.Call(hwnd, swRestore)
	} else {
		procShowWindow.Call(hwnd, swShow)
	}
	procBringWindowToTop.Call(hwnd)
	procSetForegroundWindow.Call(hwnd)
}

func windowsTrayIconEntry(size int) ([]byte, error) {
	return selectICOEntry(windowsAppIconICO, size)
}
