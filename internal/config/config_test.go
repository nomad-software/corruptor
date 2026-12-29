package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultKeybindingsHaveNoClashes(t *testing.T) {
	if clashes := Clashes(DefaultKeybindings); len(clashes) > 0 {
		t.Fatalf("default keybindings have clashes: %v", clashes)
	}
}

func TestDirAndPath(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/tmp/custom-xdg")
	if got := Dir(); got != "/tmp/custom-xdg/corruptor" {
		t.Fatalf("Dir() with absolute XDG = %q", got)
	}
	if got := Path(); got != "/tmp/custom-xdg/corruptor/config.json" {
		t.Fatalf("Path() = %q", got)
	}

	// Relative XDG_CONFIG_HOME must be ignored per XDG spec.
	t.Setenv("XDG_CONFIG_HOME", "relative/path")
	if got := Dir(); !strings.HasSuffix(got, filepath.Join(".config", "corruptor")) {
		t.Fatalf("Dir() with relative XDG = %q", got)
	}

	t.Setenv("XDG_CONFIG_HOME", "")
	if got := Dir(); !strings.HasSuffix(got, filepath.Join(".config", "corruptor")) {
		t.Fatalf("Dir() with empty XDG = %q", got)
	}
}

func TestClashesDetection(t *testing.T) {
	bindings := map[string]string{
		"save_table": "Ctrl+S",
		"first_scan": "ctrl + s",
		"next_scan":  "F3",
		"reset_scan": "",
		"undo_scan":  "",
	}
	clashes := Clashes(bindings)
	if len(clashes) != 1 {
		t.Fatalf("expected 1 clash, got %d: %v", len(clashes), clashes)
	}
	if got := clashes[0].String(); got != "ctrl + s (first_scan, save_table)" && got != "Ctrl+S (first_scan, save_table)" {
		t.Fatalf("unexpected clash string: %q", got)
	}
}

func TestLoadAndSetValues(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "config.json")

	// Missing file returns defaults cleanly.
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load missing: %v", err)
	}
	if cfg.LiveRefreshMS != 500 || cfg.Keybindings["settings"] != "Ctrl+," {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}

	// Save partial update and verify reload merges with defaults.
	err = SetValues(path, map[string]any{
		"live_refresh_ms":  250,
		"window_width":     1280,
		"window_height":    800,
		"window_maximized": true,
		"keybindings": map[string]string{
			"first_scan": "Ctrl+Shift+F",
			"next_scan":  "F4",
		},
	})
	if err != nil {
		t.Fatalf("SetValues: %v", err)
	}

	// Second SetValues preserves previously written keys.
	if err := SetValues(path, map[string]any{"freeze_interval_ms": 150}); err != nil {
		t.Fatalf("SetValues second: %v", err)
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load saved: %v", err)
	}
	if loaded.LiveRefreshMS != 250 || loaded.FreezeIntervalMS != 150 {
		t.Fatalf("intervals = (%d, %d), want (250, 150)", loaded.LiveRefreshMS, loaded.FreezeIntervalMS)
	}
	if loaded.WindowWidth != 1280 || loaded.WindowHeight != 800 || !loaded.WindowMaximized {
		t.Fatalf("window geometry = (%d, %d, %v), want (1280, 800, true)",
			loaded.WindowWidth, loaded.WindowHeight, loaded.WindowMaximized)
	}
	if loaded.Keybindings["first_scan"] != "Ctrl+Shift+F" || loaded.Keybindings["next_scan"] != "F4" {
		t.Fatalf("custom keybindings not loaded: %+v", loaded.Keybindings)
	}
	if loaded.Keybindings["quit"] != "Ctrl+Q" {
		t.Fatalf("missing default keybinding merged: quit=%q", loaded.Keybindings["quit"])
	}
}

func TestLoadEdgeCasesAndNormalization(t *testing.T) {
	dir := t.TempDir()

	// Malformed JSON falls back to defaults and returns an error.
	badPath := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(badPath, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(badPath)
	if err == nil || cfg.LiveRefreshMS != 500 {
		t.Fatalf("expected error + default config, got cfg=%+v err=%v", cfg, err)
	}

	// Out-of-range values, null keybindings, unknown actions, and clashes.
	normPath := filepath.Join(dir, "norm.json")
	raw := `{
		"live_refresh_ms": -10,
		"freeze_interval_ms": 99999,
		"keybindings": {
			"bogus_action": "Ctrl+B",
			"first_scan": "Ctrl+Q"
		}
	}`
	if err := os.WriteFile(normPath, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(normPath)
	if err == nil {
		t.Fatalf("expected normalization warnings, got nil")
	}
	if !strings.Contains(err.Error(), "bogus_action") || !strings.Contains(err.Error(), "Ctrl+Q") {
		t.Fatalf("unexpected warnings: %v", err)
	}
	if cfg.LiveRefreshMS != 500 || cfg.FreezeIntervalMS != MaxFreezeIntervalMS {
		t.Fatalf("clamped intervals = (%d, %d)", cfg.LiveRefreshMS, cfg.FreezeIntervalMS)
	}
	if _, ok := cfg.Keybindings["bogus_action"]; ok {
		t.Fatalf("unknown action should have been removed")
	}

	// "keybindings": null restores default keybindings cleanly.
	nullPath := filepath.Join(dir, "null.json")
	if err := os.WriteFile(nullPath, []byte(`{"keybindings": null, "live_refresh_ms": "wrong"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(nullPath)
	if err == nil {
		t.Fatalf("expected type mismatch error")
	}
	if cfg.Keybindings["quit"] != "Ctrl+Q" {
		t.Fatalf("expected default keybindings restored on null")
	}

	// SetValues on a file containing "null" succeeds.
	nullDoc := filepath.Join(dir, "nulldoc.json")
	if err := os.WriteFile(nullDoc, []byte("null\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SetValues(nullDoc, map[string]any{"live_refresh_ms": 300}); err != nil {
		t.Fatalf("SetValues on null doc: %v", err)
	}

	// SetValues on invalid JSON fails.
	if err := SetValues(badPath, map[string]any{"live_refresh_ms": 300}); err == nil {
		t.Fatalf("expected SetValues to fail on malformed JSON")
	}
}
