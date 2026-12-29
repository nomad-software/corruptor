package ui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/nomad-software/corruptor/internal/config"
	"github.com/nomad-software/corruptor/internal/desktop"
	"github.com/nomad-software/corruptor/internal/mem"

	"github.com/nomad-software/qute"
	"github.com/nomad-software/qute/qtcore"
	"github.com/nomad-software/qute/qtgui"
	"github.com/nomad-software/qute/qtwidgets"
)

const (
	maxDisplayMatches = 500
	minWindowWidth    = 400
	minWindowHeight   = 300
)

// version is set at link time via -ldflags "-X .../internal/ui.version=...".
var version string

// Options configures optional dependencies for Window (useful for testing).
type Options struct {
	Config        *config.Config
	ConfigPath    string
	ConfigErr     error
	ListProcesses func(showAll bool) ([]mem.Process, error)
	TablePath     func(appName string) (string, error)
}

type mainWindow struct {
	qtwidgets.QMainWindowBase
	win *Window
}

func (m *mainWindow) CloseEvent(ev *qtgui.QCloseEvent) {
	m.win.saveGeometry()
	m.win.cancelScan()
	if m.win.refreshTimer != nil && m.win.refreshTimer.Alive() {
		m.win.refreshTimer.Stop()
	}
	if m.win.freezeTimer != nil && m.win.freezeTimer.Alive() {
		m.win.freezeTimer.Stop()
	}
	m.Super().CloseEvent(ev)
}

type savedItem struct {
	entry        mem.SavedEntry
	resolvedAddr uint64
	byModule     bool
	lastValue    string
	vtype        mem.ValueType
}

type selectionSource int

const (
	selectNone selectionSource = iota
	selectMatch
	selectSaved
)

// Window is the main Corruptor memory trainer window.
type Window struct {
	Win *qtwidgets.QMainWindow

	// Process panel
	ProcFilter    *qtwidgets.QLineEdit
	RefreshBtn    *qtwidgets.QPushButton
	ProcTable     *qtwidgets.QTableWidget
	ShowAllCheck  *qtwidgets.QCheckBox
	AttachBtn     *qtwidgets.QPushButton
	AttachedLabel *qtwidgets.QLabel

	// Scanner controls
	ScanValueEdit  *qtwidgets.QLineEdit
	TypeCombo      *qtwidgets.QComboBox
	ModeCombo      *qtwidgets.QComboBox
	AlignedCheck   *qtwidgets.QCheckBox
	FirstScanBtn   *qtwidgets.QPushButton
	NextScanBtn    *qtwidgets.QPushButton
	UndoBtn        *qtwidgets.QPushButton
	ResetBtn       *qtwidgets.QPushButton
	ProgressBar    *qtwidgets.QProgressBar
	HistoryList    *qtwidgets.QListWidget
	ResultsSummary *qtwidgets.QLabel
	ResultsTable   *qtwidgets.QTableWidget

	// Value editor bar
	SelectedLabel *qtwidgets.QLabel
	NewValueEdit  *qtwidgets.QLineEdit
	WriteBtn      *qtwidgets.QPushButton
	SaveAddrBtn   *qtwidgets.QPushButton

	// Saved addresses table
	SavedTable     *qtwidgets.QTableWidget
	AddManualBtn   *qtwidgets.QPushButton
	EditLabelBtn   *qtwidgets.QPushButton
	RemoveSavedBtn *qtwidgets.QPushButton
	SaveTableBtn   *qtwidgets.QPushButton

	// Runtime state
	opts         Options
	cfg          *config.Config
	cfgPath      string
	acts         map[string]*qtgui.QAction
	scanner      *mem.Scanner
	allProcs     []mem.Process
	shownProcs   []mem.Process
	shownMatches []mem.Match
	saved        []savedItem

	selSource selectionSource
	selIndex  int

	scanning          bool
	scanGen           uint64
	updatingSaved     bool
	changingSelection bool
	scanCancelMu      sync.Mutex
	scanCancel        context.CancelFunc

	refreshTimer *qtcore.QTimer
	freezeTimer  *qtcore.QTimer
	monoFont     *qtgui.QFont
}

// NewWindow constructs and wires up the main Corruptor GUI window.
func NewWindow(opts Options) *Window {
	if opts.ListProcesses == nil {
		opts.ListProcesses = mem.ListProcesses
	}
	if opts.TablePath == nil {
		opts.TablePath = mem.TablePath
	}
	if opts.ConfigPath == "" {
		opts.ConfigPath = config.Path()
	}
	cfg := opts.Config
	if cfg == nil {
		var err error
		cfg, err = config.Load(opts.ConfigPath)
		if opts.ConfigErr == nil {
			opts.ConfigErr = err
		}
	}

	w := &Window{
		opts:     opts,
		cfg:      cfg,
		cfgPath:  opts.ConfigPath,
		acts:     map[string]*qtgui.QAction{},
		scanner:  mem.NewScanner(),
		selIndex: -1,
	}

	w.Win = qtwidgets.NewQMainWindowWith(&mainWindow{win: w}, nil)
	w.Win.SetObjectName("corruptorWindow")
	w.Win.SetWindowIcon(AppIcon())
	title := desktop.DisplayName + " — Memory Trainer"
	if v := AppVersion(); v != "dev" {
		title = fmt.Sprintf("%s %s — Memory Trainer", desktop.DisplayName, v)
	}
	w.Win.SetWindowTitle(title)
	width, height := cfg.WindowWidth, cfg.WindowHeight
	if width < minWindowWidth || height < minWindowHeight {
		d := config.Default()
		width, height = d.WindowWidth, d.WindowHeight
	}
	w.Win.Resize(width, height)

	w.monoFont = qtgui.NewQFontWithFamily("monospace")
	w.monoFont.SetStyleHint(qtgui.QFontMonospace)

	w.makeActions()
	w.buildMenus()
	w.buildLayout()
	w.AlignedCheck.SetChecked(cfg.AlignedDefault)
	w.ShowAllCheck.SetChecked(cfg.ShowAllProcesses)
	w.wireSignals()
	w.setupTimers()
	w.applyShortcuts()
	w.updateControlStates()
	w.RefreshProcesses()
	if opts.ConfigErr != nil {
		w.setStatus("Settings: " + opts.ConfigErr.Error())
	}

	return w
}

// Show displays the main window, restoring maximized state if saved.
func (w *Window) Show() {
	if w.cfg.WindowMaximized {
		w.Win.ShowMaximized()
	} else {
		w.Win.Show()
	}
}

// Action returns the menu QAction for the given action ID, if any.
func (w *Window) Action(id string) *qtgui.QAction {
	return w.acts[id]
}

// ShowAbout opens the modal About dialog.
func (w *Window) ShowAbout() {
	showAbout(w.Win)
}

// Delete stops background work and destroys the Qt window.
func (w *Window) Delete() {
	w.cancelScan()
	if w.Win.Alive() {
		if w.refreshTimer != nil && w.refreshTimer.Alive() {
			w.refreshTimer.Stop()
		}
		if w.freezeTimer != nil && w.freezeTimer.Alive() {
			w.freezeTimer.Stop()
		}
		w.Win.Delete()
	}
	w.scanner.Detach()
}

func (w *Window) makeActions() {
	for _, spec := range actionSpecs {
		id := spec.id
		act := qtgui.NewQActionWithText(spec.label, w.Win)
		act.SetShortcutContext(qtcore.WindowShortcut)
		w.Win.AddAction(act)
		act.OnTriggered(func(bool) { w.runAction(id) })
		w.acts[id] = act
	}
}

