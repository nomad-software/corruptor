package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/nomad-software/corruptor/internal/appicon"
	"github.com/nomad-software/corruptor/internal/config"
	"github.com/nomad-software/corruptor/internal/desktop"
	"github.com/nomad-software/corruptor/internal/ui"

	"github.com/nomad-software/qute"
	"github.com/nomad-software/qute/qtcore"
	"github.com/nomad-software/qute/qtgui"
)

func main() {
	cfgPath := flag.String("config", config.Path(), "settings file")
	shot := flag.String("screenshot", "", "render the window to this PNG and exit")
	tree := flag.Bool("tree", false, "with -screenshot, also print the Qt widget tree JSON")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(desktop.Name, ui.AppVersion())
		return
	}

	cfg, cfgErr := config.Load(*cfgPath)
	if errors.Is(cfgErr, os.ErrPermission) {
		fmt.Fprintln(os.Stderr, "corruptor:", cfgErr)
		os.Exit(1)
	}

	if *shot != "" && os.Getenv("QT_QPA_PLATFORM") == "" {
		_ = os.Setenv("QT_QPA_PLATFORM", "offscreen")
	}

	if *shot == "" && os.Getenv("CORRUPTOR_NO_DESKTOP_ENTRY") == "" {
		if err := desktop.Install(appicon.PNG); err != nil {
			fmt.Fprintln(os.Stderr, "corruptor: desktop entry could not be written:", err)
		}
	}

	os.Exit(qute.Main(func() {
		qtcore.QCoreApplicationSetApplicationName(desktop.Name)
		qtgui.QGuiApplicationSetDesktopFileName(desktop.Name)
		qtgui.QGuiApplicationSetWindowIcon(ui.AppIcon())

		w := ui.NewWindow(ui.Options{
			Config:     cfg,
			ConfigPath: *cfgPath,
			ConfigErr:  cfgErr,
		})
		w.Show()
		if *shot != "" {
			qute.Post(func() {
				if err := qute.SaveScreenshot(w.Win, *shot); err != nil {
					log.Fatal(err)
				}
				if *tree {
					fmt.Println(qute.DumpTree(w.Win))
				}
				qute.Quit(0)
			})
		}
	}))
}
