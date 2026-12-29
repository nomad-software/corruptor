// Package desktop writes the desktop entry that lets a Linux desktop list
// Corruptor with its other applications, to be started from there and kept
// in a dock or sidebar. It has no dependency on the UI.
package desktop

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/nomad-software/corruptor/internal/atomicfile"
)

// Name is the name of the desktop entry, without its extension, and of the
// icon. main.go gives this to Qt (QGuiApplicationSetDesktopFileName) so a
// Wayland desktop matches a window to its entry.
const Name = "corruptor"

// DisplayName is the name shown in menus, window titles, and dialogs.
const DisplayName = "Corruptor"

// Executable returns the file that starts the program as it is being run: the
// AppImage it is in, if any, and otherwise the executable itself.
func Executable() (string, error) {
	if image := os.Getenv("APPIMAGE"); image != "" {
		return image, nil
	}
	path, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	return path, nil
}

// Dir returns the user's data folder ($XDG_DATA_HOME or ~/.local/share),
// which holds desktop entries (applications/) and icons (icons/).
func Dir() (string, error) {
	data := os.Getenv("XDG_DATA_HOME")
	if data == "" || !filepath.IsAbs(data) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		data = filepath.Join(home, ".local", "share")
	}
	return data, nil
}

// Entry returns the .desktop file contents for Corruptor started via exec.
func Entry(exec, class, icon string) string {
	var b strings.Builder
	b.WriteString("[Desktop Entry]\n")
	b.WriteString("Type=Application\n")
	b.WriteString("Name=" + DisplayName + "\n")
	b.WriteString("GenericName=Memory Trainer\n")
	b.WriteString("Comment=Memory scanner and trainer for single-player games\n")
	b.WriteString("Exec=" + escape(quote(exec)) + "\n")
	b.WriteString("TryExec=" + escape(exec) + "\n")
	b.WriteString("Icon=" + escape(icon) + "\n")
	b.WriteString("Categories=Utility;Development;\n")
	b.WriteString("Keywords=memory;trainer;scanner;ram;game;proton;\n")
	b.WriteString("Terminal=false\n")
	b.WriteString("StartupWMClass=" + escape(class) + "\n")
	return b.String()
}

func quote(path string) string {
	path = strings.ReplaceAll(path, "%", "%%")
	if !strings.ContainsAny(path, " \t\n\"'\\><~|&;$*?#()`") {
		return path
	}
	escaped := strings.NewReplacer(`"`, `\"`, "`", "\\`", `$`, `\$`, `\`, `\\`).Replace(path)
	return `"` + escaped + `"`
}

func escape(value string) string {
	return strings.NewReplacer(`\`, `\\`, "\n", `\n`, "\t", `\t`, "\r", `\r`).Replace(value)
}

// Install writes the user's desktop entry and icon PNG pointing at the current
// executable, skipping temporary binaries (such as those built by go run).
func Install(icon []byte) error {
	exec, err := Executable()
	if err != nil {
		return err
	}
	if temporary(exec) {
		return nil
	}
	data, err := Dir()
	if err != nil {
		return err
	}
	class := Name
	if self, err := os.Executable(); err == nil {
		class = filepath.Base(self)
	}
	return Write(data, exec, class, icon)
}

// Write writes applications/corruptor.desktop and icons/hicolor/256x256/apps/corruptor.png
// inside data, replacing them atomically only when their content differs.
func Write(data, exec, class string, icon []byte) error {
	entry := filepath.Join(data, "applications", Name+".desktop")
	image := filepath.Join(data, "icons", "hicolor", "256x256", "apps", Name+".png")
	return errors.Join(
		writeFile(image, icon),
		writeFile(entry, []byte(Entry(exec, class, image))),
	)
}

func writeFile(path string, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return nil
	}
	return atomicfile.Write(path, data, 0o644)
}

func temporary(path string) bool {
	rel, err := filepath.Rel(os.TempDir(), path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
