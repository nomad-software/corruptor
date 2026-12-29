package ui

import (
	"strings"

	"github.com/nomad-software/qute/qtgui"
)

// actionSpec describes one menu action that can be triggered by a customizable
// keyboard shortcut.
type actionSpec struct {
	id    string // key in config.Keybindings
	label string // menu label (with & mnemonic)
}

// actionSpecs lists every configurable action in the order shown in the
// Settings dialog's Keyboard Shortcuts tab.
var actionSpecs = []actionSpec{
	{id: "refresh_processes", label: "&Refresh Processes"},
	{id: "attach_process", label: "&Attach Selected Process"},
	{id: "save_table", label: "&Save Address Table"},
	{id: "reload_table", label: "Re&load Address Table"},
	{id: "settings", label: "&Settings…"},
	{id: "quit", label: "&Quit"},
	{id: "first_scan", label: "&First Scan"},
	{id: "next_scan", label: "&Next Scan"},
	{id: "undo_scan", label: "&Undo Last Scan"},
	{id: "reset_scan", label: "&Reset Scan"},
	{id: "focus_scan", label: "Focus &Value Input"},
	{id: "write_value", label: "&Write New Value to RAM"},
	{id: "save_address", label: "&Bookmark Selected Address"},
	{id: "add_manual", label: "Add &Manual Address…"},
	{id: "rename_saved", label: "&Rename Saved Address…"},
	{id: "remove_saved", label: "Re&move Saved Address"},
	{id: "about", label: "&About"},
}

// menuSpecs defines the top menu bar structure; "" inserts a separator.
var menuSpecs = []struct {
	title   string
	actions []string
}{
	{
		title:   "&File",
		actions: []string{"refresh_processes", "attach_process", "", "save_table", "reload_table", "", "settings", "", "quit"},
	},
	{
		title:   "&Scan",
		actions: []string{"first_scan", "next_scan", "", "undo_scan", "reset_scan", "", "focus_scan"},
	},
	{
		title:   "&Address",
		actions: []string{"write_value", "save_address", "", "add_manual", "rename_saved", "remove_saved"},
	},
	{
		title:   "&Help",
		actions: []string{"about"},
	},
}

// plainLabel removes mnemonics and trailing ellipsis for Settings labels.
func plainLabel(label string) string {
	return strings.TrimSuffix(strings.ReplaceAll(label, "&", ""), "…")
}

// keySequence converts a portable shortcut string (e.g. "Ctrl+S") to a QKeySequence.
func keySequence(s string) *qtgui.QKeySequence {
	return qtgui.NewQKeySequenceWithKeyFull(s, qtgui.QKeySequencePortableText)
}