func (w *Window) buildMenus() {
	bar := w.Win.MenuBar()
	for _, m := range menuSpecs {
		menu := bar.AddMenuTitle(m.title)
		for _, id := range m.actions {
			if id == "" {
				menu.AddSeparator()
				continue
			}
			menu.AddAction(w.acts[id])
		}
	}
}

func (w *Window) runAction(id string) {
	switch id {
	case "refresh_processes":
		w.RefreshProcesses()
	case "attach_process":
		w.attachSelectedProcess()
	case "save_table":
		w.saveCurrentTable(true)
	case "reload_table":
		w.loadTableForAttached(true)
	case "settings":
		w.ShowSettings()
	case "quit":
		w.Win.Close()
	case "first_scan":
		w.onFirstScan()
	case "next_scan":
		w.onNextScan()
	case "undo_scan":
		w.onUndoScan()
	case "reset_scan":
		w.onResetScan()
	case "focus_scan":
		if w.ScanValueEdit.IsEnabled() {
			w.ScanValueEdit.SetFocus()
			w.ScanValueEdit.SelectAll()
		}
	case "write_value":
		w.onWriteSelected()
	case "save_address":
		if w.selSource == selectMatch && w.selIndex >= 0 && w.selIndex < len(w.shownMatches) {
			w.saveMatchToSaved(w.shownMatches[w.selIndex])
		}
	case "add_manual":
		w.onAddManualAddress()
	case "rename_saved":
		row := w.SavedTable.CurrentRow()
		if row >= 0 && row < len(w.saved) {
			w.renameSaved(row)
		}
	case "remove_saved":
		w.onRemoveSaved()
	case "about":
		w.ShowAbout()
	}
}

func (w *Window) applyShortcuts() {
	for id, act := range w.acts {
		act.SetShortcut(keySequence(w.cfg.Keybindings[id]))
	}
}

func (w *Window) applyConfig(c *config.Config) {
	showAllChanged := w.cfg == nil || w.cfg.ShowAllProcesses != c.ShowAllProcesses
	w.cfg = c
	w.applyShortcuts()
	if w.refreshTimer != nil && w.refreshTimer.Alive() {
		w.refreshTimer.SetInterval(c.LiveRefreshMS)
	}
	if w.freezeTimer != nil && w.freezeTimer.Alive() {
		w.freezeTimer.SetInterval(c.FreezeIntervalMS)
	}
	if len(w.scanner.History()) == 0 {
		w.AlignedCheck.SetChecked(c.AlignedDefault)
	}
	if showAllChanged && w.ShowAllCheck.IsChecked() != c.ShowAllProcesses {
		w.ShowAllCheck.SetChecked(c.ShowAllProcesses)
	}
}

func (w *Window) saveGeometry() {
	if !w.Win.Alive() {
		return
	}
	c := w.cfg
	maximized := w.Win.IsMaximized()
	width, height := w.Win.Width(), w.Win.Height()
	if maximized {
		g := w.Win.NormalGeometry()
		width, height = g.Width, g.Height
		if width < minWindowWidth || height < minWindowHeight {
			width, height = c.WindowWidth, c.WindowHeight
		}
	}
	if width < minWindowWidth || height < minWindowHeight {
		return
	}
	if c.WindowWidth == width && c.WindowHeight == height && c.WindowMaximized == maximized {
		return
	}
	err := config.SetValues(w.cfgPath, map[string]any{
		"window_width":     width,
		"window_height":    height,
		"window_maximized": maximized,
	})
	if err != nil {
		w.setStatus("Could not save window size: " + err.Error())
		return
	}
	c.WindowWidth, c.WindowHeight, c.WindowMaximized = width, height, maximized
}

func (w *Window) buildLayout() {
	central := qtwidgets.NewQWidget(nil)
	rootLayout := qtwidgets.NewQVBoxLayout(central)
	rootLayout.SetContentsMargins(qtcore.QMargins{Left: 8, Top: 8, Right: 8, Bottom: 8})
	rootLayout.SetSpacing(6)

	mainSplit := qtwidgets.NewQSplitterWithOrientation(qtcore.Horizontal, nil)
	mainSplit.AddWidget(w.buildProcessPanel())
	mainSplit.AddWidget(w.buildRightPanel())
	mainSplit.SetSizes([]int{330, 810})

	rootLayout.AddWidget(mainSplit)
	w.Win.SetCentralWidget(central)
	w.Win.StatusBar().ShowMessage("Select a running user app or Steam/Proton game and click Attach.")
}

func (w *Window) buildProcessPanel() *qtwidgets.QGroupBox {
	box := qtwidgets.NewQGroupBoxWithTitle("Processes", nil)
	lay := qtwidgets.NewQVBoxLayout(box)
	lay.SetSpacing(6)

	// Filter + refresh row
	topRow := qtwidgets.NewQHBoxLayout(nil)
	w.ProcFilter = qtwidgets.NewQLineEdit(nil)
	w.ProcFilter.SetPlaceholderText("Filter apps / Proton games...")
	w.ProcFilter.SetClearButtonEnabled(true)
	w.RefreshBtn = qtwidgets.NewQPushButtonWithText("Refresh", nil)
	topRow.AddWidget(w.ProcFilter)
	topRow.AddWidget(w.RefreshBtn)
	lay.AddLayout(topRow)

	// Process table
	w.ProcTable = qtwidgets.NewQTableWidgetWithRows(0, 3, nil)
	w.ProcTable.SetHorizontalHeaderLabels([]string{"Application", "PID", "RAM"})
	w.ProcTable.SetSelectionBehavior(qtwidgets.QAbstractItemViewSelectRows)
	w.ProcTable.SetSelectionMode(qtwidgets.QAbstractItemViewSingleSelection)
	w.ProcTable.SetEditTriggers(qtwidgets.QAbstractItemViewNoEditTriggers)
	w.ProcTable.SetAlternatingRowColors(true)
	w.ProcTable.VerticalHeader().SetVisible(false)
	w.ProcTable.HorizontalHeader().SetSectionResizeMode(0, qtwidgets.QHeaderViewStretch)
	w.ProcTable.HorizontalHeader().SetSectionResizeMode(1, qtwidgets.QHeaderViewResizeToContents)
	w.ProcTable.HorizontalHeader().SetSectionResizeMode(2, qtwidgets.QHeaderViewResizeToContents)
	lay.AddWidget(w.ProcTable)

	// Bottom controls
	botRow := qtwidgets.NewQHBoxLayout(nil)
	w.ShowAllCheck = qtwidgets.NewQCheckBoxWithText("Show all user processes", nil)
	w.AttachBtn = qtwidgets.NewQPushButtonWithText("Attach", nil)
	botRow.AddWidget(w.ShowAllCheck)
	botRow.AddStretch()
	botRow.AddWidget(w.AttachBtn)
	lay.AddLayout(botRow)

	w.AttachedLabel = qtwidgets.NewQLabelWithText("Not attached", nil)
	w.AttachedLabel.SetWordWrap(true)
	lay.AddWidget(w.AttachedLabel)

	return box
}

func (w *Window) buildRightPanel() *qtwidgets.QSplitter {
	vSplit := qtwidgets.NewQSplitterWithOrientation(qtcore.Vertical, nil)
	vSplit.AddWidget(w.buildScannerPanel())
	vSplit.AddWidget(w.buildSavedPanel())
	vSplit.SetSizes([]int{450, 240})
	return vSplit
}

