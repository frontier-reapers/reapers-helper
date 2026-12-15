//go:build windows

package tray

import (
	"runtime"
	"testing"
	"unsafe"
)

func TestWindowsStructSizes(t *testing.T) {
	if runtime.GOARCH == "amd64" {
		if got := unsafe.Sizeof(notifyIconDataW{}); got != 976 {
			t.Fatalf("sizeof(notifyIconDataW) = %d, want 976", got)
		}
		if got := unsafe.Sizeof(winMsg{}); got != 48 {
			t.Fatalf("sizeof(winMsg) = %d, want 48", got)
		}
	}
}

func TestUTF16CopyTruncation(t *testing.T) {
	var buf [6]uint16
	utf16Copy(buf[:], "Reapers Helper")
	if buf[len(buf)-1] != 0 {
		t.Fatalf("expected trailing NUL terminator, got %d", buf[len(buf)-1])
	}
	want := []uint16{'R', 'e', 'a', 'p', 'e', 0}
	for i, w := range want {
		if buf[i] != w {
			t.Fatalf("buf[%d] = %d, want %d", i, buf[i], w)
		}
	}
}
