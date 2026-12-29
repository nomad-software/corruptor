package ui

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nomad-software/corruptor/internal/config"
	"github.com/nomad-software/corruptor/internal/mem"

	"github.com/nomad-software/qute"
	"github.com/nomad-software/qute/qtcore"
	"github.com/nomad-software/qute/qtwidgets"
	"github.com/nomad-software/qute/qutetest"
)

func TestMain(m *testing.M) {
	if os.Getenv("CORRUPTOR_UI_TARGET") == "1" {
		runUITargetHelper()
		os.Exit(0)
	}
	qutetest.TestMain(m)
}

var uiTargetHealth *int32

func runUITargetHelper() {
	h := int32(133742)
	uiTargetHealth = &h
	fmt.Printf("READY %d\n", os.Getpid())
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "SET":
			v, _ := strconv.ParseInt(fields[1], 10, 32)
			*uiTargetHealth = int32(v)
			fmt.Printf("OK %d\n", *uiTargetHealth)
		case "GET":
			fmt.Printf("HEALTH %d\n", *uiTargetHealth)
		case "QUIT":
			return
		}
	}
}

func startUITarget(t *testing.T) (proc mem.Process, send func(string) string, cleanup func()) {
	t.Helper()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "CORRUPTOR_UI_TARGET=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(stdout)
	line, err := r.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "READY ") {
		_ = cmd.Process.Kill()
		t.Fatalf("helper failed to start: line=%q err=%v", line, err)
	}
	send = func(msg string) string {
		t.Helper()
		if _, err := io.WriteString(stdin, msg+"\n"); err != nil {
			t.Fatal(err)
		}
		resp, err := r.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(resp)
	}
	cleanup = func() {
		_, _ = io.WriteString(stdin, "QUIT\n")
		_ = stdin.Close()
		_ = cmd.Wait()
	}
	return mem.Process{
		PID:         cmd.Process.Pid,
		Name:        "Hades.exe",
		DisplayName: "Hades.exe",
		Cmdline:     `C:\Program Files (x86)\Steam\steamapps\common\Hades\x64\Hades.exe`,
		RSSBytes:    2147483648,
		IsProton:    true,
	}, send, cleanup
}

func TestEndToEndScanWriteSaveAndScreenshot(t *testing.T) {
	proc, send, cleanup := startUITarget(t)
	defer cleanup()

	tmpDir := t.TempDir()
	shotPath := os.Getenv("CORRUPTOR_TEST_SCREENSHOT")
	if shotPath == "" {
		shotPath = filepath.Join(tmpDir, "corruptor.png")
	}

	qutetest.Run(t, func() {
		w := NewWindow(Options{
			ConfigPath: filepath.Join(tmpDir, "config.json"),
			ListProcesses: func(bool) ([]mem.Process, error) {
				return []mem.Process{
					proc,
					{PID: 99991, DisplayName: "firefox", Name: "firefox", RSSBytes: 512 * 1024 * 1024},
					{PID: 99992, DisplayName: "steam", Name: "steam", RSSBytes: 320 * 1024 * 1024},
				}, nil
			},
			TablePath: func(appName string) (string, error) {
				return filepath.Join(tmpDir, appName+".json"), nil
			},
		})
		defer w.Delete()
		w.Show()

		if w.ProcTable.RowCount() != 3 {
			t.Fatalf("ProcTable rows = %d, want 3", w.ProcTable.RowCount())
		}

		// Select Hades.exe and click Attach.
		w.ProcTable.SelectRow(0)
		qutetest.Click(w.AttachBtn)
		if !strings.Contains(w.AttachedLabel.Text(), "Hades.exe") {
			t.Fatalf("AttachedLabel = %q, want Hades.exe", w.AttachedLabel.Text())
		}

		// First Scan in Auto mode for 133742.
		qutetest.Type(w.ScanValueEdit, "133742")
		qutetest.Click(w.FirstScanBtn)
		if !qutetest.WaitFor(func() bool {
			return !w.scanning && w.HistoryList.Count() == 1
		}, 15*time.Second) {
			t.Fatalf("First Scan did not finish in time")
		}
		if w.ResultsTable.RowCount() == 0 {
			t.Fatalf("expected >0 results after First Scan")
		}

		// Mutate value in target process and Next Scan for 246810.
		send("SET 246810")
		w.ScanValueEdit.Clear()
		qutetest.Type(w.ScanValueEdit, "246810")
		qutetest.Click(w.NextScanBtn)
		if !qutetest.WaitFor(func() bool {
			return !w.scanning && w.HistoryList.Count() == 2
		}, 15*time.Second) {
			t.Fatalf("Next Scan did not finish in time")
		}
		if w.ResultsTable.RowCount() == 0 {
			t.Fatalf("expected >0 narrowed results after Next Scan")
		}

		// Pick the Int32 row, write 999999 to RAM, and bookmark it.
		targetRow := -1
		for row := 0; row < w.ResultsTable.RowCount(); row++ {
			if w.ResultsTable.Item(row, 1).Text() == "Int32" {
				targetRow = row
				break
			}
		}
		if targetRow < 0 {
			t.Fatalf("could not find Int32 match in ResultsTable")
		}
		w.ResultsTable.SelectRow(targetRow)
		w.selectMatch(targetRow)

		w.NewValueEdit.Clear()
		qutetest.Type(w.NewValueEdit, "999999")
		qutetest.Click(w.WriteBtn)

		gotState := send("GET")
		if gotState != "HEALTH 999999" {
			t.Fatalf("live process memory = %q, want HEALTH 999999", gotState)
		}

		// Bookmark the found address into Saved Addresses.
		qutetest.Click(w.SaveAddrBtn)
		if w.SavedTable.RowCount() != 1 {
			t.Fatalf("SavedTable rows = %d, want 1", w.SavedTable.RowCount())
		}

		// Verify persistence file was written.
		if _, err := os.Stat(filepath.Join(tmpDir, "Hades.exe.json")); err != nil {
			t.Fatalf("expected saved table file: %v", err)
		}

		// Render screenshot for visual verification.
		if err := qute.SaveScreenshot(w.Win, shotPath); err != nil {
			t.Fatalf("SaveScreenshot failed: %v", err)
		}
		t.Logf("Saved screenshot to %s", shotPath)
	})
}

