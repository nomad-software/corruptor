package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/nomad-software/corruptor/internal/appicon"
	"github.com/nomad-software/corruptor/internal/config"
	"github.com/nomad-software/corruptor/internal/desktop"
	"github.com/nomad-software/corruptor/internal/ui"

	"github.com/nomad-software/qute"
	"github.com/nomad-software/qute/qtcore"
	"github.com/nomad-software/qute/qtgui"
)

type guiConfig struct {
	cfg        *config.Config
	cfgPath    string
	cfgErr     error
	screenshot string
	tree       bool
}

type runDeps struct {
	defaultConfigPath func() string
	installDesktop    func([]byte) error
	startGUI          func(guiConfig, io.Writer, io.Writer) int
}

func defaultDeps() runDeps {
	return runDeps{
		defaultConfigPath: config.Path,
		installDesktop:    desktop.Install,
		startGUI:          runQtApp,
	}
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, defaultDeps()))
}

func run(args []string, stdout, stderr io.Writer, deps runDeps) int {
	fs := flag.NewFlagSet("corruptor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", deps.defaultConfigPath(), "settings file")
	shot := fs.String("screenshot", "", "render the window to this PNG and exit")
	tree := fs.Bool("tree", false, "with -screenshot, also print the Qt widget tree JSON")
	showVersion := fs.Bool("version", false, "print the version and exit")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *showVersion {
		_, _ = fmt.Fprintln(stdout, desktop.Name, ui.AppVersion())
		return 0
	}

	cfg, cfgErr := config.Load(*cfgPath)
	if errors.Is(cfgErr, os.ErrPermission) {
		_, _ = fmt.Fprintln(stderr, "corruptor:", cfgErr)
		return 1
	}

	if *shot != "" && os.Getenv("QT_QPA_PLATFORM") == "" {
		_ = os.Setenv("QT_QPA_PLATFORM", "offscreen")
	}

	if *shot == "" && os.Getenv("CORRUPTOR_NO_DESKTOP_ENTRY") == "" {
		if err := deps.installDesktop(appicon.PNG); err != nil {
			_, _ = fmt.Fprintln(stderr, "corruptor: desktop entry could not be written:", err)
		}
	}

	return deps.startGUI(guiConfig{
		cfg:        cfg,
		cfgPath:    *cfgPath,
		cfgErr:     cfgErr,
		screenshot: *shot,
		tree:       *tree,
	}, stdout, stderr)
}

func runQtApp(g guiConfig, stdout, stderr io.Writer) int {
	return qute.Main(func() {
		startWindow(g, stdout, stderr, qute.Quit)
	})
}

func startWindow(g guiConfig, stdout, stderr io.Writer, quit func(int)) *ui.Window {
	qtcore.QCoreApplicationSetApplicationName(desktop.Name)
	qtgui.QGuiApplicationSetDesktopFileName(desktop.Name)
	qtgui.QGuiApplicationSetWindowIcon(ui.AppIcon())

	w := ui.NewWindow(ui.Options{
		Config:     g.cfg,
		ConfigPath: g.cfgPath,
		ConfigErr:  g.cfgErr,
	})
	w.Show()
	if g.screenshot != "" {
		qute.Post(func() {
			if err := qute.SaveScreenshot(w.Win, g.screenshot); err != nil {
				_, _ = fmt.Fprintln(stderr, "corruptor:", err)
				quit(1)
				return
			}
			if g.tree {
				_, _ = fmt.Fprintln(stdout, qute.DumpTree(w.Win))
			}
			quit(0)
		})
	}
	return w
}
