package main

import (
	"embed"
	"log"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"

	"github.com/Scetrov/reapers-helper/internal/config"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("configuration error: %v", err)
	}

	app := NewApp(cfg)

	err = wails.Run(&options.App{
		Title:     "Reapers Helper",
		Width:     760,
		Height:    720,
		MinWidth:  640,
		MinHeight: 580,
		BackgroundColour: &options.RGBA{
			R: 17,
			G: 21,
			B: 24,
			A: 255,
		},
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		OnStartup:  app.startup,
		OnShutdown: app.shutdown,
		Bind: []any{
			app,
		},
	})
	if err != nil {
		log.Fatalf("wails error: %v", err)
	}
}