func TestScreenshot(t *testing.T) {
	shotPath := os.Getenv("CORRUPTOR_SCREENSHOT")
	if shotPath == "" {
		shotPath = filepath.Join(t.TempDir(), "screenshot.png")
	}

	proc, send, cleanup := startUITarget(t)
	defer cleanup()
	tmpDir := t.TempDir()

	qutetest.Run(t, func() {
		w := NewWindow(Options{
			ConfigPath: filepath.Join(tmpDir, "config.json"),
			ListProcesses: func(bool) ([]mem.Process, error) {
				return []mem.Process{
					proc,
					{PID: 42108, DisplayName: "EldenRing.exe", Name: "EldenRing.exe", RSSBytes: 4294967296, IsProton: true},
					{PID: 19042, DisplayName: "firefox", Name: "firefox", RSSBytes: 712 * 1024 * 1024},
					{PID: 15810, DisplayName: "steam", Name: "steam", RSSBytes: 340 * 1024 * 1024},
				}, nil
			},
			TablePath: func(appName string) (string, error) {
				return filepath.Join(tmpDir, appName+".json"), nil
			},
		})
		defer w.Delete()
		w.Show()

		w.ProcTable.SelectRow(0)
		qutetest.Click(w.AttachBtn)

		qutetest.Type(w.ScanValueEdit, "133742")
		qutetest.Click(w.FirstScanBtn)
		if !qutetest.WaitFor(func() bool {
			return !w.scanning && w.HistoryList.Count() == 1
		}, 15*time.Second) {
			t.Fatalf("First Scan timed out")
		}

		send("SET 246810")
		w.ScanValueEdit.Clear()
		qutetest.Type(w.ScanValueEdit, "246810")
		qutetest.Click(w.NextScanBtn)
		if !qutetest.WaitFor(func() bool {
			return !w.scanning && w.HistoryList.Count() == 2
		}, 15*time.Second) {
			t.Fatalf("Next Scan timed out")
		}

		for row := 0; row < w.ResultsTable.RowCount(); row++ {
			if w.ResultsTable.Item(row, 1).Text() == "Int32" {
				w.ResultsTable.SelectRow(row)
				w.selectMatch(row)
				break
			}
		}
		w.NewValueEdit.Clear()
		qutetest.Type(w.NewValueEdit, "999999")
		qutetest.Click(w.WriteBtn)
		qutetest.Click(w.SaveAddrBtn)

		if err := qute.SaveScreenshot(w.Win, shotPath); err != nil {
			t.Fatalf("SaveScreenshot failed: %v", err)
		}
		t.Logf("Wrote screenshot to %s", shotPath)
	})
}

func TestSettingsDialogShortcutsAndPersistence(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.json")
	shotPath := os.Getenv("CORRUPTOR_SETTINGS_SCREENSHOT")

	qutetest.Run(t, func() {
		w := NewWindow(Options{
			ConfigPath: cfgPath,
			ListProcesses: func(bool) ([]mem.Process, error) {
				return nil, nil
			},
		})
		defer w.Delete()

		if got := w.Action("first_scan").Shortcut().ToString(); got != "Ctrl+F" {
			t.Fatalf("default first_scan shortcut = %q, want Ctrl+F", got)
		}
		if got := w.Action("settings").Shortcut().ToString(); got != "Ctrl+," {
			t.Fatalf("default settings shortcut = %q, want Ctrl+,", got)
		}

		s := w.newSettingsDialog()
		defer s.dlg.Delete()
		s.tabs.SetCurrentIndex(1) // Keyboard Shortcuts tab
		s.dlg.Show()

		if shotPath != "" {
			if err := qute.SaveScreenshot(s.dlg, shotPath); err != nil {
				t.Fatalf("SaveScreenshot settings dialog: %v", err)
			}
		}

		// Update first_scan shortcut and live refresh interval.
		edit := s.shortcutEdits["first_scan"]
		if edit == nil {
			t.Fatalf("shortcut_first_scan widget not found")
		}
		edit.SetKeySequence(keySequence("Ctrl+Shift+F"))
		s.refreshSpin.SetValue(250)

		if !s.apply() {
			t.Fatalf("settings apply returned false")
		}

		if got := w.Action("first_scan").Shortcut().ToString(); got != "Ctrl+Shift+F" {
			t.Fatalf("updated first_scan shortcut = %q, want Ctrl+Shift+F", got)
		}
		if got := w.refreshTimer.Interval(); got != 250 {
			t.Fatalf("refreshTimer interval = %d, want 250", got)
		}

		loaded, err := config.Load(cfgPath)
		if err != nil {
			t.Fatalf("config.Load: %v", err)
		}
		if loaded.Keybindings["first_scan"] != "Ctrl+Shift+F" || loaded.LiveRefreshMS != 250 {
			t.Fatalf("persisted config = %+v", loaded)
		}

		// Restore Defaults button resets shortcut edits.
		qutetest.Click(s.restoreBtn)
		if got := edit.KeySequence().ToString(); got != "Ctrl+F" {
			t.Fatalf("after Restore Defaults: %q, want Ctrl+F", got)
		}
	})
}

