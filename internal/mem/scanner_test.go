package mem

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

type helperGameState struct {
	health int32
	gold   int64
	mana   float32
	speed  float64
	arrows uint16
}

// Package-level pointer guarantees the state lives on the heap at a stable
// address rather than on a goroutine stack that can relocate on stack growth.
var liveHelperState *helperGameState

// TestHelperTargetProcess is not a regular test; when CORRUPTOR_TARGET_HELPER=1
// it acts as a live child process holding mutable primitive values in RAM so
// integration tests can scan, narrow down, and overwrite real process memory.
func TestHelperTargetProcess(t *testing.T) {
	if os.Getenv("CORRUPTOR_TARGET_HELPER") != "1" {
		return
	}
	liveHelperState = &helperGameState{
		health: 133742,
		gold:   9876543210,
		mana:   75.5,
		speed:  12.25,
		arrows: 420,
	}
	st := liveHelperState

	fmt.Printf("READY %d\n", os.Getpid())
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "SET_HEALTH":
			v, _ := strconv.ParseInt(fields[1], 10, 32)
			st.health = int32(v)
			fmt.Printf("OK %d\n", st.health)
		case "SET_MANA":
			v, _ := strconv.ParseFloat(fields[1], 32)
			st.mana = float32(v)
			fmt.Printf("OK %.3f\n", st.mana)
		case "SET_GOLD":
			v, _ := strconv.ParseInt(fields[1], 10, 64)
			st.gold = v
			fmt.Printf("OK %d\n", st.gold)
		case "GET":
			fmt.Printf("STATE %d %d %.3f %.3f %d\n", st.health, st.gold, st.mana, st.speed, st.arrows)
		case "QUIT":
			os.Exit(0)
		}
	}
	os.Exit(0)
}

func startTargetProcess(t *testing.T) (proc Process, send func(string) string, cleanup func()) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperTargetProcess$")
	cmd.Env = append(os.Environ(), "CORRUPTOR_TARGET_HELPER=1")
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

	reader := bufio.NewReader(stdout)
	readyLine, err := reader.ReadString('\n')
	if err != nil {
		_ = cmd.Process.Kill()
		t.Fatalf("read READY: %v", err)
	}
	if !strings.HasPrefix(readyLine, "READY ") {
		_ = cmd.Process.Kill()
		t.Fatalf("unexpected startup line: %q", readyLine)
	}

	send = func(msg string) string {
		t.Helper()
		if _, err := io.WriteString(stdin, msg+"\n"); err != nil {
			t.Fatalf("write to helper: %v", err)
		}
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read from helper: %v", err)
		}
		return strings.TrimSpace(line)
	}

	cleanup = func() {
		_, _ = io.WriteString(stdin, "QUIT\n")
		_ = stdin.Close()
		_ = cmd.Wait()
	}

	return Process{
		PID:         cmd.Process.Pid,
		Name:        "target-helper",
		DisplayName: "TargetGame.exe",
	}, send, cleanup
}

func TestLiveAutoScanNarrowAndWrite(t *testing.T) {
	proc, send, cleanup := startTargetProcess(t)
	defer cleanup()

	sc := NewScanner()
	if err := sc.Attach(proc); err != nil {
		t.Fatalf("Attach failed: %v", err)
	}
	defer sc.Detach()

	ctx := context.Background()

	// 1. Auto scan for initial health value (133742).
	step1, err := sc.FirstScan(ctx, "133742", TypeAuto, true, nil)
	if err != nil {
		t.Fatalf("FirstScan failed: %v", err)
	}
	if step1.Count == 0 {
		t.Fatalf("expected at least 1 match for 133742, got 0")
	}

	// 2. Mutate health in the target process and run NextScan (Exact).
	send("SET_HEALTH 246810")
	step2, err := sc.NextScan(ctx, "246810", ModeExact, nil)
	if err != nil {
		t.Fatalf("NextScan Exact failed: %v", err)
	}
	if step2.Count == 0 {
		t.Fatalf("expected matches after narrowing to 246810, got 0")
	}
	if step2.Count > step1.Count {
		t.Fatalf("expected narrowed count <= %d, got %d", step1.Count, step2.Count)
	}

	// 3. Test Undo and then Decreased mode!
	prev, ok := sc.Undo()
	if !ok || prev.Step != 1 {
		t.Fatalf("Undo returned ok=%v step=%d, want step 1", ok, prev.Step)
	}
	// Re-apply step 2.
	step2, err = sc.NextScan(ctx, "246810", ModeExact, nil)
	if err != nil {
		t.Fatalf("re-run NextScan failed: %v", err)
	}

	// Decrease health and verify ModeDecreased finds it.
	send("SET_HEALTH 199999")
	step3, err := sc.NextScan(ctx, "", ModeDecreased, nil)
	if err != nil {
		t.Fatalf("NextScan Decreased failed: %v", err)
	}
	if step3.Count == 0 {
		t.Fatalf("expected match for ModeDecreased, got 0")
	}

	// Find the Int32 match and overwrite RAM with 999999.
	var healthMatch *Match
	for i := range step3.Matches {
		if step3.Matches[i].Type == TypeInt32 {
			healthMatch = &step3.Matches[i]
			break
		}
	}
	if healthMatch == nil {
		t.Fatalf("expected an Int32 match, got %+v", step3.Matches)
	}

	written, err := sc.WriteValue(healthMatch.Addr, healthMatch.Type, "999999")
	if err != nil {
		t.Fatalf("WriteValue failed: %v", err)
	}
	if written.String() != "999999" {
		t.Fatalf("written value = %q, want 999999", written.String())
	}

	state := send("GET")
	if !strings.HasPrefix(state, "STATE 999999 ") {
		t.Fatalf("target process state after RAM write = %q, want health 999999", state)
	}
}

