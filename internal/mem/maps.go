package mem

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Region describes one virtual memory mapping from /proc/<pid>/maps.
type Region struct {
	Start    uint64
	End      uint64
	Perms    string
	Offset   uint64
	Pathname string
	Module   string // Basename of file-backed mapping, or empty for anonymous/special
}

// Size returns the byte length of the mapping.
func (r Region) Size() uint64 {
	if r.End <= r.Start {
		return 0
	}
	return r.End - r.Start
}

// IsScannable reports whether a region is private readable+writable RAM
// suitable for value scanning.
func (r Region) IsScannable() bool {
	if r.End <= r.Start {
		return false
	}
	if len(r.Perms) < 4 {
		return false
	}
	// Require readable and writable private memory (rw-p or rwxp).
	if r.Perms[0] != 'r' || r.Perms[1] != 'w' || r.Perms[3] != 'p' {
		return false
	}
	p := r.Pathname
	if p == "[vvar]" || p == "[vdso]" || p == "[vsyscall]" {
		return false
	}
	if strings.HasPrefix(p, "/dev/") || strings.HasPrefix(p, "anon_inode:") {
		return false
	}
	return true
}

// Label returns a concise human-readable label for this memory region.
func (r Region) Label() string {
	if r.Module != "" {
		return r.Module
	}
	if r.Pathname != "" {
		return r.Pathname
	}
	return "[anon]"
}

// ReadMaps parses /proc/<pid>/maps.
func ReadMaps(pid int) ([]Region, error) {
	f, err := os.Open(fmt.Sprintf("/proc/%d/maps", pid))
	if err != nil {
		return nil, fmt.Errorf("open maps for pid %d: %w", pid, err)
	}
	defer f.Close()

	var regions []Region
	sc := bufio.NewScanner(f)
	// Allow very long paths in maps lines.
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		r, ok := parseMapsLine(sc.Text())
		if ok {
			regions = append(regions, r)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read maps for pid %d: %w", pid, err)
	}
	return regions, nil
}

func parseMapsLine(line string) (Region, bool) {
	fields := strings.Fields(line)
	if len(fields) < 5 {
		return Region{}, false
	}
	addrParts := strings.SplitN(fields[0], "-", 2)
	if len(addrParts) != 2 {
		return Region{}, false
	}
	start, err1 := strconv.ParseUint(addrParts[0], 16, 64)
	end, err2 := strconv.ParseUint(addrParts[1], 16, 64)
	if err1 != nil || err2 != nil {
		return Region{}, false
	}
	offset, _ := strconv.ParseUint(fields[2], 16, 64)

	var pathname string
	if len(fields) >= 6 {
		// Preserve spaces in file paths by finding the 6th column in the raw line.
		pathname = extractPathname(line)
	}
	var module string
	if pathname != "" && !strings.HasPrefix(pathname, "[") && !strings.HasPrefix(pathname, "anon_inode:") {
		cleanPath := strings.TrimSuffix(pathname, " (deleted)")
		module = filepath.Base(cleanPath)
	}

	return Region{
		Start:    start,
		End:      end,
		Perms:    fields[1],
		Offset:   offset,
		Pathname: pathname,
		Module:   module,
	}, true
}

func extractPathname(line string) string {
	inField := false
	fieldCount := 0
	for i := 0; i < len(line); i++ {
		isSpace := line[i] == ' ' || line[i] == '\t'
		if !isSpace && !inField {
			inField = true
			fieldCount++
			if fieldCount == 6 {
				return strings.TrimSpace(line[i:])
			}
		} else if isSpace {
			inField = false
		}
	}
	return ""
}

// ModuleBases computes the lowest mapped base address for every named module.
func ModuleBases(regions []Region) map[string]uint64 {
	bases := make(map[string]uint64)
	for _, r := range regions {
		if r.Module == "" {
			continue
		}
		if cur, ok := bases[r.Module]; !ok || r.Start < cur {
			bases[r.Module] = r.Start
		}
	}
	return bases
}

// DescribeAddress returns a friendly region label and optional module+offset for addr.
func DescribeAddress(regions []Region, bases map[string]uint64, addr uint64) (label, module string, offset uint64) {
	for _, r := range regions {
		if addr >= r.Start && addr < r.End {
			if r.Module != "" {
				if base, ok := bases[r.Module]; ok && addr >= base {
					off := addr - base
					return fmt.Sprintf("%s+0x%x", r.Module, off), r.Module, off
				}
			}
			return r.Label(), "", 0
		}
	}
	return "[unknown]", "", 0
}