func (w *Window) buildScannerPanel() *qtwidgets.QGroupBox {
	box := qtwidgets.NewQGroupBoxWithTitle("Memory Scanner", nil)
	lay := qtwidgets.NewQVBoxLayout(box)
	lay.SetSpacing(6)

	// Search inputs row
	inputRow := qtwidgets.NewQHBoxLayout(nil)
	inputRow.AddWidget(qtwidgets.NewQLabelWithText("Value:", nil))
	w.ScanValueEdit = qtwidgets.NewQLineEdit(nil)
	w.ScanValueEdit.SetPlaceholderText("e.g. 100, 75.5, -5, 0x64")
	w.ScanValueEdit.SetClearButtonEnabled(true)
	inputRow.AddWidgetFull(w.ScanValueEdit, 2, 0)

	inputRow.AddWidget(qtwidgets.NewQLabelWithText("Type:", nil))
	w.TypeCombo = qtwidgets.NewQComboBox(nil)
	w.TypeCombo.SetToolTip("Auto scans 16/32/64-bit integers and 32/64-bit floats. Select Int8 or UInt8 explicitly for 1-byte values.")
	for _, vt := range mem.AllTypes {
		label := vt.String()
		if vt == mem.TypeAuto {
			label = "Auto (All Primitives)"
		}
		w.TypeCombo.AddItem(label)
	}
	inputRow.AddWidget(w.TypeCombo)

	inputRow.AddWidget(qtwidgets.NewQLabelWithText("Next Scan:", nil))
	w.ModeCombo = qtwidgets.NewQComboBox(nil)
	for _, m := range mem.AllScanModes {
		w.ModeCombo.AddItem(m.String())
	}
	inputRow.AddWidget(w.ModeCombo)
	lay.AddLayout(inputRow)

	// Action buttons + progress row
	btnRow := qtwidgets.NewQHBoxLayout(nil)
	w.FirstScanBtn = qtwidgets.NewQPushButtonWithText("First Scan", nil)
	w.NextScanBtn = qtwidgets.NewQPushButtonWithText("Next Scan", nil)
	w.UndoBtn = qtwidgets.NewQPushButtonWithText("Undo", nil)
	w.ResetBtn = qtwidgets.NewQPushButtonWithText("Reset", nil)
	w.AlignedCheck = qtwidgets.NewQCheckBoxWithText("Aligned", nil)
	w.AlignedCheck.SetChecked(true)
	w.AlignedCheck.SetToolTip("Scan naturally aligned addresses (much faster, recommended for games)")

	w.ProgressBar = qtwidgets.NewQProgressBar(nil)
	w.ProgressBar.SetRange(0, 100)
	w.ProgressBar.SetValue(0)
	w.ProgressBar.SetMaximumWidth(160)
	w.ProgressBar.SetVisible(false)

	btnRow.AddWidget(w.FirstScanBtn)
	btnRow.AddWidget(w.NextScanBtn)
	btnRow.AddWidget(w.UndoBtn)
	btnRow.AddWidget(w.ResetBtn)
	btnRow.AddWidget(w.AlignedCheck)
	btnRow.AddStretch()
	btnRow.AddWidget(w.ProgressBar)
	lay.AddLayout(btnRow)

	// History + Results splitter
	resSplit := qtwidgets.NewQSplitterWithOrientation(qtcore.Horizontal, nil)

	histBox := qtwidgets.NewQWidget(nil)
	histLay := qtwidgets.NewQVBoxLayout(histBox)
	histLay.SetContentsMargins(qtcore.QMargins{})
	histLay.SetSpacing(4)
	histLay.AddWidget(qtwidgets.NewQLabelWithText("Scan History", nil))
	w.HistoryList = qtwidgets.NewQListWidget(nil)
	histLay.AddWidget(w.HistoryList)

	foundBox := qtwidgets.NewQWidget(nil)
	foundLay := qtwidgets.NewQVBoxLayout(foundBox)
	foundLay.SetContentsMargins(qtcore.QMargins{})
	foundLay.SetSpacing(4)
	w.ResultsSummary = qtwidgets.NewQLabelWithText("Found Addresses: 0", nil)
	foundLay.AddWidget(w.ResultsSummary)

	w.ResultsTable = qtwidgets.NewQTableWidgetWithRows(0, 5, nil)
	w.ResultsTable.SetHorizontalHeaderLabels([]string{"Address", "Type", "Value", "Previous", "Region"})
	w.ResultsTable.SetSelectionBehavior(qtwidgets.QAbstractItemViewSelectRows)
	w.ResultsTable.SetSelectionMode(qtwidgets.QAbstractItemViewSingleSelection)
	w.ResultsTable.SetEditTriggers(qtwidgets.QAbstractItemViewNoEditTriggers)
	w.ResultsTable.SetAlternatingRowColors(true)
	w.ResultsTable.VerticalHeader().SetVisible(false)
	w.ResultsTable.HorizontalHeader().SetSectionResizeMode(0, qtwidgets.QHeaderViewResizeToContents)
	w.ResultsTable.HorizontalHeader().SetSectionResizeMode(1, qtwidgets.QHeaderViewResizeToContents)
	w.ResultsTable.HorizontalHeader().SetSectionResizeMode(2, qtwidgets.QHeaderViewInteractive)
	w.ResultsTable.HorizontalHeader().SetSectionResizeMode(3, qtwidgets.QHeaderViewInteractive)
	w.ResultsTable.HorizontalHeader().SetSectionResizeMode(4, qtwidgets.QHeaderViewStretch)
	w.ResultsTable.SetColumnWidth(2, 110)
	w.ResultsTable.SetColumnWidth(3, 110)
	foundLay.AddWidget(w.ResultsTable)

	resSplit.AddWidget(histBox)
	resSplit.AddWidget(foundBox)
	resSplit.SetSizes([]int{250, 560})
	lay.AddWidgetFull(resSplit, 1, 0)

	// Selected address write bar
	editRow := qtwidgets.NewQHBoxLayout(nil)
	w.SelectedLabel = qtwidgets.NewQLabelWithText("Select an address to update:", nil)
	w.NewValueEdit = qtwidgets.NewQLineEdit(nil)
	w.NewValueEdit.SetPlaceholderText("New value...")
	w.NewValueEdit.SetMaximumWidth(180)
	w.WriteBtn = qtwidgets.NewQPushButtonWithText("Write to RAM", nil)
	w.SaveAddrBtn = qtwidgets.NewQPushButtonWithText("Save Address", nil)

	editRow.AddWidgetFull(w.SelectedLabel, 1, 0)
	editRow.AddWidget(qtwidgets.NewQLabelWithText("New Value:", nil))
	editRow.AddWidget(w.NewValueEdit)
	editRow.AddWidget(w.WriteBtn)
	editRow.AddWidget(w.SaveAddrBtn)
	lay.AddLayout(editRow)

	return box
}