func TestLiveFloatAutoScanAndWrite(t *testing.T) {
	proc, send, cleanup := startTargetProcess(t)
	defer cleanup()

	sc := NewScanner()
	if err := sc.Attach(proc); err != nil {
		t.Fatalf("Attach failed: %v", err)
	}
	defer sc.Detach()

	ctx := context.Background()
	step1, err := sc.FirstScan(ctx, "75.5", TypeAuto, true, nil)
	if err != nil {
		t.Fatalf("FirstScan float failed: %v", err)
	}
	if step1.Count == 0 {
		t.Fatalf("expected float match for 75.5")
	}

	send("SET_MANA 42.25")
	step2, err := sc.NextScan(ctx, "42.25", ModeExact, nil)
	if err != nil {
		t.Fatalf("NextScan float failed: %v", err)
	}
	if step2.Count == 0 {
		t.Fatalf("expected float match after narrowing to 42.25")
	}

	// Narrow once more so transient stack copies (especially under -race) are eliminated.
	send("SET_MANA 88.75")
	step3, err := sc.NextScan(ctx, "88.75", ModeExact, nil)
	if err != nil {
		t.Fatalf("NextScan float step 3 failed: %v", err)
	}
	if step3.Count == 0 {
		t.Fatalf("expected float match after narrowing to 88.75")
	}

	var manaMatch *Match
	for i := range step3.Matches {
		if step3.Matches[i].Type == TypeFloat32 {
			manaMatch = &step3.Matches[i]
			break
		}
	}
	if manaMatch == nil {
		t.Fatalf("expected Float32 match, got %+v", step3.Matches)
	}

	if _, err := sc.WriteValue(manaMatch.Addr, manaMatch.Type, "500.5"); err != nil {
		t.Fatalf("WriteValue float failed: %v", err)
	}

	state := send("GET")
	if !strings.Contains(state, " 500.500 ") {
		t.Fatalf("target process state after float write = %q, want mana 500.500", state)
	}
}

func TestFriendlyProcessNameProton(t *testing.T) {
	name, isProton := friendlyProcessName(
		"wine64-preloade",
		[]string{`C:\Program Files (x86)\Steam\steamapps\common\Hades\x64\Hades.exe`, "-fullscreen"},
		"/home/user/.steam/steam/steamapps/common/Proton - Experimental/files/bin/wine64-preloader",
	)
	if name != "Hades.exe" || !isProton {
		t.Fatalf("got (%q, %v), want (Hades.exe, true)", name, isProton)
	}
}

func TestSaveAndResolveTable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hades.json")
	tbl := Table{
		AppName: "Hades.exe",
		Entries: []SavedEntry{
			{
				Label:        "Gold",
				Addr:         0x10002000,
				Module:       "Hades.exe",
				ModuleOffset: 0x2000,
				Type:         "Int32",
				Frozen:       true,
				FreezeValue:  "99999",
			},
			{
				Label: "Dynamic HP",
				Addr:  0x7f001234,
				Type:  "Float32",
			},
		},
	}
	if err := SaveTable(path, tbl); err != nil {
		t.Fatalf("SaveTable: %v", err)
	}
	loaded, exists, err := LoadTable(path)
	if err != nil || !exists {
		t.Fatalf("LoadTable: exists=%v err=%v", exists, err)
	}
	if len(loaded.Entries) != 2 || loaded.Entries[0].Label != "Gold" {
		t.Fatalf("unexpected loaded table: %+v", loaded)
	}

	bases := map[string]uint64{"Hades.exe": 0x555500000000}
	addr, byMod := ResolveSavedAddress(loaded.Entries[0], bases)
	if !byMod || addr != 0x555500002000 {
		t.Fatalf("ResolveSavedAddress module = (0x%x, %v), want (0x555500002000, true)", addr, byMod)
	}
	addr2, byMod2 := ResolveSavedAddress(loaded.Entries[1], bases)
	if byMod2 || addr2 != 0x7f001234 {
		t.Fatalf("ResolveSavedAddress raw = (0x%x, %v), want (0x7f001234, false)", addr2, byMod2)
	}
}