func TestWindowSizeSavedAndRestored(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.json")

	qutetest.Run(t, func() {
		w1 := NewWindow(Options{
			ConfigPath: cfgPath,
			ListProcesses: func(bool) ([]mem.Process, error) {
				return nil, nil
			},
		})
		w1.Show()
		w1.Win.Resize(1240, 820)
		w1.Win.Close()
		w1.Delete()

		loaded, err := config.Load(cfgPath)
		if err != nil {
			t.Fatalf("config.Load: %v", err)
		}
		if loaded.WindowWidth != 1240 || loaded.WindowHeight != 820 {
			t.Fatalf("saved geometry = (%d, %d), want (1240, 820)", loaded.WindowWidth, loaded.WindowHeight)
		}

		w2 := NewWindow(Options{
			ConfigPath: cfgPath,
			ListProcesses: func(bool) ([]mem.Process, error) {
				return nil, nil
			},
		})
		defer w2.Delete()
		if w2.Win.Width() != 1240 || w2.Win.Height() != 820 {
			t.Fatalf("restored geometry = (%d, %d), want (1240, 820)", w2.Win.Width(), w2.Win.Height())
		}
	})
}

func TestSavedSelectionFreezeLiveRefreshUndoResetAndActions(t *testing.T) {
	proc, send, cleanup := startUITarget(t)
	defer cleanup()

	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.json")
	tablePath := func(appName string) (string, error) {
		return filepath.Join(tmpDir, appName+".json"), nil
	}

	qutetest.Run(t, func() {
		w := NewWindow(Options{
			ConfigPath: cfgPath,
			TablePath:  tablePath,
			ListProcesses: func(bool) ([]mem.Process, error) {
				return []mem.Process{
					proc,
					{PID: 99991, DisplayName: "firefox", Name: "firefox", RSSBytes: 512 * 1024 * 1024},
				}, nil
			},
		})
		defer w.Delete()
		w.Show()

		// Filter process list to "hades" -> 1 row.
		qutetest.Type(w.ProcFilter, "hades")
		if w.ProcTable.RowCount() != 1 {
			t.Fatalf("filtered ProcTable rows = %d, want 1", w.ProcTable.RowCount())
		}

		// Attach via menu action.
		w.ProcTable.SelectRow(0)
		w.Action("attach_process").Trigger()

		// First Scan via menu action.
		w.Action("focus_scan").Trigger()
		qutetest.Type(w.ScanValueEdit, "133742")
		w.Action("first_scan").Trigger()
		if !qutetest.WaitFor(func() bool {
			return !w.scanning && w.HistoryList.Count() == 1
		}, 15*time.Second) {
			t.Fatalf("First Scan timed out")
		}

		// Mutate and Next Scan via menu action.
		send("SET 246810")
		w.ScanValueEdit.Clear()
		qutetest.Type(w.ScanValueEdit, "246810")
		w.Action("next_scan").Trigger()
		if !qutetest.WaitFor(func() bool {
			return !w.scanning && w.HistoryList.Count() == 2
		}, 15*time.Second) {
			t.Fatalf("Next Scan timed out")
		}

		// Select Int32 match and bookmark via menu action.
		for row := 0; row < w.ResultsTable.RowCount(); row++ {
			if w.ResultsTable.Item(row, 1).Text() == "Int32" {
				w.ResultsTable.SelectRow(row)
				break
			}
		}
		w.Action("save_address").Trigger()
		if w.SavedTable.RowCount() != 1 {
			t.Fatalf("SavedTable rows = %d, want 1", w.SavedTable.RowCount())
		}

		// Regression test: selecting a SavedTable row must NOT bounce back to ResultsTable!
		w.SavedTable.SelectRow(0)
		if w.selSource != selectSaved || w.selIndex != 0 {
			t.Fatalf("selection after clicking SavedTable = (%v, %d), want (selectSaved, 0)", w.selSource, w.selIndex)
		}

		// Write a new value to the saved address via menu action.
		w.NewValueEdit.Clear()
		qutetest.Type(w.NewValueEdit, "555555")
		w.Action("write_value").Trigger()
		if got := send("GET"); got != "HEALTH 555555" {
			t.Fatalf("after writing saved entry: %q, want HEALTH 555555", got)
		}

		// Enable Freeze checkbox, mutate RAM in child process, and run freeze tick!
		w.SavedTable.Item(0, 0).SetCheckState(qtcore.Checked)
		if !w.saved[0].entry.Frozen {
			t.Fatalf("expected saved entry to be marked frozen")
		}
		send("SET 111111")
		w.onFreezeTick()
		if got := send("GET"); got != "HEALTH 555555" {
			t.Fatalf("freeze tick did not restore value: got %q, want HEALTH 555555", got)
		}

		// Unfreeze, mutate RAM, and verify live refresh updates BOTH tables!
		w.SavedTable.Item(0, 0).SetCheckState(qtcore.Unchecked)
		send("SET 777777")
		w.onLiveRefreshTick()
		if got := w.SavedTable.Item(0, 4).Text(); got != "777777" {
			t.Fatalf("SavedTable live value = %q, want 777777", got)
		}

		// Save & reload table via menu actions.
		w.Action("save_table").Trigger()
		w.Action("reload_table").Trigger()
		if w.SavedTable.RowCount() != 1 {
			t.Fatalf("SavedTable rows after reload = %d, want 1", w.SavedTable.RowCount())
		}

		// Undo and Reset scan via menu actions.
		w.Action("undo_scan").Trigger()
		if w.HistoryList.Count() != 1 {
			t.Fatalf("HistoryList count after Undo = %d, want 1", w.HistoryList.Count())
		}
		w.Action("reset_scan").Trigger()
		if w.HistoryList.Count() != 0 || w.ResultsTable.RowCount() != 0 {
			t.Fatalf("expected cleared scan after Reset")
		}

		// Remove saved entry via menu action.
		w.SavedTable.SelectRow(0)
		w.Action("remove_saved").Trigger()
		if w.SavedTable.RowCount() != 0 {
			t.Fatalf("SavedTable rows after remove = %d, want 0", w.SavedTable.RowCount())
		}
	})
}

