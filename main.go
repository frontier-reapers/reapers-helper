package main

import (
	"embed"
	"errors"
	"log"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/linux"
	"github.com/wailsapp/wails/v2/pkg/options/mac"

	"github.com/frontier-reapers/reapers-helper/internal/applog"
	"github.com/frontier-reapers/reapers-helper/internal/config"
	"github.com/frontier-reapers/reapers-helper/internal/singleinstance"
	"github.com/frontier-reapers/reapers-helper/internal/updater"
	"github.com/frontier-reapers/reapers-helper/internal/version"
)

//go:embed all:frontend/dist
var assets embed.FS

//go:embed build/appicon.png
var appIcon []byte

func main() {
	updater.HandleStartupHandoff()

	instanceLock, lockErr := singleinstance.Acquire("reapers-helper", nil)
	if errors.Is(lockErr, singleinstance.ErrAlreadyRunning) {
		return
	}
	if instanceLock != nil {
		defer func() {
			_ = instanceLock.Close()
		}()
	}

	closeLog, logPath, logErr := applog.SetupDefault()
	if closeLog != nil {
		defer closeLog()
	}
	if logErr != nil {
		log.Printf("WARN failed to open log file %q: %v", logPath, logErr)
	}
	log.Printf("INFO Reapers Helper started (version %s)", version.Version)
	if lockErr != nil {
		log.Printf("WARN single-instance lock unavailable: %v", lockErr)
	}

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("configuration error: %v", err)
	}

	app := NewApp(cfg)
	width, height, startState := initialWindow(app.prefs.Window)
	if instanceLock != nil {
		instanceLock.SetOnFocus(app.ShowWindow)
		app.setReleaseLockFn(func() {
			_ = instanceLock.Close()
		})
	}

	prepareWindowIcon()

	err = wails.Run(&options.App{
		Title:            "Reapers Helper",
		Width:            width,
		Height:           height,
		WindowStartState: startState,
		MinWidth:         config.MinWindowWidth,
		MinHeight:        config.MinWindowHeight,
		BackgroundColour: &options.RGBA{
			R: 17,
			G: 21,
			B: 24,
			A: 255,
		},
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		OnStartup:     app.startup,
		OnBeforeClose: app.beforeClose,
		OnShutdown:    app.shutdown,
		Bind: []any{
			app,
		},
		Linux: &linux.Options{
			Icon:        appIcon,
			ProgramName: "reapers-helper",
		},
		Mac: &mac.Options{
			About: &mac.AboutInfo{
				Title: "Reapers Helper",
				Icon:  appIcon,
			},
		},
	})
	if err != nil {
		log.Fatalf("wails error: %v", err)
	}
}
