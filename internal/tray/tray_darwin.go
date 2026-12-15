//go:build darwin && cgo && (dev || production)

package tray

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa
#include <stdlib.h>

extern void rhTrayStart(const void *iconBytes, int iconLen, const char *tooltip);
extern void rhTrayStop(void);
*/
import "C"

import (
	"sync"
	"unsafe"
)

var (
	darwinMu     sync.Mutex
	darwinOnShow func()
	darwinOnQuit func()
)

//export rhTrayOnShow
func rhTrayOnShow() {
	darwinMu.Lock()
	fn := darwinOnShow
	darwinMu.Unlock()
	if fn != nil {
		go fn()
	}
}

//export rhTrayOnQuit
func rhTrayOnQuit() {
	darwinMu.Lock()
	fn := darwinOnQuit
	darwinMu.Unlock()
	if fn != nil {
		go fn()
	}
}

func startPlatform(opts Options) (*Handle, error) {
	darwinMu.Lock()
	darwinOnShow = opts.OnShow
	darwinOnQuit = opts.OnQuit
	darwinMu.Unlock()

	var iconPtr unsafe.Pointer
	if len(opts.IconPNG) > 0 {
		iconPtr = unsafe.Pointer(&opts.IconPNG[0])
	}
	cTip := C.CString(opts.Tooltip)
	defer C.free(unsafe.Pointer(cTip))

	C.rhTrayStart(iconPtr, C.int(len(opts.IconPNG)), cTip)

	return &Handle{
		stopFn: func() {
			darwinMu.Lock()
			darwinOnShow = nil
			darwinOnQuit = nil
			darwinMu.Unlock()
			C.rhTrayStop()
		},
	}, nil
}
