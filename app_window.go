package main

import (
	"context"
	"log"

	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/frontier-reapers/reapers-helper/internal/config"
)

// minVisiblePx keeps at least this much of a restored window on the current screen.
const minVisiblePx = 100

// wailsCtx returns the application context only when it is the one Wails passed to the lifecycle
// hooks. Wails runtime calls abort the process on any other context, so plain test contexts are rejected.
func (a *App) wailsCtx() context.Context {
	a.mu.Lock()
	ctx := a.ctx
	a.mu.Unlock()
	if ctx == nil || ctx.Value("frontend") == nil {
		return nil
	}
	return ctx
}

// windowReading is a snapshot of the live window.
type windowReading struct {
	state     config.WindowState
	maximised bool
	minimised bool
}

func (a *App) readWindow() (windowReading, bool) {
	if a.readWindowFn != nil {
		return a.readWindowFn()
	}
	ctx := a.wailsCtx()
	if ctx == nil {
		return windowReading{}, false
	}
	w, h := runtime.WindowGetSize(ctx)
	x, y := runtime.WindowGetPosition(ctx)
	return windowReading{
		state:     config.WindowState{X: x, Y: y, Width: w, Height: h},
		maximised: runtime.WindowIsMaximised(ctx),
		minimised: runtime.WindowIsMinimised(ctx),
	}, true
}

// SaveWindowState persists the window size and position. Called by the UI
// (debounced on resize and on blur) and when the window closes or the app quits.
func (a *App) SaveWindowState() {
	reading, ok := a.readWindow()
	if !ok || reading.minimised {
		return
	}
	a.prefsMu.Lock()
	defer a.prefsMu.Unlock()
	next := reading.state
	if reading.maximised {
		// Keep the last normal bounds so un-maximising restores them.
		if a.prefs.Window != nil {
			next = *a.prefs.Window
		}
		next.Maximised = true
	}
	if !next.Usable() {
		return
	}
	if a.prefs.Window != nil && *a.prefs.Window == next {
		return
	}
	prev := a.prefs.Window
	a.prefs.Window = &next
	if err := config.SavePreferences(a.prefsPath, a.prefs); err != nil {
		log.Printf("ERROR save window state %q: %v", a.prefsPath, err)
		a.prefs.Window = prev
	}
}

// restoreWindowPosition moves the window to its saved position, clamped to the current screen.
func (a *App) restoreWindowPosition() {
	a.prefsMu.Lock()
	saved := a.prefs.Window
	a.prefsMu.Unlock()
	if saved == nil || !saved.Usable() {
		return
	}
	sw, sh := a.screenSize()
	x, y := clampPosition(saved.X, saved.Y, sw, sh)
	if a.setPositionFn != nil {
		a.setPositionFn(x, y)
		return
	}
	if ctx := a.wailsCtx(); ctx != nil {
		runtime.WindowSetPosition(ctx, x, y)
	}
}

func (a *App) screenSize() (int, int) {
	if a.screenSizeFn != nil {
		return a.screenSizeFn()
	}
	ctx := a.wailsCtx()
	if ctx == nil {
		return 0, 0
	}
	screens, err := runtime.ScreenGetAll(ctx)
	if err != nil || len(screens) == 0 {
		return 0, 0
	}
	for _, s := range screens {
		if s.IsCurrent {
			return s.Width, s.Height
		}
	}
	return screens[0].Width, screens[0].Height
}

// clampPosition keeps the window's top-left inside the screen with at least
// minVisiblePx visible. Unknown screen size (0) leaves the position unchanged
// except for negative coordinates, which are not trusted without screen bounds.
func clampPosition(x, y, screenW, screenH int) (int, int) {
	if screenW <= 0 || screenH <= 0 {
		return max(x, 0), max(y, 0)
	}
	return min(max(x, 0), screenW-minVisiblePx), min(max(y, 0), screenH-minVisiblePx)
}

const (
	defaultWindowWidth  = 760
	defaultWindowHeight = 720
)

// initialWindow returns the startup size and state, restoring the saved window when usable.
func initialWindow(saved *config.WindowState) (width, height int, state options.WindowStartState) {
	if saved == nil || !saved.Usable() {
		return defaultWindowWidth, defaultWindowHeight, options.Normal
	}
	if saved.Maximised {
		state = options.Maximised
	}
	return saved.Width, saved.Height, state
}