func TestProcessFormattingFilteringAndListing(t *testing.T) {
	if got := (Process{RSSBytes: 512}).FormatRSS(); got != "512 B" {
		t.Errorf("FormatRSS B = %q", got)
	}
	if got := (Process{RSSBytes: 4096}).FormatRSS(); got != "4 KB" {
		t.Errorf("FormatRSS KB = %q", got)
	}
	if got := (Process{RSSBytes: 5 * 1024 * 1024}).FormatRSS(); got != "5.0 MB" {
		t.Errorf("FormatRSS MB = %q", got)
	}
	if got := (Process{RSSBytes: 2 * 1024 * 1024 * 1024}).FormatRSS(); got != "2.0 GB" {
		t.Errorf("FormatRSS GB = %q", got)
	}

	if !isBackgroundHelper(Process{Name: "dbus-daemon", DisplayName: "dbus-daemon"}) {
		t.Errorf("dbus-daemon should be filtered")
	}
	if !isBackgroundHelper(Process{Name: "Steam.exe", DisplayName: "Steam.exe", IsProton: true}) {
		t.Errorf("Steam.exe should be filtered")
	}
	if !isBackgroundHelper(Process{Name: "xdg-desktop-portal-kde", DisplayName: "xdg-desktop-portal-kde"}) {
		t.Errorf("xdg-desktop-portal should be filtered")
	}
	if !isBackgroundHelper(Process{Name: "helper", DisplayName: "helper", Exe: "/usr/lib/helper"}) {
		t.Errorf("/usr/lib helper should be filtered")
	}
	if isBackgroundHelper(Process{Name: "Hades.exe", DisplayName: "Hades.exe", Exe: "/usr/lib/wine", IsProton: true}) {
		t.Errorf("Proton game Hades.exe should NOT be filtered")
	}

	if name, proton := friendlyProcessName("my_long_app_nam", []string{"/opt/my_long_app_name"}, "/opt/my_long_app_name"); name != "my_long_app_name" || proton {
		t.Errorf("friendlyProcessName truncated comm = (%q, %v)", name, proton)
	}
	if name, _ := friendlyProcessName("", []string{"/usr/bin/foo"}, ""); name != "foo" {
		t.Errorf("friendlyProcessName arg fallback = %q", name)
	}
	if name, _ := friendlyProcessName("", nil, ""); name != "unknown" {
		t.Errorf("friendlyProcessName empty = %q", name)
	}

	// ListProcesses should discover our live child process.
	proc, _, cleanup := startTargetProcess(t)
	defer cleanup()

	all, err := ListProcesses(true)
	if err != nil {
		t.Fatalf("ListProcesses(true): %v", err)
	}
	found := false
	for _, p := range all {
		if p.PID == proc.PID {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected live helper PID %d in ListProcesses(true)", proc.PID)
	}
	if _, err := ListProcesses(false); err != nil {
		t.Fatalf("ListProcesses(false): %v", err)
	}
}

func TestMapsParsingAndDescribeAddress(t *testing.T) {
	lines := []string{
		"00400000-00401000 r--p 00000000 08:01 1234 /opt/My Game/game.bin",
		"00401000-00405000 rw-p 00001000 08:01 1234 /opt/My Game/game.bin (deleted)",
		"7f000000-7f010000 rw-p 00000000 00:00 0 [heap]",
		"7f010000-7f020000 rw-p 00000000 00:00 0",
		"7f020000-7f030000 rw-s 00000000 00:00 0 /dev/shm/foo",
		"7f030000-7f040000 rw-p 00000000 00:00 0 /dev/dri/card0",
		"7f040000-7f050000 rw-p 00000000 00:00 0 anon_inode:dmabuf",
		"ffffffffff600000-ffffffffff601000 r-xp 00000000 00:00 0 [vsyscall]",
		"bad line",
	}

	var regions []Region
	for _, l := range lines {
		if r, ok := parseMapsLine(l); ok {
			regions = append(regions, r)
		}
	}
	if len(regions) != 8 {
		t.Fatalf("parsed %d regions, want 8", len(regions))
	}
	if regions[0].IsScannable() {
		t.Errorf("r--p should not be scannable")
	}
	if !regions[1].IsScannable() || regions[1].Module != "game.bin" || regions[1].Size() != 0x4000 {
		t.Errorf("unexpected writable module region: %+v", regions[1])
	}
	if !regions[2].IsScannable() || regions[2].Label() != "[heap]" {
		t.Errorf("unexpected heap region: %+v", regions[2])
	}
	if !regions[3].IsScannable() || regions[3].Label() != "[anon]" {
		t.Errorf("unexpected anon region: %+v", regions[3])
	}
	if regions[4].IsScannable() || regions[5].IsScannable() || regions[6].IsScannable() || regions[7].IsScannable() {
		t.Errorf("shared/dev/anon_inode/vsyscall should not be scannable")
	}

	bases := ModuleBases(regions)
	if bases["game.bin"] != 0x00400000 {
		t.Fatalf("game.bin base = 0x%x, want 0x400000", bases["game.bin"])
	}
	lbl, mod, off := DescribeAddress(regions, bases, 0x00401234)
	if lbl != "game.bin+0x1234" || mod != "game.bin" || off != 0x1234 {
		t.Fatalf("DescribeAddress module = (%q, %q, 0x%x)", lbl, mod, off)
	}
	lbl, mod, _ = DescribeAddress(regions, bases, 0x7f000100)
	if lbl != "[heap]" || mod != "" {
		t.Fatalf("DescribeAddress heap = (%q, %q)", lbl, mod)
	}
	lbl, _, _ = DescribeAddress(regions, bases, 0x99999999)
	if lbl != "[unknown]" {
		t.Fatalf("DescribeAddress unknown = %q", lbl)
	}
}

func TestScannerLifecycleRefreshReadAndErrors(t *testing.T) {
	sc := NewScanner()
	ctx := context.Background()

	// Unattached errors.
	if _, ok := sc.Attached(); ok {
		t.Fatalf("expected unattached")
	}
	if _, err := sc.FirstScan(ctx, "100", TypeInt32, true, nil); err == nil {
		t.Errorf("expected error on FirstScan while unattached")
	}
	if _, err := sc.NextScan(ctx, "100", ModeExact, nil); err == nil {
		t.Errorf("expected error on NextScan while unattached")
	}
	if _, err := sc.ReadValue(0x1000, TypeInt32); err == nil {
		t.Errorf("expected error on ReadValue while unattached")
	}
	if _, err := sc.WriteValue(0x1000, TypeInt32, "5"); err == nil {
		t.Errorf("expected error on WriteValue while unattached")
	}
	if lbl, _, _ := sc.DescribeAttachedAddress(0x1000); lbl != "[unknown]" {
		t.Errorf("expected [unknown] while unattached, got %q", lbl)
	}

	// ProcessMem nil & invalid PID checks.
	var nilPM *ProcessMem
	if err := nilPM.Close(); err != nil {
		t.Errorf("nilPM.Close() = %v", err)
	}
	if _, err := nilPM.ReadAt(0x1000, make([]byte, 4)); err == nil {
		t.Errorf("expected error on nilPM.ReadAt")
	}
	if err := nilPM.WriteAt(0x1000, []byte{1}); err == nil {
		t.Errorf("expected error on nilPM.WriteAt")
	}
	if _, err := OpenProcessMem(999999999); err == nil {
		t.Errorf("expected error opening nonexistent PID")
	}

	// Live process lifecycle: Int64 scan, RefreshMatches, ModeIncreased, ModeUnchanged, Reset, Cancel.
	proc, send, cleanup := startTargetProcess(t)
	defer cleanup()

	if err := sc.Attach(proc); err != nil {
		t.Fatalf("Attach: %v", err)
	}
	defer sc.Detach()

	if got, ok := sc.Attached(); !ok || got.PID != proc.PID {
		t.Fatalf("Attached = (%+v, %v)", got, ok)
	}
	if _, err := sc.NextScan(ctx, "100", ModeExact, nil); err == nil {
		t.Errorf("expected error on NextScan before FirstScan")
	}
	if _, err := sc.ReadValue(0x1000, TypeAuto); err == nil {
		t.Errorf("expected error reading TypeAuto directly")
	}

	// Progress callback & unaligned scan on Int64 gold (9876543210).
	progCalls := 0
	step1, err := sc.FirstScan(ctx, "9876543210", TypeInt64, false, func(done, total uint64) {
		progCalls++
	})
	if err != nil || step1.Count == 0 || progCalls == 0 {
		t.Fatalf("FirstScan Int64: count=%d prog=%d err=%v", step1.Count, progCalls, err)
	}
	if len(sc.History()) != 1 || len(sc.CurrentMatches()) != step1.Count {
		t.Fatalf("History/CurrentMatches mismatch")
	}

	// Empty Exact input must error.
	if _, err := sc.NextScan(ctx, "   ", ModeExact, nil); err == nil {
		t.Errorf("expected error on empty NextScan Exact input")
	}

	// Increase gold and run ModeIncreased + ModeUnchanged.
	send("SET_GOLD 9876544000")
	nextProg := 0
	step2, err := sc.NextScan(ctx, "", ModeIncreased, func(done, total int) { nextProg++ })
	if err != nil || step2.Count == 0 || nextProg == 0 {
		t.Fatalf("NextScan Increased: count=%d prog=%d err=%v", step2.Count, nextProg, err)
	}

	// WriteValue updates RAM and scanner state so ModeUnchanged keeps it.
	addr := step2.Matches[0].Addr
	if _, err := sc.WriteValue(addr, TypeInt64, "9876545000"); err != nil {
		t.Fatalf("WriteValue Int64: %v", err)
	}
	vRead, err := sc.ReadValue(addr, TypeInt64)
	if err != nil || vRead.String() != "9876545000" {
		t.Fatalf("ReadValue = (%q, %v)", vRead.String(), err)
	}
	if lbl, _, _ := sc.DescribeAttachedAddress(addr); lbl == "[unknown]" {
		t.Errorf("expected valid region label for matched address")
	}
	refreshed, err := sc.RefreshMatches(10)
	if err != nil || len(refreshed) == 0 || refreshed[0].Value.String() != "9876545000" {
		t.Fatalf("RefreshMatches = (%+v, %v)", refreshed, err)
	}
	step3, err := sc.NextScan(ctx, "", ModeUnchanged, nil)
	if err != nil || step3.Count == 0 {
		t.Fatalf("NextScan Unchanged after WriteValue: count=%d err=%v", step3.Count, err)
	}

	// Canceled context returns context.Canceled.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := sc.FirstScan(cctx, "100", TypeInt32, true, nil); err == nil {
		t.Errorf("expected canceled error")
	}

	// Reset clears history.
	sc.Reset()
	if len(sc.History()) != 0 || sc.CurrentMatches() != nil {
		t.Fatalf("expected empty history after Reset")
	}
}