func TestSettingsClashAndModalDialog(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.json")

	qutetest.Run(t, func() {
		w := NewWindow(Options{
			ConfigPath: cfgPath,
			ListProcesses: func(bool) ([]mem.Process, error) {
				return nil, nil
			},
		})
		defer w.Delete()

		// Test clash warning inside settingsDialog.apply().
		s := w.newSettingsDialog()
		defer s.dlg.Delete()
		s.shortcutEdits["first_scan"].SetKeySequence(keySequence("Ctrl+Q")) // clashes with Quit
		var warnSeen bool
		qutetest.WhenModal(t, func(modal *qtwidgets.QWidget) {
			warnSeen = true
			if dlg := qtwidgets.QDialogCast(modal); dlg != nil {
				dlg.Accept()
			}
		})
		if s.apply() {
			t.Fatalf("expected apply to fail on clashing shortcuts")
		}
		if !warnSeen {
			t.Fatalf("expected clash warning dialog to appear")
		}
		if s.tabs.CurrentIndex() != 1 {
			t.Fatalf("expected clash to switch to Keyboard Shortcuts tab (1), got %d", s.tabs.CurrentIndex())
		}

		// Test ShowSettings modal open, resize, and close persists dialog size.
		qutetest.WhenModal(t, func(modal *qtwidgets.QWidget) {
			modal.Resize(560, 580)
			if dlg := qtwidgets.QDialogCast(modal); dlg != nil {
				dlg.Reject()
			}
		})
		w.Action("settings").Trigger()

		loaded, err := config.Load(cfgPath)
		if err != nil {
			t.Fatalf("config.Load: %v", err)
		}
		if loaded.SettingsWidth != 560 || loaded.SettingsHeight != 580 {
			t.Fatalf("saved Settings size = (%d, %d), want (560, 580)", loaded.SettingsWidth, loaded.SettingsHeight)
		}
	})
}

func TestRenameAndManualAddressDialogs(t *testing.T) {
	proc, _, cleanup := startUITarget(t)
	defer cleanup()

	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.json")
	tablePath := func(appName string) (string, error) {
		return filepath.Join(tmpDir, appName+".json"), nil
	}

	qutetest.Run(t, func() {
		w := NewWindow(Options{
			ConfigPath: cfgPath,
			TablePath:  tablePath,
			ListProcesses: func(bool) ([]mem.Process, error) {
				return []mem.Process{proc}, nil
			},
		})
		defer w.Delete()
		w.Show()

		w.ProcTable.SelectRow(0)
		w.Action("attach_process").Trigger()

		// Add Manual Address opens two QInputDialogs in sequence: address, then type.
		qutetest.WhenModal(t, func(modal *qtwidgets.QWidget) {
			if dlg := qtwidgets.QInputDialogCast(modal); dlg != nil {
				dlg.SetTextValue("0x1000")
				dlg.Accept()
			}
			// Queue handler for the second modal (type picker).
			qutetest.WhenModal(t, func(modal2 *qtwidgets.QWidget) {
				if dlg2 := qtwidgets.QInputDialogCast(modal2); dlg2 != nil {
					dlg2.Accept()
				}
			})
		})
		w.Action("add_manual").Trigger()

		if w.SavedTable.RowCount() != 1 {
			t.Fatalf("SavedTable rows after manual add = %d, want 1", w.SavedTable.RowCount())
		}
		if got := w.SavedTable.Item(0, 2).Text(); got != "0x1000" {
			t.Fatalf("manual address = %q, want 0x1000", got)
		}

		// Rename Saved Address via menu action.
		w.SavedTable.SelectRow(0)
		qutetest.WhenModal(t, func(modal *qtwidgets.QWidget) {
			if dlg := qtwidgets.QInputDialogCast(modal); dlg != nil {
				dlg.SetTextValue("Player Health")
				dlg.Accept()
			}
		})
		w.Action("rename_saved").Trigger()

		if got := w.SavedTable.Item(0, 1).Text(); got != "Player Health" {
			t.Fatalf("renamed label = %q, want Player Health", got)
		}
		// Regression: renaming a currently selected saved address updates SelectedLabel immediately.
		if !strings.Contains(w.SelectedLabel.Text(), "Player Health") {
			t.Fatalf("SelectedLabel not updated after rename: %q", w.SelectedLabel.Text())
		}
		// Regression: unmapped manual address must have empty FreezeValue (not "?") and refuse freezing.
		if w.saved[0].entry.FreezeValue != "" {
			t.Fatalf("unmapped manual address FreezeValue = %q, want empty", w.saved[0].entry.FreezeValue)
		}
		w.SavedTable.Item(0, 0).SetCheckState(qtcore.Checked)
		if w.saved[0].entry.Frozen || w.SavedTable.Item(0, 0).CheckState() != qtcore.Unchecked {
			t.Fatalf("unmapped address should not stay frozen: frozen=%v state=%v", w.saved[0].entry.Frozen, w.SavedTable.Item(0, 0).CheckState())
		}
	})
}

