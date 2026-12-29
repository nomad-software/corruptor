# <img src="internal/appicon/appicon.png" alt="" width="40" height="40"> Corruptor

A Linux memory scanner and trainer written in Go with [qute](https://github.com/nomad-software/qute) (Qt 6), designed for single-player games — including Steam games running under Proton/Wine.

![Corruptor](docs/screenshot.png)

## Features

- **User-focused process list**: Hides kernel threads, desktop daemons, and Steam/Wine helper processes by default (toggleable with *Show all user processes*). Automatically detects Proton/Wine `.exe` games and floats them to the top sorted by RAM usage.
- **Primitive scanning + Auto mode**: Supports `Auto` (scans 16/32/64-bit integers and 32/64-bit floats in one pass using SIMD `bytes.Index` and zero-page skipping) as well as explicit `Int8`, `UInt8`, `Int16`, `UInt16`, `Int32`, `UInt32`, `Int64`, `UInt64`, `Float32`, and `Float64`. Supports decimal, negative, floating-point, and hex (`0x...`) values.
- **Iterative value hunting**: Run a *First Scan*, change the value in-game, then narrow down with *Next Scan* (`Exact Value`, `Increased`, `Decreased`, `Changed`, `Unchanged`). Includes *Scan History* and *Undo* in case of a mistyped scan.
- **Live RAM updates & value freezing**: Watch live values update in real time, write new values directly to RAM, bookmark addresses into *Saved Addresses*, and check *Freeze* to continuously lock a value.
- **Persistent per-game tables**: Saved addresses are stored atomically per application in `~/.config/corruptor/tables/` (or `$XDG_CONFIG_HOME/corruptor/tables/`) and record `module+offset` when inside a loaded binary/library for ASLR-resilient reloads.
- **Settings & customizable shortcuts**: Every menu action has a keyboard shortcut customizable in **File → Settings…** (`Ctrl+,`). Settings, shortcuts, and window/dialog geometry are stored in `~/.config/corruptor/config.json`.

## Build & Run

Requires Go, Qt 6 development libraries (used via [qute](https://github.com/nomad-software/qute)), and `rsvg-convert` if regenerating the PNG icon.

```sh
make build                           # stripped binary (-ldflags "-s -w")
./corruptor --config FILE            # optional custom settings file
./corruptor --version                # print the version and exit
./corruptor --screenshot FILE        # render the window headlessly to PNG and exit (optional --tree)
make icons                           # regenerate internal/appicon/appicon.png from packaging/corruptor.svg
```

On start, Corruptor writes a desktop entry (`~/.local/share/applications/corruptor.desktop`) and icon (`~/.local/share/icons/hicolor/256x256/apps/corruptor.png`) pointing to the running binary so it appears in desktop launchers and docks. Set `CORRUPTOR_NO_DESKTOP_ENTRY=1` to skip this. A static entry for packagers is in `packaging/corruptor.desktop`.

### Linux Memory Permissions (Required for Steam/Proton Games)

Linux restricts cross-process memory reads/writes via Yama (`kernel.yama.ptrace_scope`). Grant `CAP_SYS_PTRACE` to the binary so Corruptor can attach to Steam/Proton games without running the GUI as `root`:

```sh
make setcap
./corruptor
```

(Re-run `make setcap` after rebuilding the binary.)

## Settings & Default Shortcuts

Settings are saved in `~/.config/corruptor/config.json` (or `$XDG_CONFIG_HOME/corruptor/config.json`).

| Action | Default Shortcut | Action | Default Shortcut |
| --- | --- | --- | --- |
| Refresh Processes | `F5` | Undo Last Scan | `Ctrl+Shift+Z` |
| Attach Selected Process | `Ctrl+Return` | Reset Scan | `Ctrl+R` |
| Save Address Table | `Ctrl+S` | Focus Value Input | `Ctrl+L` |
| Reload Address Table | `Ctrl+Shift+R` | Write New Value to RAM | `Ctrl+W` |
| Settings | `Ctrl+,` | Bookmark Selected Address | `Ctrl+D` |
| Quit | `Ctrl+Q` | Add Manual Address | `Ctrl+M` |
| First Scan | `Ctrl+F` | Rename Saved Address | `F2` |
| Next Scan | `F3` | Remove Saved Address | `Ctrl+Delete` |
| About | `Ctrl+I` | | |

## Testing & Verification

```sh
make test         # all tests with the race detector (-race)
make check        # go vet, gofmt, and qute vet
make cover        # statement coverage report per function
make screenshot   # regenerate docs/screenshot.png headlessly
```
