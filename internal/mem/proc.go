package mem

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Process describes a running Linux user-space process.
type Process struct {
	PID         int
	Name        string // /proc/<pid>/comm
	DisplayName string // Friendly name (resolves Wine/Proton .exe names)
	Cmdline     string
	Exe         string
	UID         int
	RSSBytes    uint64
	IsProton    bool // True when running a Windows .exe under Proton/Wine
}

// FormatRSS returns a human-readable resident memory string (e.g. "142 MB").
func (p Process) FormatRSS() string {
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case p.RSSBytes >= gb:
		return fmt.Sprintf("%.1f GB", float64(p.RSSBytes)/gb)
	case p.RSSBytes >= mb:
		return fmt.Sprintf("%.1f MB", float64(p.RSSBytes)/mb)
	case p.RSSBytes >= kb:
		return fmt.Sprintf("%d KB", p.RSSBytes/kb)
	default:
		return fmt.Sprintf("%d B", p.RSSBytes)
	}
}

// backgroundProcesses lists common Linux desktop/session daemons and helpers
// that are excluded by default so the process list stays focused on user apps.
var backgroundProcesses = map[string]bool{
	"systemd":                             true,
	"(sd-pam)":                            true,
	"dbus-daemon":                         true,
	"dbus-broker":                         true,
	"dbus-broker-launch":                  true,
	"dbus-launch":                         true,
	"pipewire":                            true,
	"pipewire-pulse":                      true,
	"pipewire-media-session":              true,
	"wireplumber":                         true,
	"pulseaudio":                          true,
	"at-spi-bus-launcher":                 true,
	"at-spi2-registryd":                   true,
	"dconf-service":                       true,
	"ssh-agent":                           true,
	"gpg-agent":                           true,
	"keyboxd":                             true,
	"dirmngr":                             true,
	"kwin_wayland":                        true,
	"kwin_x11":                            true,
	"kwin_wayland_wrapper":                true,
	"plasmashell":                         true,
	"kded5":                               true,
	"kded6":                               true,
	"ksmserver":                           true,
	"kglobalacceld":                       true,
	"kactivitymanagerd":                   true,
	"kscreen_backend_launcher":            true,
	"kwalletd5":                           true,
	"kwalletd6":                           true,
	"kiod5":                               true,
	"kiod6":                               true,
	"klauncher":                           true,
	"ksecretd":                            true,
	"baloo_file":                          true,
	"baloorunner":                         true,
	"xembedsniproxy":                      true,
	"gmenudbusmenuproxy":                  true,
	"org_kde_powerdevil":                  true,
	"polkit-kde-authentication-agent-1":   true,
	"polkit-gnome-authentication-agent-1": true,
	"gnome-shell":                         true,
	"gnome-session-binary":                true,
	"gnome-session-ctl":                   true,
	"gnome-keyring-daemon":                true,
	"mutter":                              true,
	"gsd-color":                           true,
	"gsd-datetime":                        true,
	"gsd-housekeeping":                    true,
	"gsd-keyboard":                        true,
	"gsd-media-keys":                      true,
	"gsd-power":                           true,
	"gsd-print-notifications":             true,
	"gsd-rfkill":                          true,
	"gsd-screensaver-proxy":               true,
	"gsd-sharing":                         true,
	"gsd-smartcard":                       true,
	"gsd-sound":                           true,
	"gsd-usb-protection":                  true,
	"gsd-wacom":                           true,
	"gsd-xsettings":                       true,
	"Xorg":                                true,
	"Xwayland":                            true,
	"ibus-daemon":                         true,
	"ibus-dconf":                          true,
	"ibus-extension-gtk3":                 true,
	"ibus-portal":                         true,
	"ibus-x11":                            true,
	"fcitx":                               true,
	"fcitx5":                              true,
	"obexd":                               true,
	"mpris-proxy":                         true,
	"gamemoded":                           true,
	"wineserver":                          true,
	"services.exe":                        true,
	"winedevice.exe":                      true,
	"plugplay.exe":                        true,
	"svchost.exe":                         true,
	"rpcss.exe":                           true,
	"explorer.exe":                        true,
	"tabtip.exe":                          true,
	"conhost.exe":                         true,
	"start.exe":                           true,
	"steam.exe":                           true,
	"gameoverlayui.exe":                   true,
	"crashhandler.exe":                    true,
	"crashreportclient.exe":               true,
	"unitycrashhandler64.exe":             true,
	"unitycrashhandler32.exe":             true,
	"steamwebhelper":                      true,
	"steam-runtime-launcher-service":      true,
	"steam-runtime-l":                     true,
	"steam-launch-wrapper":                true,
	"steam-launch-wr":                     true,
	"pressure-vessel-adverb":              true,
	"pressure-vessel":                     true,
	"pv-adverb":                           true,
	"fossilize_replay":                    true,
	"reaper":                              true,
	"srt-bwrap":                           true,
	"proton":                              true,
}