func TestActionSpecsMatchConfigAndMenus(t *testing.T) {
	specIDs := make(map[string]bool, len(actionSpecs))
	for _, s := range actionSpecs {
		if specIDs[s.id] {
			t.Fatalf("duplicate actionSpec id %q", s.id)
		}
		specIDs[s.id] = true
		if _, ok := config.DefaultKeybindings[s.id]; !ok {
			t.Errorf("actionSpec %q missing from config.DefaultKeybindings", s.id)
		}
	}
	for id := range config.DefaultKeybindings {
		if !specIDs[id] {
			t.Errorf("config.DefaultKeybindings %q missing from actionSpecs", id)
		}
	}
	menuIDs := make(map[string]bool)
	for _, m := range menuSpecs {
		for _, id := range m.actions {
			if id == "" {
				continue
			}
			if !specIDs[id] {
				t.Errorf("menuSpec %q references unknown action %q", m.title, id)
			}
			menuIDs[id] = true
		}
	}
	for id := range specIDs {
		if !menuIDs[id] {
			t.Errorf("actionSpec %q not placed in any menu", id)
		}
	}
}

func TestUIEdgeCasesErrorPathsAndRegressions(t *testing.T) {
	proc, send, cleanup := startUITarget(t)
	defer cleanup()

	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.json")
	tablePath := func(appName string) (string, error) {
		return filepath.Join(tmpDir, appName+".json"), nil
	}

	origVersion := version
	version = "v1.2.3-0.20261229000000-abcdef123456"
	defer func() { version = origVersion }()

	qutetest.Run(t, func() {
		// NewWindow with ConfigErr, invalid small geometry, maximized flag, and failing ListProcesses.
		listErr := errors.New("proc unavailable")
		cfg := config.Default()
		cfg.WindowWidth = 100
		cfg.WindowHeight = 100
		cfg.WindowMaximized = true
		cfg.SettingsWidth = 600
		cfg.SettingsHeight = 560

		w := NewWindow(Options{
			Config:     cfg,
			ConfigPath: cfgPath,
			ConfigErr:  errors.New("test config warning"),
			ListProcesses: func(bool) ([]mem.Process, error) {
				if listErr != nil {
					return nil, listErr
				}
				return []mem.Process{proc}, nil
			},
			TablePath: tablePath,
		})
		defer w.Delete()

		if !strings.Contains(w.Win.WindowTitle(), "v1.2.2") {
			t.Fatalf("WindowTitle = %q, want plain version v1.2.2", w.Win.WindowTitle())
		}
		if w.Win.Width() < minWindowWidth || w.Win.Height() < minWindowHeight {
			t.Fatalf("expected fallback window size, got %dx%d", w.Win.Width(), w.Win.Height())
		}
		w.Show()

		// Unattached guard paths.
		w.attachSelectedProcess()
		w.onFirstScan()
		w.onWriteSelected()
		w.onAddManualAddress()
		w.saveCurrentTable(true)
		w.loadTableForAttached(true)
		w.onLiveRefreshTick()
		w.onFreezeTick()
		w.cancelScan()

		// Attaching to invalid PID shows warning modal.
		var warnSeen bool
		qutetest.WhenModal(t, func(modal *qtwidgets.QWidget) {
			warnSeen = true
			if dlg := qtwidgets.QDialogCast(modal); dlg != nil {
				dlg.Accept()
			}
		})
		w.AttachProcess(mem.Process{PID: 999999999, DisplayName: "ghost"})
		if !warnSeen {
			t.Fatalf("expected warning modal on invalid PID attach")
		}

		// Now allow process listing and refresh via menu action.
		listErr = nil
		w.Action("refresh_processes").Trigger()
		if w.ProcTable.RowCount() != 1 {
			t.Fatalf("ProcTable rows = %d, want 1", w.ProcTable.RowCount())
		}

		// Attach to live helper.
		w.ProcTable.SelectRow(0)
		w.Action("attach_process").Trigger()

		// Reload when no table exists yet (with notify=true).
		w.Action("reload_table").Trigger()

		// First Scan with invalid input sets status error without starting scan.
		w.ScanValueEdit.SetText("not-a-number")
		w.onFirstScan()
		if w.scanning {
			t.Fatalf("should not start scan on invalid input")
		}

		// onNextScan with empty history delegates to onFirstScan.
		w.ScanValueEdit.SetText("133742")
		w.TypeCombo.SetCurrentIndex(1) // Int32
		w.onNextScan()
		if !qutetest.WaitFor(func() bool {
			return !w.scanning && w.HistoryList.Count() == 1
		}, 15*time.Second) {
			t.Fatalf("delegated FirstScan timed out")
		}

		// Empty Exact NextScan input rejected cleanly.
		w.ScanValueEdit.Clear()
		w.onNextScan()
		if w.scanning {
			t.Fatalf("empty Exact NextScan should not start")
		}

		// Switch ModeCombo to Decreased -> ScanValueEdit disabled, then narrow after live refresh!
		send("SET 120000")
		w.onLiveRefreshTick()          // Must NOT break Decreased scan!
		w.ModeCombo.SetCurrentIndex(2) // ModeDecreased
		if w.ScanValueEdit.IsEnabled() {
			t.Fatalf("ScanValueEdit should be disabled for ModeDecreased")
		}
		w.onNextScan()
		if !qutetest.WaitFor(func() bool {
			return !w.scanning && w.HistoryList.Count() == 2
		}, 15*time.Second) {
			t.Fatalf("ModeDecreased NextScan timed out")
		}
		if w.ResultsTable.RowCount() == 0 {
			t.Fatalf("expected live match after Refresh + ModeDecreased")
		}

		// Double-click bookmark, then bookmark again to hit duplicate-bookmark path.
		w.ResultsTable.SelectRow(0)
		w.selectMatch(0)
		w.saveMatchToSaved(w.shownMatches[0])
		w.saveMatchToSaved(w.shownMatches[0]) // duplicate -> selects existing
		if w.SavedTable.RowCount() != 1 {
			t.Fatalf("duplicate bookmark created second row")
		}

		// Regression: change RAM value, refresh, then toggle Freeze ON -> must freeze CURRENT live value!
		send("SET 333333")
		w.onLiveRefreshTick()
		w.SavedTable.Item(0, 0).SetCheckState(qtcore.Checked)
		if w.saved[0].entry.FreezeValue != "333333" {
			t.Fatalf("FreezeValue = %q, want current live value 333333", w.saved[0].entry.FreezeValue)
		}
		send("SET 1")
		w.onFreezeTick()
		if got := send("GET"); got != "HEALTH 333333" {
			t.Fatalf("freeze tick got %q, want HEALTH 333333", got)
		}

		// Write errors: empty value, invalid value for saved and match, and no selection.
		w.SavedTable.SelectRow(0)
		w.NewValueEdit.Clear()
		w.onWriteSelected()
		w.NewValueEdit.SetText("not-an-int")
		w.onWriteSelected()
		// Valid write to frozen saved entry updates FreezeValue and persists table.
		w.NewValueEdit.SetText("444444")
		w.onWriteSelected()
		if w.saved[0].entry.FreezeValue != "444444" {
			t.Fatalf("FreezeValue after write = %q, want 444444", w.saved[0].entry.FreezeValue)
		}
		// Write invalid value to match.
		w.ResultsTable.SelectRow(0)
		w.selectMatch(0)
		w.NewValueEdit.SetText("not-an-int")
		w.onWriteSelected()
		// Clear selection and try writing.
		w.clearSelection()
		w.NewValueEdit.SetText("10")
		w.onWriteSelected()

		// Undo all the way back to empty history.
		w.onUndoScan()
		if w.HistoryList.Count() != 1 {
			t.Fatalf("expected 1 history item after first Undo")
		}
		w.onUndoScan()
		if w.HistoryList.Count() != 0 {
			t.Fatalf("expected 0 history items after second Undo")
		}

		// renderScanState with > maxDisplayMatches and Truncated=true, plus single-match auto-select.
		v10, _ := mem.EncodeValue("10", mem.TypeInt32)
		many := make([]mem.Match, maxDisplayMatches+5)
		for i := range many {
			many[i] = mem.Match{Addr: uint64(0x10000 + i*4), Type: mem.TypeInt32, Value: v10, PrevValue: v10, Region: "[heap]"}
		}
		w.renderScanState(mem.ScanStep{Step: 1, Summary: "Scan #1: 10", Count: len(many), Truncated: true, Matches: many})
		if w.ResultsTable.RowCount() != maxDisplayMatches || !strings.Contains(w.ResultsSummary.Text(), "showing first") {
			t.Fatalf("unexpected capped ResultsTable: rows=%d summary=%q", w.ResultsTable.RowCount(), w.ResultsSummary.Text())
		}
		w.renderScanState(mem.ScanStep{Step: 2, Summary: "Scan #2: 10", Count: 1, Matches: many[:1]})
		if w.selSource != selectMatch || w.selIndex != 0 {
			t.Fatalf("expected single-match auto-select, got (%v, %d)", w.selSource, w.selIndex)
		}

		// Table load edge cases: invalid type fallback + unloaded module + ASLR module + corrupt JSON.
		tPath, _ := tablePath(proc.DisplayName)
		_ = mem.SaveTable(tPath, mem.Table{
			AppName: proc.DisplayName,
			Entries: []mem.SavedEntry{
				{Label: "BadType", Addr: 0x1000, Type: "NoSuchType", Module: "missing.so", ModuleOffset: 0x10, FreezeValue: "?"},
			},
		})
		w.SavedTable.SelectRow(0)
		w.selectSaved(0)
		w.loadTableForAttached(true)
		if w.selSource != selectNone {
			t.Fatalf("expected selectSaved cleared on reload, got %v", w.selSource)
		}
		if w.SavedTable.RowCount() != 1 || !strings.Contains(w.SavedTable.Item(0, 5).Text(), "module not loaded") {
			t.Fatalf("expected module not loaded location, got rows=%d loc=%q", w.SavedTable.RowCount(), w.SavedTable.Item(0, 5).Text())
		}
		// Selecting entry with "?" value clears NewValueEdit instead of showing "?".
		w.selectSaved(0)
		if w.NewValueEdit.Text() != "" {
			t.Fatalf("expected empty NewValueEdit for unknown value, got %q", w.NewValueEdit.Text())
		}

		// Corrupt table JSON handled cleanly.
		_ = os.WriteFile(tPath, []byte("{corrupt"), 0o644)
		w.loadTableForAttached(true)

		// TablePath returning error handled cleanly.
		w.opts.TablePath = func(string) (string, error) { return "", errors.New("no table path") }
		w.saveCurrentTable(true)
		w.loadTableForAttached(true)

		// Add Manual Address error / cancel paths.
		qutetest.WhenModal(t, func(modal *qtwidgets.QWidget) {
			if dlg := qtwidgets.QInputDialogCast(modal); dlg != nil {
				dlg.SetTextValue("not-hex")
				dlg.Accept()
			}
		})
		w.onAddManualAddress()
		qutetest.WhenModal(t, func(modal *qtwidgets.QWidget) {
			if dlg := qtwidgets.QInputDialogCast(modal); dlg != nil {
				dlg.Reject()
			}
		})
		w.onAddManualAddress()
		qutetest.WhenModal(t, func(modal *qtwidgets.QWidget) {
			if dlg := qtwidgets.QInputDialogCast(modal); dlg != nil {
				dlg.SetTextValue("0x2000")
				dlg.Accept()
			}
			qutetest.WhenModal(t, func(modal2 *qtwidgets.QWidget) {
				if dlg2 := qtwidgets.QInputDialogCast(modal2); dlg2 != nil {
					dlg2.Reject()
				}
			})
		})
		w.onAddManualAddress()

		// Rename cancel & empty name paths.
		qutetest.WhenModal(t, func(modal *qtwidgets.QWidget) {
			if dlg := qtwidgets.QInputDialogCast(modal); dlg != nil {
				dlg.SetTextValue("   ")
				dlg.Accept()
			}
		})
		w.renameSaved(0)
		qutetest.WhenModal(t, func(modal *qtwidgets.QWidget) {
			if dlg := qtwidgets.QInputDialogCast(modal); dlg != nil {
				dlg.Reject()
			}
		})
		w.renameSaved(0)

		// Settings dialog: preset size, OK/Apply, ShowAllProcesses toggle, and unwritable config error.
		s := w.newSettingsDialog()
		if s.dlg.Width() != 600 || s.dlg.Height() != 560 {
			t.Fatalf("settings dialog did not restore size: %dx%d", s.dlg.Width(), s.dlg.Height())
		}
		// Toggle ShowAllProcesses via applyConfig.
		c2 := config.Default()
		c2.ShowAllProcesses = true
		c2.AlignedDefault = false
		w.applyConfig(c2)
		if !w.ShowAllCheck.IsChecked() || w.AlignedCheck.IsChecked() {
			t.Fatalf("applyConfig did not update checkboxes")
		}
		// saveSettingsSize guards: too small, unchanged, and unwritable config path.
		w.saveSettingsSize(100, 100)
		w.saveSettingsSize(w.cfg.SettingsWidth, w.cfg.SettingsHeight)
		blocker := filepath.Join(tmpDir, "blocker")
		_ = os.WriteFile(blocker, []byte("x"), 0o644)
		w.cfgPath = filepath.Join(blocker, "config.json")
		w.saveSettingsSize(640, 600)
		w.saveGeometry()

		// Settings apply with unwritable config path displays warning modal and returns false.
		var saveWarn bool
		qutetest.WhenModal(t, func(modal *qtwidgets.QWidget) {
			saveWarn = true
			if dlg := qtwidgets.QDialogCast(modal); dlg != nil {
				dlg.Accept()
			}
		})
		if s.apply() || !saveWarn {
			t.Fatalf("expected apply to fail and warn on unwritable config path")
		}
		s.dlg.Delete()
	})
}

