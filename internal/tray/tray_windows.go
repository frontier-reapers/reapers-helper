//go:build windows

package tray

import (
	"fmt"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modKernel32 = windows.NewLazySystemDLL("kernel32.dll")
	modUser32   = windows.NewLazySystemDLL("user32.dll")
	modShell32  = windows.NewLazySystemDLL("shell32.dll")

	procGetModuleHandleW       = modKernel32.NewProc("GetModuleHandleW")
	procRegisterClassExW       = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW        = modUser32.NewProc("CreateWindowExW")
	procDefWindowProcW         = modUser32.NewProc("DefWindowProcW")
	procGetMessageW            = modUser32.NewProc("GetMessageW")
	procTranslateMessage       = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW       = modUser32.NewProc("DispatchMessageW")
	procPostMessageW           = modUser32.NewProc("PostMessageW")
	procPostQuitMessage        = modUser32.NewProc("PostQuitMessage")
	procDestroyWindow          = modUser32.NewProc("DestroyWindow")
	procRegisterWindowMessageW = modUser32.NewProc("RegisterWindowMessageW")
	procGetSystemMetrics       = modUser32.NewProc("GetSystemMetrics")
	procCreateIconFromResEx    = modUser32.NewProc("CreateIconFromResourceEx")
	procLoadIconW              = modUser32.NewProc("LoadIconW")
	procDestroyIcon            = modUser32.NewProc("DestroyIcon")
	procCreatePopupMenu        = modUser32.NewProc("CreatePopupMenu")
	procAppendMenuW            = modUser32.NewProc("AppendMenuW")
	procSetMenuDefaultItem     = modUser32.NewProc("SetMenuDefaultItem")
	procTrackPopupMenu         = modUser32.NewProc("TrackPopupMenu")
	procDestroyMenu            = modUser32.NewProc("DestroyMenu")
	procGetCursorPos           = modUser32.NewProc("GetCursorPos")
	procSetForegroundWindow    = modUser32.NewProc("SetForegroundWindow")
	procShellNotifyIconW       = modShell32.NewProc("Shell_NotifyIconW")
)

const (
	wmNull          = 0x0000
	wmDestroy       = 0x0002
	wmClose         = 0x0010
	wmContextMenu   = 0x007B
	wmApp           = 0x8000
	wmTrayIcon      = wmApp + 1
	wmLButtonUp     = 0x0202
	wmLButtonDblClk = 0x0203
	wmRButtonUp     = 0x0205

	nimAdd    = 0x00000000
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	mfString    = 0x00000000
	mfSeparator = 0x00000800

	tpmRightButton = 0x0002
	tpmNonotify    = 0x0080
	tpmReturnCmd   = 0x0100

	smCxSmIcon = 49
	smCySmIcon = 50

	idiApplication        = 32512
	iconResourceFormatVer = 0x00030000

	cmdShow = 1001
	cmdQuit = 1002

	trayWindowClass = "ReapersHelperTrayWindow"
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type winPoint struct {
	X int32
	Y int32
}

type winMsg struct {
	hWnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      winPoint
}

type notifyIconDataW struct {
	cbSize           uint32
	hWnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         windows.GUID
	hBalloonIcon     uintptr
}

type winTray struct {
	opts            Options
	hwnd            uintptr
	nid             notifyIconDataW
	taskbarCreated  uint32
	ownedIconHandle uintptr
}

var (
	winTrayMu      sync.Mutex
	winTrays       = map[uintptr]*winTray{}
	wndProcOnce    sync.Once
	wndProcPtr     uintptr
	classOnce      sync.Once
	classErr       error
	classInstance  uintptr
	classNameUTF16 *uint16
)

func getWndProc() uintptr {
	wndProcOnce.Do(func() {
		wndProcPtr = windows.NewCallback(trayWndProc)
	})
	return wndProcPtr
}

func registerTrayWindowClass() error {
	classOnce.Do(func() {
		hInst, _, _ := procGetModuleHandleW.Call(0)
		clsName, err := windows.UTF16PtrFromString(trayWindowClass)
		if err != nil {
			classErr = err
			return
		}
		classInstance = hInst
		classNameUTF16 = clsName
		wc := wndClassExW{
			cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
			lpfnWndProc:   getWndProc(),
			hInstance:     hInst,
			lpszClassName: clsName,
		}
		ret, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
		if ret == 0 && callErr != windows.ERROR_CLASS_ALREADY_EXISTS {
			classErr = fmt.Errorf("RegisterClassExW: %w", callErr)
		}
	})
	return classErr
}

func utf16Copy(dst []uint16, s string) {
	if len(dst) == 0 {
		return
	}
	u, err := windows.UTF16FromString(s)
	if err != nil {
		dst[0] = 0
		return
	}
	n := len(u)
	if n > len(dst) {
		n = len(dst)
	}
	copy(dst[:n], u[:n])
	dst[n-1] = 0
}

func trayWndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	winTrayMu.Lock()
	wt := winTrays[hwnd]
	winTrayMu.Unlock()

	if wt != nil {
		switch uint32(msg) {
		case wmTrayIcon:
			switch uint32(lParam & 0xFFFF) {
			case wmLButtonUp, wmLButtonDblClk:
				if wt.opts.OnShow != nil {
					go wt.opts.OnShow()
				}
				return 0
			case wmRButtonUp, wmContextMenu:
				wt.showContextMenu()
				return 0
			}
		case wmClose:
			procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&wt.nid)))
			procDestroyWindow.Call(hwnd)
			return 0
		case wmDestroy:
			procPostQuitMessage.Call(0)
			return 0
		default:
			if wt.taskbarCreated != 0 && uint32(msg) == wt.taskbarCreated {
				procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&wt.nid)))
				return 0
			}
		}
	}

	ret, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return ret
}

