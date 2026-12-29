package ui

import (
	"slices"
	"strings"

	"github.com/nomad-software/qute/qtwidgets"

	"github.com/nomad-software/corruptor/internal/config"
)

const (
	minDialogWidth  = 360
	minDialogHeight = 320
)

// settingsDialog is the Settings dialog: General and Keyboard Shortcuts.
// Settings are saved to config.json and applied immediately on OK or Apply.
type settingsDialog struct {
	dlg           *qtwidgets.QDialog
	tabs          *qtwidgets.QTabWidget
	refreshSpin   *qtwidgets.QSpinBox
	freezeSpin    *qtwidgets.QSpinBox
	shortcutEdits map[string]*qtwidgets.QKeySequenceEdit
	restoreBtn    *qtwidgets.QPushButton
	buttons       *qtwidgets.QDialogButtonBox
	apply         func() bool
}

func settingsSection(layout *qtwidgets.QVBoxLayout, title string) (*qtwidgets.QGroupBox, *qtwidgets.QFormLayout) {
	box := qtwidgets.NewQGroupBoxWithTitle(title, nil)
	form := qtwidgets.NewQFormLayout(box)
	form.SetFieldGrowthPolicy(qtwidgets.QFormLayoutAllNonFixedFieldsGrow)
	layout.AddWidget(box)
	return box, form
}

func (w *Window) newSettingsDialog() *settingsDialog {
	cfg := w.cfg
	s := &settingsDialog{}
	dlg := qtwidgets.NewQDialog(w.Win)
	s.dlg = dlg
	dlg.SetObjectName("corruptorSettings")
	dlg.SetWindowTitle("Settings")
	if cfg.SettingsWidth >= minDialogWidth && cfg.SettingsHeight >= minDialogHeight {
		dlg.Resize(cfg.SettingsWidth, cfg.SettingsHeight)
	} else {
		dlg.Resize(520, 520)
	}

	root := qtwidgets.NewQVBoxLayout(dlg)
	s.tabs = qtwidgets.NewQTabWidget(dlg)

	// ---- General tab
	general := qtwidgets.NewQWidget(nil)
	gl := qtwidgets.NewQVBoxLayout(general)

	_, scanForm := settingsSection(gl, "Scanner Defaults")
	alignedDef := qtwidgets.NewQCheckBoxWithText("Scan aligned addresses by default", nil)
	alignedDef.SetObjectName("alignedDefault")
	alignedDef.SetChecked(cfg.AlignedDefault)
	scanForm.AddRowText("", alignedDef)

	showAllDef := qtwidgets.NewQCheckBoxWithText("Show all user processes by default", nil)
	showAllDef.SetObjectName("showAllDefault")
	showAllDef.SetChecked(cfg.ShowAllProcesses)
	scanForm.AddRowText("", showAllDef)

	_, timerForm := settingsSection(gl, "Live Refresh & Freezing")
	refreshSpin := qtwidgets.NewQSpinBox(nil)
	refreshSpin.SetObjectName("liveRefreshMS")
	refreshSpin.SetRange(config.MinLiveRefreshMS, config.MaxLiveRefreshMS)
	refreshSpin.SetSingleStep(50)
	refreshSpin.SetSuffix(" ms")
	refreshSpin.SetValue(cfg.LiveRefreshMS)
	timerForm.AddRowText("Live value refresh:", refreshSpin)

	freezeSpin := qtwidgets.NewQSpinBox(nil)
	freezeSpin.SetObjectName("freezeIntervalMS")
	freezeSpin.SetRange(config.MinFreezeIntervalMS, config.MaxFreezeIntervalMS)
	freezeSpin.SetSingleStep(50)
	freezeSpin.SetSuffix(" ms")
	freezeSpin.SetValue(cfg.FreezeIntervalMS)
	timerForm.AddRowText("Frozen value rewrite:", freezeSpin)

	s.refreshSpin = refreshSpin
	s.freezeSpin = freezeSpin

	gl.AddStretch()

	// ---- Keyboard Shortcuts tab
	keysPage, readKeys := w.shortcutsTab(s)

	s.tabs.AddTab(general, "General")
	s.tabs.AddTab(keysPage, "Keyboard Shortcuts")
	root.AddWidget(s.tabs)

	buttons := qtwidgets.NewQDialogButtonBoxWithStandardButton(
		qtwidgets.QDialogButtonBoxOk|qtwidgets.QDialogButtonBoxCancel|qtwidgets.QDialogButtonBoxApply,
		nil,
	)
	s.buttons = buttons
	root.AddWidget(buttons)

	s.apply = func() bool {
		bindings, clashes := readKeys()
		if len(clashes) > 0 {
			s.tabs.SetCurrentWidget(keysPage)
			qtwidgets.QMessageBoxWarning(
				dlg,
				"Corruptor",
				"These shortcuts are used by more than one action:\n\n"+
					strings.Join(clashes, "\n")+
					"\n\nChange or clear them, then try again.",
			)
			return false
		}

		values := map[string]any{
			"aligned_default":    alignedDef.IsChecked(),
			"show_all_processes": showAllDef.IsChecked(),
			"live_refresh_ms":    refreshSpin.Value(),
			"freeze_interval_ms": freezeSpin.Value(),
			"keybindings":        bindings,
		}
		if err := config.SetValues(w.cfgPath, values); err != nil {
			qtwidgets.QMessageBoxWarning(dlg, "Corruptor", "The settings could not be saved:\n"+err.Error())
			return false
		}
		c, err := config.Load(w.cfgPath)
		if err != nil {
			w.setStatus("Settings: " + err.Error())
		}
		w.applyConfig(c)
		return true
	}

	buttons.OnAccepted(func() {
		if s.apply() {
			dlg.Accept()
		}
	})
	buttons.OnRejected(dlg.Reject)
	buttons.Button(qtwidgets.QDialogButtonBoxApply).OnClicked(func(bool) { s.apply() })
	return s
}

