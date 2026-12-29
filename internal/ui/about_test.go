package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nomad-software/corruptor/internal/mem"

	"github.com/nomad-software/qute"
	"github.com/nomad-software/qute/qtcore"
	"github.com/nomad-software/qute/qtwidgets"
	"github.com/nomad-software/qute/qutetest"
)

func TestPlainVersion(t *testing.T) {
	for in, want := range map[string]string{
		"v1.2.3":                                "v1.2.3",
		"v1.15.1-0.20261027184954-00c19a9187bb": "v1.15.0",
		"v1.15.1-0.20261027184954-00c19a9187bb+dirty": "v1.15.0",
		"v1.15.0-0.20261027184954-00c19a9187bb":       "v1.15.0",
		"v2.0.0-rc.1":                                 "v2.0.0",
		"v0.0.0-20261027184954-00c19a9187bb":          "dev",
	} {
		if got := plainVersion(in); got != want {
			t.Errorf("plainVersion(%q) = %q, want %q", in, got, want)
		}
	}

	orig := version
	defer func() { version = orig }()
	version = "v1.4.2"
	if got := AppVersion(); got != "v1.4.2" {
		t.Errorf("AppVersion() with ldflags version = %q, want v1.4.2", got)
	}
	version = ""
	if got := AppVersion(); got != "dev" {
		t.Errorf("AppVersion() without version = %q, want dev", got)
	}
}

func TestAbout(t *testing.T) {
	qutetest.Run(t, func() {
		d := newAboutDialog(nil)
		defer d.DeleteLater()
		if d.version.Text() != AppVersion() {
			t.Errorf("the version shown is %q, want %q", d.version.Text(), AppVersion())
		}
		if d.WindowTitle() != "About Corruptor" {
			t.Errorf("title = %q, want %q", d.WindowTitle(), "About Corruptor")
		}
		about := aboutText()
		for _, want := range []string{"memory scanner", "Gary Willoughby", "GPLv3", "github.com/nomad-software/corruptor"} {
			if !strings.Contains(about, want) {
				t.Errorf("aboutText() does not mention %q", want)
			}
		}
		licences := licenceText()
		for _, want := range []string{qtcore.QLibraryInfoVersion().ToString(), "LGPLv3", "Qt Widgets", "qute", "GNU General Public License"} {
			if !strings.Contains(licences, want) {
				t.Errorf("the licences do not mention %s", want)
			}
		}
		d.Layout().Activate()
		if need := d.Layout().AsQLayoutItem().HeightForWidth(d.Width()); d.Height() < need {
			t.Errorf("the about box is %d high, and needs %d", d.Height(), need)
		}
		if shotPath := os.Getenv("CORRUPTOR_ABOUT_SCREENSHOT"); shotPath != "" {
			d.Show()
			qutetest.Wait(50)
			if err := qute.SaveScreenshot(d, shotPath); err != nil {
				t.Fatalf("SaveScreenshot about dialog: %v", err)
			}
		}
	})
}

func TestAboutMenuAction(t *testing.T) {
	tmpDir := t.TempDir()
	qutetest.Run(t, func() {
		w := NewWindow(Options{
			ConfigPath: filepath.Join(tmpDir, "config.json"),
			ListProcesses: func(bool) ([]mem.Process, error) {
				return nil, nil
			},
		})
		defer w.Delete()

		if got := w.Action("about").Shortcut().ToString(); got != "Ctrl+I" {
			t.Fatalf("default about shortcut = %q, want Ctrl+I", got)
		}

		var gotTitle string
		qutetest.WhenModal(t, func(modal *qtwidgets.QWidget) {
			gotTitle = modal.WindowTitle()
			if dlg := qtwidgets.QDialogCast(modal); dlg != nil {
				dlg.Accept()
			}
		})
		w.Action("about").Trigger()

		if gotTitle != "About Corruptor" {
			t.Fatalf("modal title = %q, want %q", gotTitle, "About Corruptor")
		}
	})
}

// TestAboutNamesEveryLibrary checks that the licences name every module the
// program is built with, as go.mod lists them, so that one added is not
// left out.
func TestAboutNamesEveryLibrary(t *testing.T) {
	mod, err := os.ReadFile(filepath.Join("..", "..", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	var licences string
	qutetest.Run(t, func() { licences = licenceText() })
	for line := range strings.SplitSeq(string(mod), "\n") {
		fields := strings.Fields(strings.TrimPrefix(line, "require "))
		if len(fields) < 2 || !strings.HasPrefix(fields[1], "v") || !strings.Contains(fields[0], ".") {
			continue
		}
		parts := strings.Split(fields[0], "/")
		name := parts[len(parts)-1]
		if !strings.Contains(licences, ">"+name+"</a>") {
			t.Errorf("the licences do not name %s (%s)", name, fields[0])
		}
	}
}