func (w *Window) buildSavedPanel() *qtwidgets.QGroupBox {
	box := qtwidgets.NewQGroupBoxWithTitle("Saved Addresses (Double-click a found address to bookmark)", nil)
	lay := qtwidgets.NewQVBoxLayout(box)
	lay.SetSpacing(6)

	bar := qtwidgets.NewQHBoxLayout(nil)
	w.AddManualBtn = qtwidgets.NewQPushButtonWithText("Add Manual...", nil)
	w.EditLabelBtn = qtwidgets.NewQPushButtonWithText("Rename...", nil)
	w.RemoveSavedBtn = qtwidgets.NewQPushButtonWithText("Remove", nil)
	w.SaveTableBtn = qtwidgets.NewQPushButtonWithText("Save Table", nil)
	bar.AddWidget(w.AddManualBtn)
	bar.AddWidget(w.EditLabelBtn)
	bar.AddWidget(w.RemoveSavedBtn)
	bar.AddStretch()
	bar.AddWidget(w.SaveTableBtn)
	lay.AddLayout(bar)

	w.SavedTable = qtwidgets.NewQTableWidgetWithRows(0, 6, nil)
	w.SavedTable.SetHorizontalHeaderLabels([]string{"Freeze", "Label", "Address", "Type", "Value", "Location"})
	w.SavedTable.SetSelectionBehavior(qtwidgets.QAbstractItemViewSelectRows)
	w.SavedTable.SetSelectionMode(qtwidgets.QAbstractItemViewSingleSelection)
	w.SavedTable.SetEditTriggers(qtwidgets.QAbstractItemViewNoEditTriggers)
	w.SavedTable.SetAlternatingRowColors(true)
	w.SavedTable.VerticalHeader().SetVisible(false)
	w.SavedTable.HorizontalHeader().SetSectionResizeMode(0, qtwidgets.QHeaderViewResizeToContents)
	w.SavedTable.HorizontalHeader().SetSectionResizeMode(1, qtwidgets.QHeaderViewInteractive)
	w.SavedTable.HorizontalHeader().SetSectionResizeMode(2, qtwidgets.QHeaderViewResizeToContents)
	w.SavedTable.HorizontalHeader().SetSectionResizeMode(3, qtwidgets.QHeaderViewResizeToContents)
	w.SavedTable.HorizontalHeader().SetSectionResizeMode(4, qtwidgets.QHeaderViewInteractive)
	w.SavedTable.HorizontalHeader().SetSectionResizeMode(5, qtwidgets.QHeaderViewStretch)
	w.SavedTable.SetColumnWidth(1, 150)
	w.SavedTable.SetColumnWidth(4, 110)
	lay.AddWidget(w.SavedTable)

	return box
}

func (w *Window) wireSignals() {
	// Process list signals
	w.RefreshBtn.OnClicked(func(bool) { w.RefreshProcesses() })
	w.ShowAllCheck.OnToggled(func(bool) { w.RefreshProcesses() })
	w.ProcFilter.OnTextChanged(func(string) { w.applyProcessFilter() })
	w.AttachBtn.OnClicked(func(bool) { w.attachSelectedProcess() })
	w.ProcTable.OnCellDoubleClicked(func(row, _ int) {
		if row >= 0 && row < len(w.shownProcs) {
			w.AttachProcess(w.shownProcs[row])
		}
	})

	// Scan signals
	w.FirstScanBtn.OnClicked(func(bool) { w.onFirstScan() })
	w.NextScanBtn.OnClicked(func(bool) { w.onNextScan() })
	w.UndoBtn.OnClicked(func(bool) { w.onUndoScan() })
	w.ResetBtn.OnClicked(func(bool) { w.onResetScan() })
	w.ModeCombo.OnCurrentIndexChanged(func(int) { w.updateControlStates() })
	w.ScanValueEdit.OnReturnPressed(func() {
		if len(w.scanner.History()) == 0 {
			w.onFirstScan()
		} else {
			w.onNextScan()
		}
	})

	// Results selection & bookmarking
	w.ResultsTable.OnItemSelectionChanged(func() {
		if w.changingSelection {
			return
		}
		if len(w.ResultsTable.SelectedItems()) == 0 {
			if w.selSource == selectMatch {
				w.clearSelection()
			}
			return
		}
		row := w.ResultsTable.CurrentRow()
		if row >= 0 && row < len(w.shownMatches) {
			w.changingSelection = true
			w.SavedTable.ClearSelection()
			w.changingSelection = false
			w.selectMatch(row)
		}
	})
	w.ResultsTable.OnCellDoubleClicked(func(row, _ int) {
		if row >= 0 && row < len(w.shownMatches) {
			w.saveMatchToSaved(w.shownMatches[row])
		}
	})

	// Write & save buttons
	w.WriteBtn.OnClicked(func(bool) { w.onWriteSelected() })
	w.NewValueEdit.OnReturnPressed(func() { w.onWriteSelected() })
	w.SaveAddrBtn.OnClicked(func(bool) {
		if w.selSource == selectMatch && w.selIndex >= 0 && w.selIndex < len(w.shownMatches) {
			w.saveMatchToSaved(w.shownMatches[w.selIndex])
		}
	})

	// Saved table signals
	w.SavedTable.OnItemSelectionChanged(func() {
		if w.changingSelection {
			return
		}
		if len(w.SavedTable.SelectedItems()) == 0 {
			if w.selSource == selectSaved {
				w.clearSelection()
			}
			return
		}
		row := w.SavedTable.CurrentRow()
		if row >= 0 && row < len(w.saved) {
			w.changingSelection = true
			w.ResultsTable.ClearSelection()
			w.changingSelection = false
			w.selectSaved(row)
		}
	})
	w.SavedTable.OnItemChanged(func(item *qtwidgets.QTableWidgetItem) {
		if w.updatingSaved || item == nil {
			return
		}
		row := w.SavedTable.Row(item)
		col := w.SavedTable.Column(item)
		if col == 0 && row >= 0 && row < len(w.saved) {
			w.onToggleFreeze(row, item.CheckState() == qtcore.Checked)
		}
	})
	w.SavedTable.OnCellDoubleClicked(func(row, col int) {
		if col == 0 || row < 0 || row >= len(w.saved) {
			return
		}
		w.renameSaved(row)
	})
	w.AddManualBtn.OnClicked(func(bool) { w.onAddManualAddress() })
	w.EditLabelBtn.OnClicked(func(bool) {
		row := w.SavedTable.CurrentRow()
		if row >= 0 && row < len(w.saved) {
			w.renameSaved(row)
		}
	})
	w.RemoveSavedBtn.OnClicked(func(bool) { w.onRemoveSaved() })
	w.SaveTableBtn.OnClicked(func(bool) { w.saveCurrentTable(true) })
}

func (w *Window) setupTimers() {
	w.refreshTimer = qtcore.NewQTimer(w.Win)
	w.refreshTimer.SetInterval(w.cfg.LiveRefreshMS)
	w.refreshTimer.OnTimeout(func() { w.onLiveRefreshTick() })
	w.refreshTimer.Start()

	w.freezeTimer = qtcore.NewQTimer(w.Win)
	w.freezeTimer.SetInterval(w.cfg.FreezeIntervalMS)
	w.freezeTimer.OnTimeout(func() { w.onFreezeTick() })
	w.freezeTimer.Start()
}

// RefreshProcesses reloads the running user process list from /proc.
func (w *Window) RefreshProcesses() {
	procs, err := w.opts.ListProcesses(w.ShowAllCheck.IsChecked())
	if err != nil {
		w.setStatus(fmt.Sprintf("Failed to list processes: %v", err))
		return
	}
	w.allProcs = procs
	w.applyProcessFilter()
}

