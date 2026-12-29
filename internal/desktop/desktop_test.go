package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteDesktopEntryAndIcon(t *testing.T) {
	dir := t.TempDir()
	png := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

	if err := Write(dir, "/opt/corruptor/corruptor", "corruptor", png); err != nil {
		t.Fatalf("Write failed: %v", err)
	}
	// Second Write with identical data is a no-op and succeeds.
	if err := Write(dir, "/opt/corruptor/corruptor", "corruptor", png); err != nil {
		t.Fatalf("second Write failed: %v", err)
	}
	// Empty icon skips writing the PNG cleanly.
	if err := writeFile(filepath.Join(dir, "empty.png"), nil); err != nil {
		t.Fatalf("writeFile empty: %v", err)
	}

	entryPath := filepath.Join(dir, "applications", "corruptor.desktop")
	iconPath := filepath.Join(dir, "icons", "hicolor", "256x256", "apps", "corruptor.png")

	gotIcon, err := os.ReadFile(iconPath)
	if err != nil {
		t.Fatalf("read icon: %v", err)
	}
	if string(gotIcon) != string(png) {
		t.Fatalf("icon bytes mismatch")
	}

	gotEntry, err := os.ReadFile(entryPath)
	if err != nil {
		t.Fatalf("read desktop entry: %v", err)
	}
	text := string(gotEntry)
	for _, want := range []string{
		"[Desktop Entry]",
		"Name=Corruptor",
		"Exec=/opt/corruptor/corruptor",
		"Icon=" + iconPath,
		"StartupWMClass=corruptor",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("desktop entry missing %q:\n%s", want, text)
		}
	}
}

func TestQuoteAndEscape(t *testing.T) {
	if got := quote("/usr/bin/corruptor"); got != "/usr/bin/corruptor" {
		t.Fatalf("plain quote = %q", got)
	}
	if got := quote(`/home/user/My Apps/100% "cool" $bin`); got != `"/home/user/My Apps/100%% \"cool\" \$bin"` {
		t.Fatalf("special quote = %q", got)
	}
	if got := escape("a\\b\nc\td\re"); got != `a\\b\nc\td\re` {
		t.Fatalf("escape = %q", got)
	}
}

func TestDirExecutableTemporaryAndInstall(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", "/tmp/my-xdg-data")
	dir, err := Dir()
	if err != nil || dir != "/tmp/my-xdg-data" {
		t.Fatalf("Dir() = (%q, %v)", dir, err)
	}

	t.Setenv("XDG_DATA_HOME", "relative")
	dir, err = Dir()
	if err != nil || !strings.HasSuffix(dir, filepath.Join(".local", "share")) {
		t.Fatalf("Dir() relative = (%q, %v)", dir, err)
	}

	if !temporary(filepath.Join(os.TempDir(), "go-build123", "corruptor")) {
		t.Fatalf("expected path in TempDir to be temporary")
	}
	if temporary("/usr/local/bin/corruptor") {
		t.Fatalf("expected /usr/local/bin/corruptor not to be temporary")
	}

	// Executable without APPIMAGE resolves current test binary.
	t.Setenv("APPIMAGE", "")
	if exe, err := Executable(); err != nil || exe == "" {
		t.Fatalf("Executable() = (%q, %v)", exe, err)
	}

	// Install skips when APPIMAGE is inside TempDir.
	dataDir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dataDir)
	t.Setenv("APPIMAGE", filepath.Join(os.TempDir(), "temp.AppImage"))
	if err := Install([]byte("pngdata")); err != nil {
		t.Fatalf("Install temp: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "applications", "corruptor.desktop")); !os.IsNotExist(err) {
		t.Fatalf("expected temp binary install to be skipped")
	}

	// Install writes when APPIMAGE is outside TempDir.
	t.Setenv("APPIMAGE", "/opt/apps/Corruptor.AppImage")
	if err := Install([]byte("pngdata")); err != nil {
		t.Fatalf("Install real: %v", err)
	}
	entryBytes, err := os.ReadFile(filepath.Join(dataDir, "applications", "corruptor.desktop"))
	if err != nil {
		t.Fatalf("expected installed desktop entry: %v", err)
	}
	if !strings.Contains(string(entryBytes), "Exec=/opt/apps/Corruptor.AppImage") {
		t.Fatalf("unexpected installed desktop entry:\n%s", entryBytes)
	}

	// Dir and Install fail cleanly when neither XDG_DATA_HOME nor HOME is set.
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("HOME", "")
	if _, err := Dir(); err == nil {
		t.Fatalf("expected Dir() error when HOME is unset")
	}
	if err := Install([]byte("pngdata")); err == nil {
		t.Fatalf("expected Install() error when Dir() fails")
	}
}

func TestPackagingDesktopFileMatchesEntry(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "packaging", "corruptor.desktop"))
	if err != nil {
		t.Fatalf("read packaging/corruptor.desktop: %v", err)
	}
	// The static packaging entry intentionally omits TryExec (used only for
	// dynamic user-local entries pointing at a specific binary path).
	var wantLines []string
	for line := range strings.SplitSeq(strings.TrimSpace(Entry(Name, Name, Name)), "\n") {
		if strings.HasPrefix(line, "TryExec=") {
			continue
		}
		wantLines = append(wantLines, line)
	}
	got := strings.TrimSpace(string(raw))
	want := strings.Join(wantLines, "\n")
	if got != want {
		t.Fatalf("packaging/corruptor.desktop out of sync with Entry():\ngot:\n%s\n\nwant:\n%s", got, want)
	}
}