var backgroundPrefixes = []string{
	"xdg-desktop-portal",
	"xdg-document-portal",
	"xdg-permission-store",
	"gvfs",
	"evolution-",
	"goa-",
	"tracker-",
	"akonadi",
	"kdeconnect",
	"kio_",
	"kioworker",
	"gsd-",
	"ibus-",
	"qtwebengineprocess",
	"crashpad_handler",
}

// targetUID returns the UID whose apps should be listed. If the trainer was
// started via sudo, SUDO_UID is preferred so desktop/game apps are still shown.
func targetUID() int {
	return targetUIDFrom(os.Getuid(), os.Getenv("SUDO_UID"))
}

func targetUIDFrom(uid int, sudoUID string) int {
	if uid == 0 && sudoUID != "" {
		if parsed, err := strconv.Atoi(sudoUID); err == nil && parsed > 0 {
			return parsed
		}
	}
	return uid
}

// ListProcesses enumerates Linux processes owned by the active user.
// When showAllUser is false, common background desktop daemons and helpers are hidden.
func ListProcesses(showAllUser bool) ([]Process, error) {
	return listProcessesFrom("/proc", os.Getpid(), targetUID(), showAllUser)
}

func listProcessesFrom(procRoot string, selfPID, wantUID int, showAllUser bool) ([]Process, error) {
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", procRoot, err)
	}

	var procs []Process

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 || pid == selfPID {
			continue
		}

		proc, ok := inspectProcessIn(procRoot, pid, wantUID)
		if !ok {
			continue
		}
		if !showAllUser && isBackgroundHelper(proc) {
			continue
		}
		procs = append(procs, proc)
	}

	sort.Slice(procs, func(i, j int) bool {
		// Float Proton/Wine games to the top, then sort by RSS memory descending
		// so the active game is immediately visible.
		if procs[i].IsProton != procs[j].IsProton {
			return procs[i].IsProton
		}
		if procs[i].RSSBytes != procs[j].RSSBytes {
			return procs[i].RSSBytes > procs[j].RSSBytes
		}
		li := strings.ToLower(procs[i].DisplayName)
		lj := strings.ToLower(procs[j].DisplayName)
		if li != lj {
			return li < lj
		}
		return procs[i].PID < procs[j].PID
	})
	return procs, nil
}