func (wt *winTray) showContextMenu() {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)

	showText, _ := windows.UTF16PtrFromString("Show Reapers Helper")
	quitText, _ := windows.UTF16PtrFromString("Quit Reapers Helper")
	procAppendMenuW.Call(menu, mfString, cmdShow, uintptr(unsafe.Pointer(showText)))
	procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	procAppendMenuW.Call(menu, mfString, cmdQuit, uintptr(unsafe.Pointer(quitText)))
	procSetMenuDefaultItem.Call(menu, cmdShow, 0)

	var pt winPoint
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procSetForegroundWindow.Call(wt.hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(
		menu,
		tpmRightButton|tpmReturnCmd|tpmNonotify,
		uintptr(pt.X),
		uintptr(pt.Y),
		0,
		wt.hwnd,
		0,
	)
	procPostMessageW.Call(wt.hwnd, wmNull, 0, 0)

	switch cmd {
	case cmdShow:
		if wt.opts.OnShow != nil {
			go wt.opts.OnShow()
		}
	case cmdQuit:
		if wt.opts.OnQuit != nil {
			go wt.opts.OnQuit()
		}
	}
}

func loadTrayIcon(opts Options) (hIcon uintptr, owned bool) {
	smW, _, _ := procGetSystemMetrics.Call(smCxSmIcon)
	smH, _, _ := procGetSystemMetrics.Call(smCySmIcon)
	w := int(smW)
	h := int(smH)
	if w <= 0 {
		w = 16
	}
	if h <= 0 {
		h = 16
	}
	target := w
	if h > target {
		target = h
	}
	if opts.WindowsIconData != nil {
		if data, err := opts.WindowsIconData(target); err == nil && len(data) > 0 {
			created, _, _ := procCreateIconFromResEx.Call(
				uintptr(unsafe.Pointer(&data[0])),
				uintptr(len(data)),
				1,
				iconResourceFormatVer,
				uintptr(w),
				uintptr(h),
				0,
			)
			runtime.KeepAlive(data)
			if created != 0 {
				return created, true
			}
		}
	}
	fallback, _, _ := procLoadIconW.Call(0, idiApplication)
	return fallback, false
}

func startPlatform(opts Options) (*Handle, error) {
	ready := make(chan error, 1)
	done := make(chan struct{})
	var hwndMu sync.Mutex
	var hwndVal uintptr

	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(done)

		if err := registerTrayWindowClass(); err != nil {
			ready <- err
			return
		}

		taskbarMsgPtr, _ := windows.UTF16PtrFromString("TaskbarCreated")
		taskbarMsg, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(taskbarMsgPtr)))

		winTitle, _ := windows.UTF16PtrFromString(opts.Title)
		hwnd, _, createErr := procCreateWindowExW.Call(
			0,
			uintptr(unsafe.Pointer(classNameUTF16)),
			uintptr(unsafe.Pointer(winTitle)),
			0,
			0, 0, 0, 0,
			0,
			0,
			classInstance,
			0,
		)
		if hwnd == 0 {
			ready <- fmt.Errorf("CreateWindowExW: %w", createErr)
			return
		}

		hIcon, ownedIcon := loadTrayIcon(opts)
		wt := &winTray{
			opts:            opts,
			hwnd:            hwnd,
			taskbarCreated:  uint32(taskbarMsg),
			ownedIconHandle: 0,
		}
		if ownedIcon {
			wt.ownedIconHandle = hIcon
		}
		wt.nid = notifyIconDataW{
			cbSize:           uint32(unsafe.Sizeof(notifyIconDataW{})),
			hWnd:             hwnd,
			uID:              1,
			uFlags:           nifMessage | nifIcon | nifTip,
			uCallbackMessage: wmTrayIcon,
			hIcon:            hIcon,
		}
		utf16Copy(wt.nid.szTip[:], opts.Tooltip)

		winTrayMu.Lock()
		winTrays[hwnd] = wt
		winTrayMu.Unlock()

		ok, _, addErr := procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&wt.nid)))
		if ok == 0 {
			winTrayMu.Lock()
			delete(winTrays, hwnd)
			winTrayMu.Unlock()
			procDestroyWindow.Call(hwnd)
			if wt.ownedIconHandle != 0 {
				procDestroyIcon.Call(wt.ownedIconHandle)
			}
			ready <- fmt.Errorf("%w: Shell_NotifyIconW: %v", ErrUnavailable, addErr)
			return
		}

		hwndMu.Lock()
		hwndVal = hwnd
		hwndMu.Unlock()
		ready <- nil

		var m winMsg
		for {
			ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if int32(ret) <= 0 {
				break
			}
			procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		}

		procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&wt.nid)))
		winTrayMu.Lock()
		delete(winTrays, hwnd)
		winTrayMu.Unlock()
		if wt.ownedIconHandle != 0 {
			procDestroyIcon.Call(wt.ownedIconHandle)
		}
	}()

	if err := <-ready; err != nil {
		return nil, err
	}

	return &Handle{
		stopFn: func() {
			hwndMu.Lock()
			hwnd := hwndVal
			hwndMu.Unlock()
			if hwnd != 0 {
				procPostMessageW.Call(hwnd, wmClose, 0, 0)
			}
			select {
			case <-done:
			case <-time.After(2 * time.Second):
			}
		},
	}, nil
}
