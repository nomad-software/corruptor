package atomicfile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriteAndFollowSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "sub", "real.json")
	if err := Write(target, []byte("v1"), 0o600); err != nil {
		t.Fatalf("Write initial: %v", err)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("perm = %o, want 600", info.Mode().Perm())
	}

	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if got := Resolve(link); got != target {
		t.Fatalf("Resolve(link) = %q, want %q", got, target)
	}
	if err := Write(link, []byte("v2"), 0o644); err != nil {
		t.Fatalf("Write via symlink: %v", err)
	}
	// Symlink must still be a symlink and target must have new data.
	fi, err := os.Lstat(link)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("link is no longer a symlink: fi=%v err=%v", fi, err)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "v2" {
		t.Fatalf("target content = %q, err=%v", got, err)
	}
}

func TestResolveDanglingAndRelativeSymlink(t *testing.T) {
	dir := t.TempDir()
	targetDir := filepath.Join(dir, "dotfiles")
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Relative dangling symlink whose target does not exist yet.
	link := filepath.Join(dir, "config.json")
	if err := os.Symlink(filepath.Join("dotfiles", "config.json"), link); err != nil {
		t.Fatal(err)
	}

	wantTarget := filepath.Join(targetDir, "config.json")
	if got := Resolve(link); got != wantTarget {
		t.Fatalf("Resolve(dangling) = %q, want %q", got, wantTarget)
	}
	if err := Write(link, []byte("hello"), 0o644); err != nil {
		t.Fatalf("Write dangling symlink: %v", err)
	}
	// Symlink must remain intact and target must be created.
	fi, err := os.Lstat(link)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("dangling symlink was replaced instead of followed")
	}
	got, err := os.ReadFile(wantTarget)
	if err != nil || string(got) != "hello" {
		t.Fatalf("dangling target content = %q, err=%v", got, err)
	}

	// Symlink cycle must terminate cleanly without hanging.
	a := filepath.Join(dir, "a")
	b := filepath.Join(dir, "b")
	_ = os.Symlink(b, a)
	_ = os.Symlink(a, b)
	_ = Resolve(a)
}

func TestResolveNonExistent(t *testing.T) {
	p := filepath.Join(t.TempDir(), "does-not-exist")
	if got := Resolve(p); got != p {
		t.Fatalf("Resolve(%q) = %q, want unchanged", p, got)
	}
}

func TestWriteErrorPaths(t *testing.T) {
	dir := t.TempDir()

	// MkdirAll fails when an ancestor path is a regular file.
	blocker := filepath.Join(dir, "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Write(filepath.Join(blocker, "child.json"), []byte("data"), 0o644); err == nil {
		t.Fatalf("expected error when parent is a file")
	}

	// CreateTemp fails in a read-only directory.
	if os.Geteuid() != 0 {
		roDir := filepath.Join(dir, "ro")
		if err := os.MkdirAll(roDir, 0o500); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(roDir, 0o700)
		if err := Write(filepath.Join(roDir, "out.json"), []byte("data"), 0o644); err == nil {
			t.Fatalf("expected error writing into read-only directory")
		}
	}

	// Rename fails when destination path is an existing directory, and temp file is cleaned up.
	destDir := filepath.Join(dir, "existing_dir")
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Write(destDir, []byte("data"), 0o644); err == nil {
		t.Fatalf("expected error renaming over directory")
	}
	matches, _ := filepath.Glob(filepath.Join(dir, ".atomic-*.tmp"))
	if len(matches) != 0 {
		t.Fatalf("expected temp files to be cleaned up, found %v", matches)
	}
}