func inspectProcessIn(procRoot string, pid, wantUID int) (Process, bool) {
	base := filepath.Join(procRoot, strconv.Itoa(pid))
	statusFile, err := os.Open(filepath.Join(base, "status"))
	if err != nil {
		return Process{}, false
	}
	defer statusFile.Close()

	var (
		uid       = -1
		hasVMSize bool
		rssKB     uint64
		comm      string
	)
	sc := bufio.NewScanner(statusFile)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "Name:"):
			comm = strings.TrimSpace(strings.TrimPrefix(line, "Name:"))
		case strings.HasPrefix(line, "Uid:"):
			fields := strings.Fields(strings.TrimPrefix(line, "Uid:"))
			if len(fields) > 0 {
				if v, err := strconv.Atoi(fields[0]); err == nil {
					uid = v
				}
			}
		case strings.HasPrefix(line, "VmSize:"):
			hasVMSize = true
		case strings.HasPrefix(line, "VmRSS:"):
			fields := strings.Fields(strings.TrimPrefix(line, "VmRSS:"))
			if len(fields) > 0 {
				if v, err := strconv.ParseUint(fields[0], 10, 64); err == nil {
					rssKB = v
				}
			}
		}
	}

	// Skip kernel threads or unreadable processes.
	if !hasVMSize || uid < 0 {
		return Process{}, false
	}
	if wantUID > 0 {
		if uid != wantUID {
			return Process{}, false
		}
	} else {
		// Running directly as root without SUDO_UID: prefer regular user UIDs >= 1000.
		if uid < 1000 && uid != 0 {
			return Process{}, false
		}
	}

	rawCmd, err := os.ReadFile(filepath.Join(base, "cmdline"))
	if err != nil || len(rawCmd) == 0 {
		return Process{}, false
	}
	parts := bytes.Split(bytes.TrimRight(rawCmd, "\x00"), []byte{0})
	args := make([]string, 0, len(parts))
	for _, p := range parts {
		if len(p) > 0 {
			args = append(args, string(p))
		}
	}
	cmdline := strings.Join(args, " ")
	exe, _ := os.Readlink(filepath.Join(base, "exe"))
	exe = strings.TrimSuffix(exe, " (deleted)")

	display, isProton := friendlyProcessName(comm, args, exe)
	return Process{
		PID:         pid,
		Name:        comm,
		DisplayName: display,
		Cmdline:     cmdline,
		Exe:         exe,
		UID:         uid,
		RSSBytes:    rssKB * 1024,
		IsProton:    isProton,
	}, true
}

func friendlyProcessName(comm string, args []string, exe string) (string, bool) {
	// For Wine/Proton games, cmdline typically contains the Windows .exe path.
	for _, arg := range args {
		lower := strings.ToLower(arg)
		if strings.HasSuffix(lower, ".exe") {
			// Handle both Windows backslashes and POSIX slashes.
			cleaned := strings.ReplaceAll(arg, "\\", "/")
			base := filepath.Base(cleaned)
			if base != "" && base != "." && base != "/" {
				return base, true
			}
		}
	}
	lowerExe := strings.ToLower(exe)
	isWine := strings.Contains(lowerExe, "wine") || strings.Contains(lowerExe, "proton")
	if exe != "" {
		base := filepath.Base(exe)
		if base != "" && len(base) > len(comm) && strings.HasPrefix(base, comm) {
			return base, isWine
		}
	}
	if comm != "" {
		return comm, isWine
	}
	if len(args) > 0 {
		return filepath.Base(args[0]), isWine
	}
	return "unknown", isWine
}

func isBackgroundHelper(p Process) bool {
	lowerName := strings.ToLower(p.Name)
	lowerDisplay := strings.ToLower(p.DisplayName)
	exeBase := ""
	lowerExeBase := ""
	if p.Exe != "" {
		exeBase = filepath.Base(p.Exe)
		lowerExeBase = strings.ToLower(exeBase)
	}
	if backgroundProcesses[p.Name] || backgroundProcesses[p.DisplayName] ||
		backgroundProcesses[lowerName] || backgroundProcesses[lowerDisplay] ||
		(exeBase != "" && (backgroundProcesses[exeBase] || backgroundProcesses[lowerExeBase])) {
		return true
	}
	for _, pfx := range backgroundPrefixes {
		if strings.HasPrefix(lowerName, pfx) || strings.HasPrefix(lowerDisplay, pfx) ||
			(lowerExeBase != "" && strings.HasPrefix(lowerExeBase, pfx)) {
			return true
		}
	}
	// Skip processes running from /usr/lib or /usr/libexec (system/desktop helpers),
	// unless they are Wine/Proton executables (.exe).
	if !p.IsProton {
		if strings.HasPrefix(p.Exe, "/usr/lib/") || strings.HasPrefix(p.Exe, "/usr/libexec/") {
			return true
		}
	}
	return false
}
