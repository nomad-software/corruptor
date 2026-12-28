// Package atomicfile writes files atomically through a temporary file in the
// same directory, following symbolic links so symlinks are not replaced.
package atomicfile

import (
	"os"
	"path/filepath"
)

// Resolve follows any symbolic links on path so an atomic rename updates the
// symlink's target rather than replacing the link itself. If path does not
// exist or cannot be resolved, path is returned unchanged.
func Resolve(path string) string {
	if target, err := filepath.EvalSymlinks(path); err == nil {
		return target
	}
	return path
}

// Write creates parent directories as needed and writes data to path
// atomically with file mode perm.
func Write(path string, data []byte, perm os.FileMode) error {
	path = Resolve(path)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".atomic-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func(err error) error {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return cleanup(err)
	}
	if err := tmp.Chmod(perm); err != nil {
		return cleanup(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