func (w *Window) applyProcessFilter() {
	query := strings.ToLower(strings.TrimSpace(w.ProcFilter.Text()))
	w.shownProcs = w.shownProcs[:0]
	for _, p := range w.allProcs {
		if query != "" {
			if !strings.Contains(strings.ToLower(p.DisplayName), query) &&
				!strings.Contains(strings.ToLower(p.Cmdline), query) &&
				!strings.Contains(strconv.Itoa(p.PID), query) {
				continue
			}
		}
		w.shownProcs = append(w.shownProcs, p)
	}

	w.ProcTable.SetRowCount(len(w.shownProcs))
	for row, p := range w.shownProcs {
		name := p.DisplayName
		if p.IsProton {
			name += " [Proton]"
		}
		nameItem := qtwidgets.NewQTableWidgetItemWithText(name)
		if p.Cmdline != "" {
			nameItem.SetToolTip(p.Cmdline)
		}
		pidItem := qtwidgets.NewQTableWidgetItemWithText(strconv.Itoa(p.PID))
		pidItem.SetFont(w.monoFont)
		pidItem.SetTextAlignment(qtcore.AlignRight | qtcore.AlignVCenter)

		ramItem := qtwidgets.NewQTableWidgetItemWithText(p.FormatRSS())
		ramItem.SetTextAlignment(qtcore.AlignRight | qtcore.AlignVCenter)

		w.ProcTable.SetItem(row, 0, nameItem)
		w.ProcTable.SetItem(row, 1, pidItem)
		w.ProcTable.SetItem(row, 2, ramItem)
	}
}

func (w *Window) attachSelectedProcess() {
	row := w.ProcTable.CurrentRow()
	if row < 0 || row >= len(w.shownProcs) {
		w.setStatus("Select a process from the list first.")
		return
	}
	w.AttachProcess(w.shownProcs[row])
}

// AttachProcess attaches the memory scanner to proc and loads any saved address table for it.
func (w *Window) AttachProcess(proc mem.Process) {
	w.cancelScan()
	w.scanGen++
	w.scanning = false
	w.ProgressBar.SetVisible(false)
	if err := w.scanner.Attach(proc); err != nil {
		w.updateControlStates()
		w.setStatus(fmt.Sprintf("Attach failed: %v", err))
		qtwidgets.QMessageBoxWarning(w.Win, "Cannot Attach to Process", err.Error())
		return
	}

	tag := ""
	if proc.IsProton {
		tag = " [Proton]"
	}
	w.AttachedLabel.SetText(fmt.Sprintf("Attached: %s%s (PID %d)", proc.DisplayName, tag, proc.PID))
	w.ModeCombo.SetCurrentIndex(0)
	w.clearResultsUI()
	w.loadTableForAttached(false)
	w.updateControlStates()
	w.setStatus(fmt.Sprintf("Attached to %s (PID %d). Enter a value and click First Scan.", proc.DisplayName, proc.PID))
}

func (w *Window) selectedValueType() mem.ValueType {
	idx := w.TypeCombo.CurrentIndex()
	if idx < 0 || idx >= len(mem.AllTypes) {
		return mem.TypeAuto
	}
	return mem.AllTypes[idx]
}

func (w *Window) selectedScanMode() mem.ScanMode {
	idx := w.ModeCombo.CurrentIndex()
	if idx < 0 || idx >= len(mem.AllScanModes) {
		return mem.ModeExact
	}
	return mem.AllScanModes[idx]
}