func TestStorePathsAndEdgeCases(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	p, err := TablePath("Hades (Proton)!.exe")
	if err != nil || !strings.HasSuffix(p, "hades__proton__.exe.json") {
		t.Fatalf("TablePath = (%q, %v)", p, err)
	}
	if got := sanitizeFilename("///"); got != "default" {
		t.Fatalf("sanitizeFilename fallback = %q", got)
	}
	// Missing file returns exists=false, err=nil.
	if _, exists, err := LoadTable(p); exists || err != nil {
		t.Fatalf("LoadTable missing = (%v, %v)", exists, err)
	}
	// Corrupt JSON returns error.
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("{bad"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadTable(p); err == nil {
		t.Fatalf("expected error on corrupt table JSON")
	}

	// Relative XDG_CONFIG_HOME is ignored per XDG spec; falls back to ~/.config.
	t.Setenv("XDG_CONFIG_HOME", "relative/dir")
	d, err := TablesDir()
	if err != nil || !strings.HasSuffix(d, filepath.Join(".config", "corruptor", "tables")) {
		t.Fatalf("TablesDir relative XDG = (%q, %v)", d, err)
	}
	// Missing HOME + empty XDG_CONFIG_HOME returns an error.
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")
	if _, err := TablePath("game"); err == nil {
		t.Fatalf("expected TablePath error when HOME is unset")
	}

	// LoadTable permission error.
	if os.Geteuid() != 0 {
		noRead := filepath.Join(t.TempDir(), "secret.json")
		if err := os.WriteFile(noRead, []byte(`{}`), 0o000); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(noRead, 0o600)
		if _, _, err := LoadTable(noRead); err == nil {
			t.Fatalf("expected LoadTable permission error")
		}
	}
}

func TestRefreshMatchesPreservesNextScanBaseline(t *testing.T) {
	proc, send, cleanup := startTargetProcess(t)
	defer cleanup()

	sc := NewScanner()
	if err := sc.Attach(proc); err != nil {
		t.Fatalf("Attach: %v", err)
	}
	defer sc.Detach()

	ctx := context.Background()
	step1, err := sc.FirstScan(ctx, "133742", TypeInt32, true, nil)
	if err != nil || step1.Count == 0 {
		t.Fatalf("FirstScan: count=%d err=%v", step1.Count, err)
	}

	// Change health in target process, then run RefreshMatches (as the live timer does).
	send("SET_HEALTH 100000")
	refreshed, err := sc.RefreshMatches(500)
	if err != nil || len(refreshed) == 0 {
		t.Fatalf("RefreshMatches: len=%d err=%v", len(refreshed), err)
	}
	sawLive := false
	for _, m := range refreshed {
		if m.Value.String() == "100000" {
			sawLive = true
			break
		}
	}
	if !sawLive {
		t.Fatalf("RefreshMatches did not observe live value 100000")
	}

	// NextScan(ModeDecreased) MUST still find the address because RefreshMatches
	// did not overwrite the stored scan baseline (133742).
	step2, err := sc.NextScan(ctx, "", ModeDecreased, nil)
	if err != nil || step2.Count == 0 {
		t.Fatalf("NextScan(ModeDecreased) after RefreshMatches: count=%d err=%v", step2.Count, err)
	}
	found := false
	for _, m := range step2.Matches {
		if m.Value.String() == "100000" && m.PrevValue.String() == "133742" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected match with Value=100000 PrevValue=133742, got %+v", step2.Matches)
	}
}

func TestScanBufferPageStraddleOverlapAndTruncation(t *testing.T) {
	// Regression: unaligned Float32(75.5) = [00 00 97 42] placed at offset 4094
	// has all-zero bytes in page 0 [0:4096] and non-zero bytes in page 1 [4096:4098].
	buf := make([]byte, 8192)
	binary.LittleEndian.PutUint32(buf[4094:], math.Float32bits(75.5))
	// Also place Float64(12.25) straddling offset 4092? Put it at page boundary of a second buffer.
	buf64 := make([]byte, 8192)
	binary.LittleEndian.PutUint64(buf64[4092:], math.Float64bits(12.25))

	f32Specs, _ := ParseTarget("75.5", TypeFloat32)
	var local []Match
	var total atomic.Int64
	var trunc atomic.Bool
	scanBuffer(buf, 0x10000, len(buf), f32Specs, false, "[heap]", "", 0, &local, &total, &trunc)
	if len(local) != 1 || local[0].Addr != 0x10000+4094 {
		t.Fatalf("unaligned Float32 straddling zero page: got %+v, want addr 0x%x", local, 0x10000+4094)
	}

	f64Specs, _ := ParseTarget("12.25", TypeFloat64)
	local = nil
	total.Store(0)
	trunc.Store(false)
	scanBuffer(buf64, 0x20000, len(buf64), f64Specs, false, "game.bin", "game.bin", 0x10000, &local, &total, &trunc)
	if len(local) != 1 || local[0].Addr != 0x20000+4092 || local[0].ModuleOffset != 0x10000+4092 {
		t.Fatalf("unaligned Float64 straddling zero page: got %+v", local)
	}

	// Overlap boundary: match starting at maxMatchOff-2 (straddling into overlap) IS emitted,
	// while match starting at maxMatchOff (inside overlap) is NOT emitted.
	ovBuf := make([]byte, 16)
	binary.LittleEndian.PutUint32(ovBuf[6:], 0x11223344)
	binary.LittleEndian.PutUint32(ovBuf[10:], 0x11223344)
	intSpecs, _ := ParseTarget("0x11223344", TypeInt32)
	local = nil
	total.Store(0)
	trunc.Store(false)
	scanBuffer(ovBuf, 0x30000, 8, intSpecs, false, "[anon]", "", 0, &local, &total, &trunc)
	if len(local) != 1 || local[0].Addr != 0x30006 {
		t.Fatalf("overlap boundary scan: got %+v, want single match at 0x30006", local)
	}

	// Aligned float scan with unaligned baseAddr exercises startOff/rem calculation.
	abuf := make([]byte, 32)
	binary.LittleEndian.PutUint32(abuf[2:], math.Float32bits(75.5)) // baseAddr=0x10002 -> addr=0x10004 (4-byte aligned)
	binary.LittleEndian.PutUint32(abuf[8:], math.Float32bits(75.5)) // addr=0x1000a (not aligned)
	local = nil
	total.Store(0)
	trunc.Store(false)
	scanBuffer(abuf, 0x10002, len(abuf), f32Specs, true, "[anon]", "", 0, &local, &total, &trunc)
	if len(local) != 1 || local[0].Addr != 0x10004 {
		t.Fatalf("aligned float with unaligned baseAddr: got %+v, want 0x10004", local)
	}

	// isAllZero tail bytes (length not a multiple of 8).
	if !isAllZero(make([]byte, 13)) {
		t.Errorf("isAllZero(13 zeros) = false")
	}
	nonZeroTail := make([]byte, 13)
	nonZeroTail[12] = 1
	if isAllZero(nonZeroTail) {
		t.Errorf("isAllZero(non-zero tail) = true")
	}

	// Truncation cap when maxFirstScanMatches is reached.
	origCap := maxFirstScanMatches
	maxFirstScanMatches = 2
	defer func() { maxFirstScanMatches = origCap }()

	zeroBuf := make([]byte, 64)
	zeroSpecs, _ := ParseTarget("0", TypeInt32)
	local = nil
	total.Store(0)
	trunc.Store(false)
	scanBuffer(zeroBuf, 0x40000, len(zeroBuf), zeroSpecs, true, "[anon]", "", 0, &local, &total, &trunc)
	if !trunc.Load() || len(local) != 2 {
		t.Fatalf("expected truncation at 2, got trunc=%v len=%d", trunc.Load(), len(local))
	}
}

func TestFirstScanTruncationCancelAndNextScanFallbacks(t *testing.T) {
	proc, _, cleanup := startTargetProcess(t)
	defer cleanup()

	sc := NewScanner()
	if err := sc.Attach(proc); err != nil {
		t.Fatalf("Attach: %v", err)
	}
	defer sc.Detach()

	// Re-attaching closes the previous ProcessMem cleanly.
	if err := sc.Attach(proc); err != nil {
		t.Fatalf("re-Attach: %v", err)
	}

	// Live truncation test with lowered cap.
	origCap := maxFirstScanMatches
	maxFirstScanMatches = 5
	step, err := sc.FirstScan(context.Background(), "0", TypeInt32, true, nil)
	maxFirstScanMatches = origCap
	if err != nil {
		t.Fatalf("truncated FirstScan: %v", err)
	}
	if !step.Truncated || step.Count == 0 {
		t.Fatalf("expected truncated scan with hits, got %+v", step)
	}

	// Undo when only 1 step exists clears history and returns false.
	if _, ok := sc.Undo(); ok {
		t.Fatalf("expected Undo on single step to return false")
	}
	if _, ok := sc.Undo(); ok {
		t.Fatalf("expected Undo on empty history to return false")
	}

	// Mid-flight cancel inside onProgress must return context.Canceled without deadlocking.
	ctx, cancel := context.WithCancel(context.Background())
	_, err = sc.FirstScan(ctx, "0", TypeInt32, true, func(done, total uint64) {
		cancel()
	})
	if err != nil && !errors.Is(err, context.Canceled) {
		t.Fatalf("unexpected error on mid-flight cancel: %v", err)
	}

	// Synthetic NextScan fallback test: include an unmapped address next to a valid one
	// so batched ReadAt fails and falls back to per-candidate ReadAt.
	step1, err := sc.FirstScan(context.Background(), "133742", TypeInt32, true, nil)
	if err != nil || step1.Count == 0 {
		t.Fatalf("FirstScan 133742: count=%d err=%v", step1.Count, err)
	}
	validMatch := step1.Matches[0]
	sc.mu.Lock()
	sc.history[len(sc.history)-1].Matches = []Match{
		{Addr: validMatch.Addr - 16, Type: TypeInt32, Value: validMatch.Value},
		{Addr: 0x1000, Type: TypeInt32, Value: validMatch.Value}, // unmapped
		validMatch,
	}
	sc.mu.Unlock()

	// Invalid input for all candidate types returns an error.
	if _, err := sc.NextScan(context.Background(), "notanumber", ModeExact, nil); err == nil {
		t.Errorf("expected error for invalid NextScan input")
	}
	// Canceled context in NextScan returns context.Canceled.
	cctx, ccancel := context.WithCancel(context.Background())
	ccancel()
	if _, err := sc.NextScan(cctx, "", ModeChanged, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("expected context.Canceled from NextScan, got %v", err)
	}
	// NextScan(ModeUnchanged) with an unmapped address triggers individual read fallback cleanly.
	step2, err := sc.NextScan(context.Background(), "", ModeUnchanged, nil)
	if err != nil || step2.Count == 0 {
		t.Fatalf("NextScan fallback: count=%d err=%v", step2.Count, err)
	}

	// WriteValue error paths (invalid input & unmapped address).
	if _, err := sc.WriteValue(validMatch.Addr, TypeInt32, "bogus"); err == nil {
		t.Errorf("expected WriteValue error on bogus input")
	}
	if _, err := sc.WriteValue(0x1000, TypeInt32, "5"); err == nil {
		t.Errorf("expected WriteValue error on unmapped address")
	}
	if _, err := sc.ReadValue(0x1000, TypeInt32); err == nil {
		t.Errorf("expected ReadValue error on unmapped address")
	}

	// RefreshMatches on empty history returns nil, nil.
	sc.Reset()
	if got, err := sc.RefreshMatches(10); err != nil || got != nil {
		t.Fatalf("RefreshMatches empty = (%v, %v)", got, err)
	}
}

func TestProcessMemIOAndMapsEdgeCases(t *testing.T) {
	// Test ProcessMem backed by a small temp file to hit short reads, EOF, out-of-range, and post-Close.
	f, err := os.CreateTemp(t.TempDir(), "mem-*")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte{1, 2}); err != nil {
		t.Fatal(err)
	}
	pm := &ProcessMem{pid: 123, file: f}

	// Out-of-range addresses (> MaxInt64).
	if _, err := pm.ReadAt(math.MaxInt64+1, make([]byte, 4)); err == nil {
		t.Errorf("expected ReadAt out-of-range error")
	}
	if err := pm.WriteAt(math.MaxInt64+1, []byte{1}); err == nil {
		t.Errorf("expected WriteAt out-of-range error")
	}

	// Partial read hitting EOF returns (n, nil), and Scanner.ReadValue reports a clean short read error.
	var buf [4]byte
	n, err := pm.ReadAt(0, buf[:])
	if err != nil || n != 2 {
		t.Fatalf("partial ReadAt = (%d, %v), want (2, nil)", n, err)
	}
	sc := NewScanner()
	sc.pm = pm
	if _, err := sc.ReadValue(0, TypeInt32); err == nil || strings.Contains(err.Error(), "%!w") {
		t.Fatalf("expected clean short-read error from ReadValue, got %v", err)
	}

	// WriteAt and Close twice.
	if err := pm.WriteAt(0, []byte{9, 8}); err != nil {
		t.Fatalf("WriteAt: %v", err)
	}
	if err := pm.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := pm.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := pm.ReadAt(0, buf[:]); err == nil {
		t.Errorf("expected ReadAt error after Close")
	}
	if err := pm.WriteAt(0, []byte{1}); err == nil {
		t.Errorf("expected WriteAt error after Close")
	}

	// OpenProcessMem permission error on PID 1 when non-root.
	if os.Geteuid() != 0 {
		if _, err := OpenProcessMem(1); err == nil || !strings.Contains(err.Error(), "CAP_SYS_PTRACE") {
			t.Errorf("OpenProcessMem(1) = %v, want permission hint", err)
		}
	}

	// Maps edge cases.
	if sz := (Region{Start: 0x2000, End: 0x1000}).Size(); sz != 0 {
		t.Errorf("inverted Region.Size() = %d, want 0", sz)
	}
	if (Region{Start: 0x2000, End: 0x1000, Perms: "rw-p"}).IsScannable() {
		t.Errorf("inverted Region should not be scannable")
	}
	if (Region{Start: 0x1000, End: 0x2000, Perms: "rw"}).IsScannable() {
		t.Errorf("short Perms should not be scannable")
	}
	if (Region{Start: 0x1000, End: 0x2000, Perms: "rw-p", Pathname: "[vdso]"}).IsScannable() {
		t.Errorf("[vdso] should not be scannable")
	}
	if _, ok := parseMapsLine("noshortdash rw-p 0000 00:00 0"); ok {
		t.Errorf("malformed range without dash should fail")
	}
	if _, ok := parseMapsLine("zzzz-1000 rw-p 0000 00:00 0"); ok {
		t.Errorf("non-hex range should fail")
	}
	if got := extractPathname("only five fields here 0"); got != "" {
		t.Errorf("extractPathname(<6 fields) = %q", got)
	}
	if _, err := ReadMaps(999999999); err == nil {
		t.Errorf("ReadMaps invalid PID should fail")
	}
	// DescribeAddress with nil bases falls back safely to region label.
	lbl, mod, off := DescribeAddress([]Region{{Start: 0x1000, End: 0x2000, Module: "lib.so"}}, nil, 0x1234)
	if lbl != "lib.so" || mod != "" || off != 0 {
		t.Errorf("DescribeAddress nil bases = (%q, %q, 0x%x)", lbl, mod, off)
	}
}

