package mem

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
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

// TestHelperTargetProcess is not a regular test; when MENTALIST_TARGET_HELPER=1
// it acts as a live child process holding mutable primitive values in RAM so
// integration tests can scan, narrow down, and overwrite real process memory.
func TestHelperTargetProcess(t *testing.T) {
	if os.Getenv("MENTALIST_TARGET_HELPER") != "1" {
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
	cmd.Env = append(os.Environ(), "MENTALIST_TARGET_HELPER=1")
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
}
