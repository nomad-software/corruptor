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

func TestResolveNonExistent(t *testing.T) {
	p := filepath.Join(t.TempDir(), "does-not-exist")
	if got := Resolve(p); got != p {
		t.Fatalf("Resolve(%q) = %q, want unchanged", p, got)
	}
}
