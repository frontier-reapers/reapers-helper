// Package tray provides a minimal cross-platform system tray icon with Show and Quit actions.
package tray

import (
	"bytes"
	"errors"
	"image/png"
	"sync"
)

// ErrUnavailable is returned when the host desktop environment has no usable system tray.
var ErrUnavailable = errors.New("system tray unavailable")

// Options configures the system tray icon and callbacks.
type Options struct {
	Title           string
	Tooltip         string
	IconPNG         []byte
	WindowsIconData func(size int) ([]byte, error)
	OnShow          func()
	OnQuit          func()
}

// Handle represents a running system tray icon.
type Handle struct {
	stopOnce sync.Once
	stopFn   func()
}

// NewHandle constructs a Handle with a custom stop callback (useful for tests).
func NewHandle(stopFn func()) *Handle {
	return &Handle{stopFn: stopFn}
}

// Stop removes the tray icon and releases associated platform resources.
func (h *Handle) Stop() {
	if h == nil {
		return
	}
	h.stopOnce.Do(func() {
		if h.stopFn != nil {
			h.stopFn()
		}
	})
}

// Start creates and displays a system tray icon for the running desktop app.
func Start(opts Options) (*Handle, error) {
	if opts.Title == "" {
		opts.Title = "Reapers Helper"
	}
	if opts.Tooltip == "" {
		opts.Tooltip = opts.Title
	}
	return startPlatform(opts)
}

type argbPixmap struct {
	Width  int32
	Height int32
	Pixels []byte
}

func pngToARGBPixmap(pngBytes []byte) (argbPixmap, error) {
	if len(pngBytes) == 0 {
		return argbPixmap{}, errors.New("empty png data")
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		return argbPixmap{}, err
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return argbPixmap{}, errors.New("invalid png dimensions")
	}
	pixels := make([]byte, 0, w*h*4)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, a := img.At(x, y).RGBA()
			pixels = append(pixels, uint8(a>>8), uint8(r>>8), uint8(g>>8), uint8(bl>>8))
		}
	}
	return argbPixmap{
		Width:  int32(w),
		Height: int32(h),
		Pixels: pixels,
	}, nil
}
