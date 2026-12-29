// Package config loads and persists Corruptor's JSON settings file, including
// customizable keyboard shortcuts and scanner preferences. It has no Qt dependency.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nomad-software/corruptor/internal/atomicfile"
)

// Config holds the user's application settings.
type Config struct {
	AlignedDefault   bool `json:"aligned_default"`
	ShowAllProcesses bool `json:"show_all_processes"`
	LiveRefreshMS    int  `json:"live_refresh_ms"`
	FreezeIntervalMS int  `json:"freeze_interval_ms"`

	// Keybindings maps action IDs to Qt portable key sequences (e.g. "Ctrl+S");
	// "" leaves an action without a shortcut.
	Keybindings map[string]string `json:"keybindings"`

	// Remembered main window size and maximized state.
	WindowWidth     int  `json:"window_width"`
	WindowHeight    int  `json:"window_height"`
	WindowMaximized bool `json:"window_maximized"`

	// Remembered Settings dialog size; 0 uses Qt's size hint.
	SettingsWidth  int `json:"settings_width"`
	SettingsHeight int `json:"settings_height"`
}

const (
	MinLiveRefreshMS, MaxLiveRefreshMS       = 100, 5000
	MinFreezeIntervalMS, MaxFreezeIntervalMS = 50, 2000
)

// DefaultKeybindings maps every action ID to its default shortcut.
var DefaultKeybindings = map[string]string{
	"refresh_processes": "F5",
	"attach_process":    "Ctrl+Return",
	"save_table":        "Ctrl+S",
	"reload_table":      "Ctrl+Shift+R",
	"settings":          "Ctrl+,",
	"quit":              "Ctrl+Q",
	"first_scan":        "Ctrl+F",
	"next_scan":         "F3",
	"undo_scan":         "Ctrl+Shift+Z",
	"reset_scan":        "Ctrl+R",
	"focus_scan":        "Ctrl+L",
	"write_value":       "Ctrl+W",
	"save_address":      "Ctrl+D",
	"add_manual":        "Ctrl+M",
	"rename_saved":      "F2",
	"remove_saved":      "Ctrl+Delete",
	"about":             "Ctrl+I",
}

// Default returns the built-in settings.
func Default() *Config {
	return &Config{
		AlignedDefault:   true,
		ShowAllProcesses: false,
		LiveRefreshMS:    500,
		FreezeIntervalMS: 250,
		Keybindings:      maps.Clone(DefaultKeybindings),
		WindowWidth:      1160,
		WindowHeight:     740,
	}
}

// Dir returns the folder for the settings file: $XDG_CONFIG_HOME/corruptor
// or ~/.config/corruptor.
func Dir() string {
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" && filepath.IsAbs(d) {
		return filepath.Join(d, "corruptor")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "corruptor")
}

// Path returns the default settings file path.
func Path() string {
	return filepath.Join(Dir(), "config.json")
}

// Load reads the settings file, falling back to defaults for any missing fields.
// A missing file returns defaults with nil error.
func Load(path string) (*Config, error) {
	c := Default()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return c, nil
	}

	out := *c
	out.Keybindings = maps.Clone(c.Keybindings)
	var problems []string
	if err := json.Unmarshal(data, &out); err != nil {
		var te *json.UnmarshalTypeError
		if !errors.As(err, &te) {
			return c, fmt.Errorf("%s: %w", path, err)
		}
		problems = append(problems, fmt.Sprintf("%s: %v", path, err))
	}
	if out.Keybindings == nil {
		out.Keybindings = maps.Clone(DefaultKeybindings)
	}
	problems = append(problems, out.normalize()...)
	if len(problems) == 0 {
		return &out, nil
	}
	return &out, errors.New(strings.Join(problems, "; "))
}

func (c *Config) normalize() []string {
	var problems []string
	d := Default()
	if c.LiveRefreshMS <= 0 {
		c.LiveRefreshMS = d.LiveRefreshMS
	}
	c.LiveRefreshMS = min(max(c.LiveRefreshMS, MinLiveRefreshMS), MaxLiveRefreshMS)

	if c.FreezeIntervalMS <= 0 {
		c.FreezeIntervalMS = d.FreezeIntervalMS
	}
	c.FreezeIntervalMS = min(max(c.FreezeIntervalMS, MinFreezeIntervalMS), MaxFreezeIntervalMS)

	for action := range c.Keybindings {
		if _, ok := DefaultKeybindings[action]; !ok {
			problems = append(problems, fmt.Sprintf("unknown keybinding action %q", action))
			delete(c.Keybindings, action)
		}
	}
	for action, def := range DefaultKeybindings {
		if _, ok := c.Keybindings[action]; !ok {
			c.Keybindings[action] = def
		}
	}
	if clashes := Clashes(c.Keybindings); len(clashes) > 0 {
		var shown []string
		for _, cl := range clashes {
			shown = append(shown, cl.String())
		}
		problems = append(problems, "keybindings used by more than one action: "+strings.Join(shown, ", "))
	}
	slices.Sort(problems)
	return problems
}

func normalizeShortcut(s string) string {
	return strings.ToLower(strings.ReplaceAll(s, " ", ""))
}

// Clash describes a keyboard shortcut assigned to more than one action.
type Clash struct {
	Key     string
	Actions []string
}

func (c Clash) String() string {
	return fmt.Sprintf("%s (%s)", c.Key, strings.Join(c.Actions, ", "))
}

// Clashes returns every shortcut assigned to more than one action, sorted.
func Clashes(bindings map[string]string) []Clash {
	byKey := map[string][]string{}
	for action, key := range bindings {
		if n := normalizeShortcut(key); n != "" {
			byKey[n] = append(byKey[n], action)
		}
	}
	var out []Clash
	for _, actions := range byKey {
		if len(actions) > 1 {
			slices.Sort(actions)
			out = append(out, Clash{Key: bindings[actions[0]], Actions: actions})
		}
	}
	slices.SortFunc(out, func(a, b Clash) int { return strings.Compare(a.String(), b.String()) })
	return out
}

// SetValues merges values into the JSON settings file at path atomically,
// preserving any untouched keys.
func SetValues(path string, values map[string]any) error {
	path = atomicfile.Resolve(path)
	doc := map[string]json.RawMessage{}
	mode := os.FileMode(0o644)
	if data, err := os.ReadFile(path); err == nil {
		if len(bytes.TrimSpace(data)) > 0 {
			if err := json.Unmarshal(data, &doc); err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			if doc == nil {
				doc = map[string]json.RawMessage{}
			}
		}
		if info, err := os.Stat(path); err == nil {
			mode = info.Mode().Perm()
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	for k, v := range values {
		raw, err := json.Marshal(v)
		if err != nil {
			return fmt.Errorf("%s: %w", k, err)
		}
		doc[k] = raw
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(path, append(data, '\n'), mode)
}
