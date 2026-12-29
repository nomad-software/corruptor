package mem

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nomad-software/corruptor/internal/atomicfile"
)

// SavedEntry represents a bookmarked memory address for a game/app.
type SavedEntry struct {
	Label        string `json:"label"`
	Addr         uint64 `json:"addr"`
	Module       string `json:"module,omitempty"`
	ModuleOffset uint64 `json:"module_offset,omitempty"`
	Type         string `json:"type"`
	Frozen       bool   `json:"frozen"`
	FreezeValue  string `json:"freeze_value,omitempty"`
}

// Table holds saved memory locations for a specific application.
type Table struct {
	AppName string       `json:"app_name"`
	Entries []SavedEntry `json:"entries"`
}

// TablesDir returns the directory where per-app saved address tables are stored.
// It obeys $XDG_CONFIG_HOME when absolute (per the XDG Base Directory Spec),
// falling back to ~/.config/corruptor/tables.
func TablesDir() (string, error) {
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" && filepath.IsAbs(d) {
		return filepath.Join(d, "corruptor", "tables"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("config dir: %w", err)
	}
	return filepath.Join(home, ".config", "corruptor", "tables"), nil
}

// TablePath returns the JSON file path for an application's saved addresses.
func TablePath(appName string) (string, error) {
	dir, err := TablesDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, sanitizeFilename(appName)+".json"), nil
}

func sanitizeFilename(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	res := strings.Trim(b.String(), "._")
	if res == "" {
		return "default"
	}
	return res
}

// SaveTable writes a Table to path atomically, creating parent directories if needed.
func SaveTable(path string, tbl Table) error {
	data, err := json.MarshalIndent(tbl, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal table: %w", err)
	}
	return atomicfile.Write(path, append(data, '\n'), 0o644)
}

// LoadTable loads a Table from path. Returns an empty Table with nil error if file does not exist.
func LoadTable(path string) (Table, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Table{}, false, nil
		}
		return Table{}, false, fmt.Errorf("read table: %w", err)
	}
	var tbl Table
	if err := json.Unmarshal(data, &tbl); err != nil {
		return Table{}, false, fmt.Errorf("parse table: %w", err)
	}
	return tbl, true, nil
}

// ResolveSavedAddress resolves a SavedEntry against current process mappings.
// If the entry recorded a module+offset and that module is loaded, it computes
// the ASLR-adjusted address; otherwise it falls back to the saved raw address.
func ResolveSavedAddress(entry SavedEntry, bases map[string]uint64) (addr uint64, byModule bool) {
	if entry.Module != "" {
		if base, ok := bases[entry.Module]; ok {
			return base + entry.ModuleOffset, true
		}
	}
	return entry.Addr, false
}