func (w *Window) shortcutsTab(s *settingsDialog) (page *qtwidgets.QWidget, read func() (map[string]string, []string)) {
	page = qtwidgets.NewQWidget(nil)
	outer := qtwidgets.NewQVBoxLayout(page)

	note := qtwidgets.NewQLabelWithText("Click a shortcut and press the new keys. Clear it to leave the action without one.", nil)
	note.SetWordWrap(true)
	outer.AddWidget(note)

	scroll := qtwidgets.NewQScrollArea(page)
	scroll.SetWidgetResizable(true)
	inner := qtwidgets.NewQWidget(nil)
	form := qtwidgets.NewQFormLayout(inner)

	s.shortcutEdits = make(map[string]*qtwidgets.QKeySequenceEdit, len(actionSpecs))
	edits := make([]*qtwidgets.QKeySequenceEdit, len(actionSpecs))
	for i, spec := range actionSpecs {
		e := qtwidgets.NewQKeySequenceEdit(inner)
		e.SetObjectName("shortcut_" + spec.id)
		e.SetClearButtonEnabled(true)
		e.SetKeySequence(keySequence(w.cfg.Keybindings[spec.id]))
		e.SetMaximumSequenceLength(1)
		edits[i] = e
		s.shortcutEdits[spec.id] = e
		form.AddRowText(plainLabel(spec.label)+":", e)
	}
	scroll.SetWidget(inner)
	outer.AddWidgetFull(scroll, 1, 0)

	defaults := qtwidgets.NewQPushButtonWithText("Restore Defaults", nil)
	defaults.SetObjectName("restoreShortcutDefaults")
	s.restoreBtn = defaults
	defaults.OnClicked(func(bool) {
		for i, spec := range actionSpecs {
			edits[i].SetKeySequence(keySequence(config.DefaultKeybindings[spec.id]))
		}
	})
	row := qtwidgets.NewQHBoxLayout(nil)
	row.AddStretch()
	row.AddWidget(defaults)
	outer.AddLayout(row)

	read = func() (map[string]string, []string) {
		out := map[string]string{}
		for i, spec := range actionSpecs {
			out[spec.id] = edits[i].KeySequence().ToString()
		}
		var clashes []string
		for _, c := range config.Clashes(out) {
			clashes = append(clashes, labelClash(c))
		}
		return out, clashes
	}
	return page, read
}

func labelClash(clash config.Clash) string {
	var labels []string
	for _, id := range clash.Actions {
		label := id
		if i := slices.IndexFunc(actionSpecs, func(s actionSpec) bool { return s.id == id }); i >= 0 {
			label = plainLabel(actionSpecs[i].label)
		}
		labels = append(labels, label)
	}
	return clash.Key + ": " + strings.Join(labels, ", ")
}

func (w *Window) saveSettingsSize(width, height int) {
	c := w.cfg
	if width < minDialogWidth || height < minDialogHeight || (c.SettingsWidth == width && c.SettingsHeight == height) {
		return
	}
	if err := config.SetValues(w.cfgPath, map[string]any{"settings_width": width, "settings_height": height}); err != nil {
		w.setStatus("Could not save Settings dialog size: " + err.Error())
		return
	}
	c.SettingsWidth, c.SettingsHeight = width, height
}

// ShowSettings opens the modal Settings dialog and persists its size on close.
func (w *Window) ShowSettings() {
	s := w.newSettingsDialog()
	s.dlg.Exec()
	if s.dlg.Alive() {
		w.saveSettingsSize(s.dlg.Width(), s.dlg.Height())
		s.dlg.DeleteLater()
	}
}
