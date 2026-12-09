package main

import (
	"embed"
	"log"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
)

//go:embed all:frontend
var assets embed.FS

func main() {
	app := NewApp()

	err := wails.Run(&options.App{
		Title:            "EXL3 Quantizer",
		Width:            1180,
		Height:           820,
		MinWidth:         900,
		MinHeight:        640,
		BackgroundColour: &options.RGBA{R: 18, G: 20, B: 23, A: 255},
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		OnStartup:  app.startup,
		OnShutdown: app.shutdown,
		Bind: []interface{}{
			app,
		},
		Windows: &windows.Options{
			WebviewIsTransparent: false,
			WindowIsTranslucent:  false,
			Theme:                windows.Dark,
			CustomTheme: &windows.ThemeSettings{
				DarkModeTitleBar:   windows.RGB(26, 29, 34),
				DarkModeTitleText:  windows.RGB(238, 241, 246),
				DarkModeBorder:     windows.RGB(48, 54, 64),
				LightModeTitleBar:  windows.RGB(26, 29, 34),
				LightModeTitleText: windows.RGB(238, 241, 246),
				LightModeBorder:    windows.RGB(48, 54, 64),
			},
		},
	})
	if err != nil {
		log.Fatal(err)
	}
}