func (w *Window) onFirstScan() {
	if w.scanning {
		return
	}
	if _, ok := w.scanner.Attached(); !ok {
		w.setStatus("Attach to a process first.")
		return
	}

	input := strings.TrimSpace(w.ScanValueEdit.Text())
	vt := w.selectedValueType()
	aligned := w.AlignedCheck.IsChecked()

	if _, err := mem.ParseTarget(input, vt); err != nil {
		w.setStatus(err.Error())
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	w.setScanCancel(cancel)
	w.scanGen++
	gen := w.scanGen
	w.scanning = true
	w.ProgressBar.SetValue(0)
	w.ProgressBar.SetVisible(true)
	w.updateControlStates()
	w.setStatus(fmt.Sprintf("Scanning memory for %s (%s)...", input, vt.String()))

	go func() {
		var lastPct atomic.Int64
		lastPct.Store(-1)
		step, err := w.scanner.FirstScan(ctx, input, vt, aligned, func(done, total uint64) {
			if total == 0 {
				return
			}
			pct := int64((done * 100) / total)
			if pct > 100 {
				pct = 100
			}
			if prev := lastPct.Load(); pct > prev && lastPct.CompareAndSwap(prev, pct) {
				p := int(pct)
				qute.Post(func() {
					if w.Win.Alive() && w.scanning && gen == w.scanGen {
						w.ProgressBar.SetValue(p)
					}
				})
			}
		})

		qute.Post(func() {
			if !w.Win.Alive() || gen != w.scanGen {
				return
			}
			w.scanning = false
			w.setScanCancel(nil)
			w.ProgressBar.SetVisible(false)
			if err != nil {
				if errors.Is(err, context.Canceled) {
					w.setStatus("Scan canceled.")
				} else {
					w.setStatus(fmt.Sprintf("First Scan failed: %v", err))
				}
				w.updateControlStates()
				return
			}
			w.renderScanState(step)
			w.updateControlStates()
		})
	}()
}

func (w *Window) onNextScan() {
	if w.scanning {
		return
	}
	if len(w.scanner.History()) == 0 {
		w.onFirstScan()
		return
	}

	mode := w.selectedScanMode()
	input := strings.TrimSpace(w.ScanValueEdit.Text())
	if mode.NeedsInput() && input == "" {
		w.setStatus("Enter the updated value before clicking Next Scan.")
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	w.setScanCancel(cancel)
	w.scanGen++
	gen := w.scanGen
	w.scanning = true
	w.ProgressBar.SetValue(0)
	w.ProgressBar.SetVisible(true)
	w.updateControlStates()
	w.setStatus("Running Next Scan...")

	go func() {
		lastPct := -1
		step, err := w.scanner.NextScan(ctx, input, mode, func(done, total int) {
			if total == 0 {
				return
			}
			pct := (done * 100) / total
			if pct != lastPct {
				lastPct = pct
				p := pct
				qute.Post(func() {
					if w.Win.Alive() && w.scanning && gen == w.scanGen {
						w.ProgressBar.SetValue(p)
					}
				})
			}
		})

		qute.Post(func() {
			if !w.Win.Alive() || gen != w.scanGen {
				return
			}
			w.scanning = false
			w.setScanCancel(nil)
			w.ProgressBar.SetVisible(false)
			if err != nil {
				if errors.Is(err, context.Canceled) {
					w.setStatus("Scan canceled.")
				} else {
					w.setStatus(fmt.Sprintf("Next Scan failed: %v", err))
				}
				w.updateControlStates()
				return
			}
			w.renderScanState(step)
			w.updateControlStates()
		})
	}()
}

func (w *Window) onUndoScan() {
	if w.scanning {
		return
	}
	step, ok := w.scanner.Undo()
	if !ok {
		w.clearResultsUI()
		w.updateControlStates()
		w.setStatus("Scan history cleared.")
		return
	}
	w.renderScanState(step)
	w.updateControlStates()
	w.setStatus(fmt.Sprintf("Reverted to %s (%d matches).", step.Summary, step.Count))
}

func (w *Window) onResetScan() {
	w.cancelScan()
	w.scanGen++
	w.scanning = false
	w.ProgressBar.SetVisible(false)
	w.scanner.Reset()
	w.ModeCombo.SetCurrentIndex(0)
	w.clearResultsUI()
	w.updateControlStates()
	w.setStatus("Scan reset. Ready for a new First Scan.")
}

func (w *Window) clearResultsUI() {
	w.shownMatches = nil
	w.HistoryList.Clear()
	w.ResultsTable.SetRowCount(0)
	w.ResultsSummary.SetText("Found Addresses: 0")
	if w.selSource == selectMatch {
		w.clearSelection()
	}
}

func (w *Window) renderScanState(latest mem.ScanStep) {
	// Update scan history list.
	w.HistoryList.Clear()
	for _, st := range w.scanner.History() {
		trunc := ""
		if st.Truncated {
			trunc = "+"
		}
		noun := "hits"
		if st.Count == 1 && !st.Truncated {
			noun = "hit"
		}
		summary := strings.TrimPrefix(st.Summary, "Scan ")
		line := fmt.Sprintf("%s → %d%s %s (%.2fs)", summary, st.Count, trunc, noun, st.Duration.Seconds())
		w.HistoryList.AddItemText(line)
	}
	if cnt := w.HistoryList.Count(); cnt > 0 {
		w.HistoryList.SetCurrentRow(cnt - 1)
	}

	// Update found addresses table (capped for UI responsiveness).
	matches := latest.Matches
	total := len(matches)
	shown := total
	if shown > maxDisplayMatches {
		shown = maxDisplayMatches
	}
	w.shownMatches = make([]mem.Match, shown)
	copy(w.shownMatches, matches[:shown])

	if total > maxDisplayMatches {
		w.ResultsSummary.SetText(fmt.Sprintf(
			"Found Addresses: %d (showing first %d — change value in game & click Next Scan)",
			total, maxDisplayMatches,
		))
	} else {
		w.ResultsSummary.SetText(fmt.Sprintf("Found Addresses: %d", total))
	}

	w.ResultsTable.SetRowCount(shown)
	for row, m := range w.shownMatches {
		addrItem := qtwidgets.NewQTableWidgetItemWithText(fmt.Sprintf("0x%x", m.Addr))
		addrItem.SetFont(w.monoFont)

		typeItem := qtwidgets.NewQTableWidgetItemWithText(m.Type.String())

		valItem := qtwidgets.NewQTableWidgetItemWithText(m.Value.String())
		valItem.SetFont(w.monoFont)

		prevItem := qtwidgets.NewQTableWidgetItemWithText(m.PrevValue.String())
		prevItem.SetFont(w.monoFont)

		regItem := qtwidgets.NewQTableWidgetItemWithText(m.Region)

		w.ResultsTable.SetItem(row, 0, addrItem)
		w.ResultsTable.SetItem(row, 1, typeItem)
		w.ResultsTable.SetItem(row, 2, valItem)
		w.ResultsTable.SetItem(row, 3, prevItem)
		w.ResultsTable.SetItem(row, 4, regItem)
	}

	if w.selSource == selectMatch {
		w.clearSelection()
	}

	// Auto-select when narrowed down to a single match!
	if shown == 1 {
		w.ResultsTable.SelectRow(0)
		w.selectMatch(0)
	}

	truncNote := ""
	if latest.Truncated {
		truncNote = " (hit cap reached; narrow further with Next Scan)"
	}
	w.setStatus(fmt.Sprintf("%s: %d matches in %.2fs%s", latest.Summary, total, latest.Duration.Seconds(), truncNote))
}

func (w *Window) selectMatch(row int) {
	if row < 0 || row >= len(w.shownMatches) {
		return
	}
	m := w.shownMatches[row]
	w.selSource = selectMatch
	w.selIndex = row
	w.SelectedLabel.SetText(fmt.Sprintf("Selected: 0x%x (%s)", m.Addr, m.Type.String()))
	w.NewValueEdit.SetText(m.Value.String())
	w.updateControlStates()
}

func (w *Window) selectSaved(row int) {
	if row < 0 || row >= len(w.saved) {
		return
	}
	item := w.saved[row]
	w.selSource = selectSaved
	w.selIndex = row
	w.SelectedLabel.SetText(fmt.Sprintf("Saved: %s — 0x%x (%s)", item.entry.Label, item.resolvedAddr, item.vtype.String()))
	if item.lastValue != "" && item.lastValue != "?" {
		w.NewValueEdit.SetText(item.lastValue)
	} else if item.entry.FreezeValue != "" && item.entry.FreezeValue != "?" {
		w.NewValueEdit.SetText(item.entry.FreezeValue)
	} else {
		w.NewValueEdit.Clear()
	}
	w.updateControlStates()
}

func (w *Window) clearSelection() {
	w.selSource = selectNone
	w.selIndex = -1
	w.SelectedLabel.SetText("Select an address to update:")
	w.NewValueEdit.Clear()
	w.updateControlStates()
}

func (w *Window) onWriteSelected() {
	if _, ok := w.scanner.Attached(); !ok {
		w.setStatus("No process attached.")
		return
	}
	input := strings.TrimSpace(w.NewValueEdit.Text())
	if input == "" {
		w.setStatus("Enter a new value to write.")
		return
	}

	switch w.selSource {
	case selectMatch:
		if w.selIndex < 0 || w.selIndex >= len(w.shownMatches) {
			return
		}
		m := &w.shownMatches[w.selIndex]
		written, err := w.scanner.WriteValue(m.Addr, m.Type, input)
		if err != nil {
			w.setStatus(fmt.Sprintf("Write failed: %v", err))
			return
		}
		m.PrevValue = m.Value
		m.Value = written
		if cell := w.ResultsTable.Item(w.selIndex, 2); cell != nil {
			cell.SetText(written.String())
		}
		if cell := w.ResultsTable.Item(w.selIndex, 3); cell != nil {
			cell.SetText(m.PrevValue.String())
		}
		w.setStatus(fmt.Sprintf("Wrote %s to 0x%x (%s).", written.String(), m.Addr, m.Type.String()))

	case selectSaved:
		if w.selIndex < 0 || w.selIndex >= len(w.saved) {
			return
		}
		it := &w.saved[w.selIndex]
		written, err := w.scanner.WriteValue(it.resolvedAddr, it.vtype, input)
		if err != nil {
			w.setStatus(fmt.Sprintf("Write failed: %v", err))
			return
		}
		it.lastValue = written.String()
		it.entry.FreezeValue = written.String()
		w.updatingSaved = true
		if cell := w.SavedTable.Item(w.selIndex, 4); cell != nil {
			cell.SetText(it.lastValue)
		}
		w.updatingSaved = false
		if it.entry.Frozen {
			w.saveCurrentTable(false)
		}
		w.setStatus(fmt.Sprintf("Wrote %s to %s (0x%x).", written.String(), it.entry.Label, it.resolvedAddr))

	default:
		w.setStatus("Select a found or saved address first.")
	}
}

func (w *Window) saveMatchToSaved(m mem.Match) {
	// Avoid duplicating exact same address+type.
	for i, existing := range w.saved {
		if existing.resolvedAddr == m.Addr && existing.vtype == m.Type {
			w.SavedTable.SelectRow(i)
			w.selectSaved(i)
			w.setStatus(fmt.Sprintf("Address 0x%x (%s) is already saved.", m.Addr, m.Type.String()))
			return
		}
	}

	label := fmt.Sprintf("Value %d", len(w.saved)+1)
	entry := mem.SavedEntry{
		Label:        label,
		Addr:         m.Addr,
		Module:       m.Module,
		ModuleOffset: m.ModuleOffset,
		Type:         m.Type.String(),
		Frozen:       false,
		FreezeValue:  m.Value.String(),
	}
	w.saved = append(w.saved, savedItem{
		entry:        entry,
		resolvedAddr: m.Addr,
		byModule:     m.Module != "",
		lastValue:    m.Value.String(),
		vtype:        m.Type,
	})
	w.renderSavedTable()
	w.saveCurrentTable(false)
	w.updateControlStates()
	w.setStatus(fmt.Sprintf("Saved 0x%x (%s) as %q.", m.Addr, m.Type.String(), label))
}

func (w *Window) renderSavedTable() {
	w.updatingSaved = true
	defer func() { w.updatingSaved = false }()

	w.SavedTable.SetRowCount(len(w.saved))
	for row, it := range w.saved {
		chk := qtwidgets.NewQTableWidgetItem()
		chk.SetFlags(qtcore.ItemIsEnabled | qtcore.ItemIsSelectable | qtcore.ItemIsUserCheckable)
		if it.entry.Frozen {
			chk.SetCheckState(qtcore.Checked)
		} else {
			chk.SetCheckState(qtcore.Unchecked)
		}

		lbl := qtwidgets.NewQTableWidgetItemWithText(it.entry.Label)
		addr := qtwidgets.NewQTableWidgetItemWithText(fmt.Sprintf("0x%x", it.resolvedAddr))
		addr.SetFont(w.monoFont)
		typ := qtwidgets.NewQTableWidgetItemWithText(it.vtype.String())
		val := qtwidgets.NewQTableWidgetItemWithText(it.lastValue)
		val.SetFont(w.monoFont)

		loc := "raw address"
		if it.entry.Module != "" {
			if it.byModule {
				loc = fmt.Sprintf("%s+0x%x (ASLR)", it.entry.Module, it.entry.ModuleOffset)
			} else {
				loc = fmt.Sprintf("%s+0x%x (module not loaded)", it.entry.Module, it.entry.ModuleOffset)
			}
		}
		locItem := qtwidgets.NewQTableWidgetItemWithText(loc)

		w.SavedTable.SetItem(row, 0, chk)
		w.SavedTable.SetItem(row, 1, lbl)
		w.SavedTable.SetItem(row, 2, addr)
		w.SavedTable.SetItem(row, 3, typ)
		w.SavedTable.SetItem(row, 4, val)
		w.SavedTable.SetItem(row, 5, locItem)
	}
}

func (w *Window) onToggleFreeze(row int, frozen bool) {
	if row < 0 || row >= len(w.saved) {
		return
	}
	it := &w.saved[row]
	if frozen {
		val := ""
		switch {
		case it.lastValue != "" && it.lastValue != "?":
			val = it.lastValue
		case it.entry.FreezeValue != "" && it.entry.FreezeValue != "?":
			val = it.entry.FreezeValue
		default:
			if v, err := w.scanner.ReadValue(it.resolvedAddr, it.vtype); err == nil {
				val = v.String()
				it.lastValue = val
			}
		}
		if val == "" {
			it.entry.Frozen = false
			w.updatingSaved = true
			if chk := w.SavedTable.Item(row, 0); chk != nil {
				chk.SetCheckState(qtcore.Unchecked)
			}
			w.updatingSaved = false
			w.setStatus(fmt.Sprintf("Cannot freeze %s: unable to read current value.", it.entry.Label))
			return
		}
		it.entry.Frozen = true
		it.entry.FreezeValue = val
		w.setStatus(fmt.Sprintf("Freezing %s at %s.", it.entry.Label, it.entry.FreezeValue))
	} else {
		it.entry.Frozen = false
		w.setStatus(fmt.Sprintf("Unfroze %s.", it.entry.Label))
	}
	w.saveCurrentTable(false)
}

func (w *Window) renameSaved(row int) {
	if row < 0 || row >= len(w.saved) {
		return
	}
	cur := w.saved[row].entry.Label
	newName, ok := qtwidgets.QInputDialogGetTextFull(
		w.Win,
		"Rename Saved Address",
		"Label:",
		qtwidgets.QLineEditNormal,
		cur,
		0,
		0,
	)
	if !ok {
		return
	}
	newName = strings.TrimSpace(newName)
	if newName == "" {
		return
	}
	w.saved[row].entry.Label = newName
	w.updatingSaved = true
	if cell := w.SavedTable.Item(row, 1); cell != nil {
		cell.SetText(newName)
	}
	w.updatingSaved = false
	if w.selSource == selectSaved && w.selIndex == row {
		it := w.saved[row]
		w.SelectedLabel.SetText(fmt.Sprintf("Saved: %s — 0x%x (%s)", it.entry.Label, it.resolvedAddr, it.vtype.String()))
	}
	w.saveCurrentTable(false)
}

func (w *Window) onAddManualAddress() {
	if _, ok := w.scanner.Attached(); !ok {
		w.setStatus("Attach to a process before adding a manual address.")
		return
	}
	addrStr, ok := qtwidgets.QInputDialogGetTextFull(
		w.Win,
		"Add Manual Address",
		"Hex address (e.g. 0x7f123456):",
		qtwidgets.QLineEditNormal,
		"0x",
		0,
		0,
	)
	if !ok {
		return
	}
	addrStr = strings.TrimSpace(addrStr)
	addr, err := strconv.ParseUint(addrStr, 0, 64)
	if err != nil {
		w.setStatus(fmt.Sprintf("Invalid address %q: %v", addrStr, err))
		return
	}

	typeNames := make([]string, len(mem.ConcreteTypes))
	for i, vt := range mem.ConcreteTypes {
		typeNames[i] = vt.String()
	}
	chosen, ok := qtwidgets.QInputDialogGetItemFull(
		w.Win,
		"Select Value Type",
		"Type:",
		typeNames,
		4, // Int32 default
		false,
		0,
		0,
	)
	if !ok {
		return
	}
	vt, err := mem.ParseValueType(chosen)
	if err != nil {
		return
	}

	_, mod, off := w.scanner.DescribeAttachedAddress(addr)
	curVal := "?"
	freezeVal := ""
	if v, err := w.scanner.ReadValue(addr, vt); err == nil {
		curVal = v.String()
		freezeVal = curVal
	}

	entry := mem.SavedEntry{
		Label:        fmt.Sprintf("Manual %d", len(w.saved)+1),
		Addr:         addr,
		Module:       mod,
		ModuleOffset: off,
		Type:         vt.String(),
		FreezeValue:  freezeVal,
	}
	w.saved = append(w.saved, savedItem{
		entry:        entry,
		resolvedAddr: addr,
		byModule:     mod != "",
		lastValue:    curVal,
		vtype:        vt,
	})
	w.renderSavedTable()
	w.saveCurrentTable(false)
	w.updateControlStates()
}

func (w *Window) onRemoveSaved() {
	row := w.SavedTable.CurrentRow()
	if row < 0 || row >= len(w.saved) {
		return
	}
	w.saved = append(w.saved[:row], w.saved[row+1:]...)
	if w.selSource == selectSaved {
		w.clearSelection()
	}
	w.changingSelection = true
	w.SavedTable.ClearSelection()
	w.renderSavedTable()
	w.changingSelection = false
	w.saveCurrentTable(false)
	w.updateControlStates()
}

func (w *Window) saveCurrentTable(notify bool) {
	proc, ok := w.scanner.Attached()
	if !ok {
		if notify {
			w.setStatus("Attach to a process before saving a table.")
		}
		return
	}
	path, err := w.opts.TablePath(proc.DisplayName)
	if err != nil {
		if notify {
			w.setStatus(fmt.Sprintf("Cannot determine save path: %v", err))
		}
		return
	}
	entries := make([]mem.SavedEntry, len(w.saved))
	for i, it := range w.saved {
		entries[i] = it.entry
	}
	tbl := mem.Table{
		AppName: proc.DisplayName,
		Entries: entries,
	}
	if err := mem.SaveTable(path, tbl); err != nil {
		w.setStatus(fmt.Sprintf("Failed to save table: %v", err))
		return
	}
	if notify {
		w.setStatus(fmt.Sprintf("Saved %d address(es) to %s.", len(entries), filepath.Base(path)))
	}
}

func (w *Window) loadTableForAttached(notify bool) {
	proc, ok := w.scanner.Attached()
	if !ok {
		return
	}
	path, err := w.opts.TablePath(proc.DisplayName)
	if err != nil {
		return
	}
	tbl, exists, err := mem.LoadTable(path)
	if err != nil {
		w.setStatus(fmt.Sprintf("Failed to load saved table: %v", err))
		return
	}
	w.saved = nil
	if w.selSource == selectSaved {
		w.clearSelection()
	}
	if !exists {
		w.renderSavedTable()
		w.updateControlStates()
		if notify {
			w.setStatus("No saved address table found for " + proc.DisplayName)
		}
		return
	}

	regions, _ := mem.ReadMaps(proc.PID)
	bases := mem.ModuleBases(regions)
	for _, e := range tbl.Entries {
		vt, err := mem.ParseValueType(e.Type)
		if err != nil || vt == mem.TypeAuto {
			vt = mem.TypeInt32
		}
		addr, byMod := mem.ResolveSavedAddress(e, bases)
		valStr := "?"
		if v, err := w.scanner.ReadValue(addr, vt); err == nil {
			valStr = v.String()
		}
		w.saved = append(w.saved, savedItem{
			entry:        e,
			resolvedAddr: addr,
			byModule:     byMod,
			lastValue:    valStr,
			vtype:        vt,
		})
	}
	w.renderSavedTable()
	w.updateControlStates()
	if len(w.saved) > 0 || notify {
		w.setStatus(fmt.Sprintf("Loaded %d saved address(es) for %s.", len(w.saved), proc.DisplayName))
	}
}

func (w *Window) onLiveRefreshTick() {
	if w.scanning {
		return
	}
	if _, ok := w.scanner.Attached(); !ok {
		return
	}

	// Refresh visible found matches.
	if len(w.shownMatches) > 0 {
		updated, err := w.scanner.RefreshMatches(len(w.shownMatches))
		if err == nil && len(updated) == len(w.shownMatches) {
			for row, m := range updated {
				if !m.Value.Equal(w.shownMatches[row].Value) {
					w.shownMatches[row].Value = m.Value
					if cell := w.ResultsTable.Item(row, 2); cell != nil {
						cell.SetText(m.Value.String())
					}
				}
			}
		}
	}

	// Refresh saved addresses.
	if len(w.saved) > 0 {
		w.updatingSaved = true
		for row := range w.saved {
			it := &w.saved[row]
			if v, err := w.scanner.ReadValue(it.resolvedAddr, it.vtype); err == nil {
				s := v.String()
				if s != it.lastValue {
					it.lastValue = s
					if cell := w.SavedTable.Item(row, 4); cell != nil {
						cell.SetText(s)
					}
				}
			}
		}
		w.updatingSaved = false
	}
}

func (w *Window) onFreezeTick() {
	if w.scanning || len(w.saved) == 0 {
		return
	}
	if _, ok := w.scanner.Attached(); !ok {
		return
	}
	for i := range w.saved {
		it := &w.saved[i]
		if !it.entry.Frozen || it.entry.FreezeValue == "" {
			continue
		}
		_, _ = w.scanner.WriteValue(it.resolvedAddr, it.vtype, it.entry.FreezeValue)
	}
}

func (w *Window) updateControlStates() {
	_, attached := w.scanner.Attached()
	hasHistory := len(w.scanner.History()) > 0
	busy := w.scanning

	w.AttachBtn.SetEnabled(!busy)
	w.FirstScanBtn.SetEnabled(attached && !busy)
	w.NextScanBtn.SetEnabled(attached && hasHistory && !busy)
	w.UndoBtn.SetEnabled(attached && hasHistory && !busy)
	w.ResetBtn.SetEnabled(attached && hasHistory && !busy)

	// Lock value type dropdown once mid-hunt so the user knows Next Scan filters existing types.
	w.TypeCombo.SetEnabled(attached && !hasHistory && !busy)
	w.AlignedCheck.SetEnabled(attached && !hasHistory && !busy)
	w.ModeCombo.SetEnabled(attached && hasHistory && !busy)

	needsVal := !hasHistory || w.selectedScanMode().NeedsInput()
	w.ScanValueEdit.SetEnabled(attached && needsVal && !busy)

	hasSelection := attached && w.selSource != selectNone && !busy
	w.NewValueEdit.SetEnabled(hasSelection)
	w.WriteBtn.SetEnabled(hasSelection)
	w.SaveAddrBtn.SetEnabled(attached && w.selSource == selectMatch && !busy)

	hasSavedRow := w.SavedTable.CurrentRow() >= 0 && w.SavedTable.CurrentRow() < len(w.saved)
	w.AddManualBtn.SetEnabled(attached && !busy)
	w.EditLabelBtn.SetEnabled(hasSavedRow && !busy)
	w.RemoveSavedBtn.SetEnabled(hasSavedRow && !busy)
	w.SaveTableBtn.SetEnabled(attached && !busy)

	// Keep menu QAction enabled states in sync with the controls.
	setAct := func(id string, on bool) {
		if a := w.acts[id]; a != nil {
			a.SetEnabled(on)
		}
	}
	setAct("attach_process", !busy)
	setAct("save_table", attached && !busy)
	setAct("reload_table", attached && !busy)
	setAct("first_scan", attached && !busy)
	setAct("next_scan", attached && hasHistory && !busy)
	setAct("undo_scan", attached && hasHistory && !busy)
	setAct("reset_scan", attached && hasHistory && !busy)
	setAct("focus_scan", attached && needsVal && !busy)
	setAct("write_value", hasSelection)
	setAct("save_address", attached && w.selSource == selectMatch && !busy)
	setAct("add_manual", attached && !busy)
	setAct("rename_saved", hasSavedRow && !busy)
	setAct("remove_saved", hasSavedRow && !busy)
}

func (w *Window) setStatus(msg string) {
	if w.Win.Alive() {
		w.Win.StatusBar().ShowMessage(msg)
	}
}

func (w *Window) setScanCancel(cancel context.CancelFunc) {
	w.scanCancelMu.Lock()
	w.scanCancel = cancel
	w.scanCancelMu.Unlock()
}

func (w *Window) cancelScan() {
	w.scanCancelMu.Lock()
	cancel := w.scanCancel
	w.scanCancel = nil
	w.scanCancelMu.Unlock()
	if cancel != nil {
		cancel()
	}
}