func TestProcSyntheticDiscoveryAndFiltering(t *testing.T) {
	// targetUIDFrom covers root + SUDO_UID edge cases.
	if got := targetUIDFrom(1000, "2000"); got != 1000 {
		t.Errorf("non-root targetUIDFrom = %d, want 1000", got)
	}
	if got := targetUIDFrom(0, "1001"); got != 1001 {
		t.Errorf("root+SUDO_UID targetUIDFrom = %d, want 1001", got)
	}
	if got := targetUIDFrom(0, "notanumber"); got != 0 {
		t.Errorf("root+bad SUDO_UID targetUIDFrom = %d, want 0", got)
	}
	if got := targetUIDFrom(0, ""); got != 0 {
		t.Errorf("root+empty SUDO_UID targetUIDFrom = %d, want 0", got)
	}

	// Build a synthetic /proc directory.
	procRoot := t.TempDir()
	writeProc := func(pid int, status, cmdline, exeTarget string) {
		dir := filepath.Join(procRoot, strconv.Itoa(pid))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if status != "" {
			if err := os.WriteFile(filepath.Join(dir, "status"), []byte(status), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if cmdline != "" {
			if err := os.WriteFile(filepath.Join(dir, "cmdline"), []byte(cmdline), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if exeTarget != "" {
			_ = os.Symlink(exeTarget, filepath.Join(dir, "exe"))
		}
	}

	// Non-numeric dir and regular file should be ignored.
	_ = os.MkdirAll(filepath.Join(procRoot, "sys"), 0o755)
	_ = os.WriteFile(filepath.Join(procRoot, "uptime"), []byte("123"), 0o644)

	// Kernel thread (no VmSize) -> skipped.
	writeProc(2, "Name:\tkthreadd\nUid:\t1000\t1000\n", "kthreadd\x00", "")
	// Different UID (500) -> skipped when wantUID=1000 or wantUID=0.
	writeProc(3, "Name:\tsysd\nUid:\t500\t500\nVmSize:\t100 kB\nVmRSS:\t10 kB\n", "/sbin/sysd\x00", "")
	// Missing cmdline -> skipped.
	writeProc(4, "Name:\tnocmd\nUid:\t1000\t1000\nVmSize:\t100 kB\nVmRSS:\t10 kB\n", "", "")
	// Truncated 15-char Steam wrapper launching a Proton .exe -> filtered as background helper!
	writeProc(10, "Name:\tsteam-launch-wr\nUid:\t1000\t1000\nVmSize:\t500 kB\nVmRSS:\t50 kB\n",
		"/usr/bin/steam-launch-wrapper\x00--\x00Hades.exe\x00", "/usr/bin/steam-launch-wrapper")
	// Actual Proton game -> kept and floated to top!
	writeProc(20, "Name:\twine64-preloade\nUid:\t1000\t1000\nVmSize:\t10000 kB\nVmRSS:\t2048 kB\n",
		"C:\\Games\\Hades.exe\x00", "/opt/proton/bin/wine64-preloader")
	// Native app with (deleted) exe symlink -> "(deleted)" stripped!
	writeProc(30, "Name:\tmygame\nUid:\t1000\t1000\nVmSize:\t5000 kB\nVmRSS:\t1024 kB\n",
		"/opt/mygame\x00", "/opt/mygame (deleted)")
	// Same RSS and name to test PID tie-breaker and alphabetical tie-breaker.
	writeProc(31, "Name:\talpha\nUid:\t1000\t1000\nVmSize:\t5000 kB\nVmRSS:\t1024 kB\n",
		"/opt/alpha\x00", "/opt/alpha")
	writeProc(32, "Name:\talpha\nUid:\t1000\t1000\nVmSize:\t5000 kB\nVmRSS:\t1024 kB\n",
		"/opt/alpha\x00", "/opt/alpha")

	// Self PID (99) is skipped.
	writeProc(99, "Name:\tcorruptor\nUid:\t1000\t1000\nVmSize:\t5000 kB\nVmRSS:\t9999 kB\n", "/opt/corruptor\x00", "")

	procs, err := listProcessesFrom(procRoot, 99, 1000, false)
	if err != nil {
		t.Fatalf("listProcessesFrom: %v", err)
	}
	if len(procs) != 4 {
		t.Fatalf("got %d procs (%+v), want 4", len(procs), procs)
	}
	if procs[0].PID != 20 || !procs[0].IsProton {
		t.Errorf("expected Proton game first, got %+v", procs[0])
	}
	if procs[1].PID != 31 || procs[2].PID != 32 || procs[3].PID != 30 {
		t.Errorf("unexpected tie-break order: %+v", procs[1:])
	}
	if procs[3].DisplayName != "mygame" || strings.Contains(procs[3].Exe, "(deleted)") {
		t.Errorf("expected (deleted) stripped, got %+v", procs[3])
	}

	// Running as root (wantUID=0) still excludes system UID 500 (<1000) and includes UID 1000.
	rootProcs, err := listProcessesFrom(procRoot, 99, 0, true)
	if err != nil {
		t.Fatalf("listProcessesFrom root: %v", err)
	}
	for _, p := range rootProcs {
		if p.PID == 3 {
			t.Errorf("system UID 500 should be excluded when wantUID=0")
		}
	}

	// Non-existent procRoot returns error.
	if _, err := listProcessesFrom(filepath.Join(procRoot, "nope"), 1, 1000, true); err == nil {
		t.Errorf("expected error for missing procRoot")
	}
}
