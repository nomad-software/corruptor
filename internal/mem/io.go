package mem

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"sync"
	"syscall"
)

// ProcessMem provides thread-safe pread/pwrite access to /proc/<pid>/mem.
type ProcessMem struct {
	mu   sync.RWMutex
	pid  int
	file *os.File
}

// OpenProcessMem opens /proc/<pid>/mem for reading and writing.
// If access is denied, it reports a clear actionable permission error.
func OpenProcessMem(pid int) (*ProcessMem, error) {
	path := fmt.Sprintf("/proc/%d/mem", pid)
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		if errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) {
			return nil, fmt.Errorf(
				"permission denied accessing PID %d memory (grant CAP_SYS_PTRACE with: sudo setcap cap_sys_ptrace+ep <binary>, or run with sudo)",
				pid,
			)
		}
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return &ProcessMem{pid: pid, file: f}, nil
}

// Close closes the underlying /proc/<pid>/mem file handle safely.
func (pm *ProcessMem) Close() error {
	if pm == nil {
		return nil
	}
	pm.mu.Lock()
	defer pm.mu.Unlock()
	if pm.file == nil {
		return nil
	}
	err := pm.file.Close()
	pm.file = nil
	return err
}

// ReadAt reads len(buf) bytes from virtual address addr.
func (pm *ProcessMem) ReadAt(addr uint64, buf []byte) (int, error) {
	if pm == nil {
		return 0, errors.New("not attached to a process")
	}
	if addr > math.MaxInt64 {
		return 0, fmt.Errorf("address 0x%x out of range", addr)
	}
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	if pm.file == nil {
		return 0, errors.New("not attached to a process")
	}
	n, err := pm.file.ReadAt(buf, int64(addr))
	if errors.Is(err, io.EOF) && n > 0 {
		return n, nil
	}
	return n, err
}

// WriteAt writes data to virtual address addr.
func (pm *ProcessMem) WriteAt(addr uint64, data []byte) error {
	if pm == nil {
		return errors.New("not attached to a process")
	}
	if addr > math.MaxInt64 {
		return fmt.Errorf("address 0x%x out of range", addr)
	}
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	if pm.file == nil {
		return errors.New("not attached to a process")
	}
	n, err := pm.file.WriteAt(data, int64(addr))
	if err != nil {
		return fmt.Errorf("write 0x%x: %w", addr, err)
	}
	if n != len(data) {
		return fmt.Errorf("short write at 0x%x: wrote %d/%d bytes", addr, n, len(data))
	}
	return nil
}