func TestUIButtonSignalsDialogButtonsAndFreezeFallbacks(t *testing.T) {
	proc, _, cleanup := startUITarget(t)
	defer cleanup()

	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.json")
	tablePath := func(appName string) (string, error) {
		return filepath.Join(tmpDir, appName+".json"), nil
	}

	qutetest.Run(t, func() {
		w := NewWindow(Options{
			ConfigPath: cfgPath,
			TablePath:  tablePath,
			ListProcesses: func(bool) ([]mem.Process, error) {
				return []mem.Process{proc}, nil
			},
		})
		defer w.Delete()
		w.Show()

		// Button signals: Refresh, ShowAllCheck toggle.
		qutetest.Click(w.RefreshBtn)
		qutetest.Click(w.ShowAllCheck)
		qutetest.Click(w.ShowAllCheck)

		w.ProcTable.SelectRow(0)
		qutetest.Click(w.AttachBtn)

		// Press Return in ScanValueEdit to trigger FirstScan, then again to trigger NextScan.
		w.TypeCombo.SetCurrentIndex(1) // Int32
		w.ScanValueEdit.SetText("133742")
		qutetest.Key(w.ScanValueEdit, qtcore.Key_Return, qtcore.NoModifier)
		if !qutetest.WaitFor(func() bool {
			return !w.scanning && w.HistoryList.Count() == 1
		}, 15*time.Second) {
			t.Fatalf("Return-key FirstScan timed out")
		}
		liveAddr := w.shownMatches[0].Addr

		qutetest.Key(w.ScanValueEdit, qtcore.Key_Return, qtcore.NoModifier)
		if !qutetest.WaitFor(func() bool {
			return !w.scanning && w.HistoryList.Count() == 2
		}, 15*time.Second) {
			t.Fatalf("Return-key NextScan timed out")
		}

		// Clear ResultsTable selection while selectMatch is active.
		w.ResultsTable.SelectRow(0)
		w.ResultsTable.ClearSelection()
		if w.selSource != selectNone {
			t.Fatalf("expected selectNone after ResultsTable.ClearSelection, got %v", w.selSource)
		}

		// Select row and press Return in NewValueEdit to write.
		w.ResultsTable.SelectRow(0)
		w.NewValueEdit.SetText("133742")
		qutetest.Key(w.NewValueEdit, qtcore.Key_Return, qtcore.NoModifier)

		// Undo & Reset buttons.
		qutetest.Click(w.UndoBtn)
		if w.HistoryList.Count() != 1 {
			t.Fatalf("UndoBtn left %d history items", w.HistoryList.Count())
		}
		qutetest.Click(w.ResetBtn)
		if w.HistoryList.Count() != 0 {
			t.Fatalf("ResetBtn left %d history items", w.HistoryList.Count())
		}

		// Add Manual Address button with a LIVE readable address.
		qutetest.WhenModal(t, func(modal *qtwidgets.QWidget) {
			if dlg := qtwidgets.QInputDialogCast(modal); dlg != nil {
				dlg.SetTextValue(fmt.Sprintf("0x%x", liveAddr))
				dlg.Accept()
			}
			qutetest.WhenModal(t, func(modal2 *qtwidgets.QWidget) {
				if dlg2 := qtwidgets.QInputDialogCast(modal2); dlg2 != nil {
					dlg2.Accept()
				}
			})
		})
		qutetest.Click(w.AddManualBtn)
		if w.SavedTable.RowCount() != 1 || w.saved[0].lastValue != "133742" {
			t.Fatalf("manual readable add: rows=%d val=%q", w.SavedTable.RowCount(), w.saved[0].lastValue)
		}

		// EditLabelBtn, SaveTableBtn, and SavedTable.ClearSelection.
		w.SavedTable.SelectRow(0)
		qutetest.WhenModal(t, func(modal *qtwidgets.QWidget) {
			if dlg := qtwidgets.QInputDialogCast(modal); dlg != nil {
				dlg.SetTextValue("Health")
				dlg.Accept()
			}
		})
		qutetest.Click(w.EditLabelBtn)
		qutetest.Click(w.SaveTableBtn)
		w.SavedTable.ClearSelection()
		if w.selSource != selectNone {
			t.Fatalf("expected selectNone after SavedTable.ClearSelection, got %v", w.selSource)
		}

		// Exercise ASLR + Frozen rendering in renderSavedTable and Freeze fallback branches.
		w.saved[0].entry.Module = "game.bin"
		w.saved[0].entry.ModuleOffset = 0x100
		w.saved[0].byModule = true
		w.saved[0].entry.Frozen = true
		w.renderSavedTable()
		if !strings.Contains(w.SavedTable.Item(0, 5).Text(), "(ASLR)") {
			t.Fatalf("expected ASLR location text, got %q", w.SavedTable.Item(0, 5).Text())
		}
		// Freeze fallback 1: lastValue="?" with existing FreezeValue.
		w.saved[0].lastValue = "?"
		w.saved[0].entry.FreezeValue = "777"
		w.selectSaved(0)
		if w.NewValueEdit.Text() != "777" {
			t.Fatalf("selectSaved fallback FreezeValue = %q, want 777", w.NewValueEdit.Text())
		}
		w.onToggleFreeze(0, true)
		if w.saved[0].entry.FreezeValue != "777" {
			t.Fatalf("onToggleFreeze fallback FreezeValue = %q", w.saved[0].entry.FreezeValue)
		}
		// Freeze fallback 2: lastValue="?" and FreezeValue="" reads live RAM via ReadValue.
		w.saved[0].lastValue = "?"
		w.saved[0].entry.FreezeValue = ""
		w.onToggleFreeze(0, true)
		if w.saved[0].entry.FreezeValue != "133742" {
			t.Fatalf("onToggleFreeze live read = %q, want 133742", w.saved[0].entry.FreezeValue)
		}
		// Out-of-bounds guards.
		w.onToggleFreeze(-1, true)
		w.renameSaved(-1)
		w.selectMatch(-1)
		w.selectSaved(-1)

		// RemoveSavedBtn & unwritable save table path.
		w.SavedTable.SelectRow(0)
		qutetest.Click(w.RemoveSavedBtn)
		if w.SavedTable.RowCount() != 0 {
			t.Fatalf("RemoveSavedBtn left %d rows", w.SavedTable.RowCount())
		}
		blocker := filepath.Join(tmpDir, "file_blocker")
		_ = os.WriteFile(blocker, []byte("x"), 0o644)
		w.opts.TablePath = func(string) (string, error) {
			return filepath.Join(blocker, "t.json"), nil
		}
		w.saveCurrentTable(true)

		// Settings dialog Apply and OK button signals.
		s := w.newSettingsDialog()
		qutetest.Click(s.buttons.Button(qtwidgets.QDialogButtonBoxApply))
		qutetest.Click(s.buttons.Button(qtwidgets.QDialogButtonBoxOk))
		s.dlg.Delete()

		// Busy guards while scanning==true.
		w.scanning = true
		w.onFirstScan()
		w.onNextScan()
		w.onUndoScan()
		w.onLiveRefreshTick()
		w.onFreezeTick()
		w.scanning = false

		// Quit action closes the window.
		w.Action("quit").Trigger()
	})
}
