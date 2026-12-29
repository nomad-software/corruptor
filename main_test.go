package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nomad-software/corruptor/internal/config"
	"github.com/nomad-software/corruptor/internal/desktop"
	"github.com/nomad-software/corruptor/internal/ui"

	"github.com/nomad-software/qute/qutetest"
)

func TestMain(m *testing.M) {
	if os.Getenv("CORRUPTOR_TEST_RUN_MAIN") == "1" {
		os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, defaultDeps()))
	}
	qutetest.TestMain(m)
}

func TestRunVersionAndHelpAndBadFlags(t *testing.T) {
	deps := defaultDeps()
	deps.startGUI = func(guiConfig, io.Writer, io.Writer) int {
		t.Fatal("startGUI should not be called")
		return 1
	}

	var stdout, stderr bytes.Buffer
	if code := run([]string{"--version"}, &stdout, &stderr, deps); code != 0 {
		t.Fatalf("--version exit = %d, want 0", code)
	}
	want := desktop.Name + " " + ui.AppVersion()
	if strings.TrimSpace(stdout.String()) != want {
		t.Fatalf("--version output = %q, want %q", stdout.String(), want)
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"--help"}, &stdout, &stderr, deps); code != 0 {
		t.Fatalf("--help exit = %d, want 0", code)
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"--no-such-flag"}, &stdout, &stderr, deps); code != 2 {
		t.Fatalf("bad flag exit = %d, want 2", code)
	}
}

func TestRunConfigPermissionAndDesktopInstall(t *testing.T) {
	dir := t.TempDir()

	// Permission denied on config file exits with code 1.
	if os.Geteuid() != 0 {
		noRead := filepath.Join(dir, "secret.json")
		if err := os.WriteFile(noRead, []byte(`{}`), 0o000); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(noRead, 0o600)

		var stdout, stderr bytes.Buffer
		deps := defaultDeps()
		deps.startGUI = func(guiConfig, io.Writer, io.Writer) int {
			t.Fatal("startGUI should not run on permission error")
			return 0
		}
		if code := run([]string{"--config", noRead}, &stdout, &stderr, deps); code != 1 {
			t.Fatalf("permission error exit = %d, want 1", code)
		}
		if !strings.Contains(stderr.String(), "corruptor:") {
			t.Fatalf("expected error on stderr, got %q", stderr.String())
		}
	}

	// Normal startup: desktop install failure logs warning but continues to GUI.
	t.Setenv("CORRUPTOR_NO_DESKTOP_ENTRY", "")
	cfgPath := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(cfgPath, []byte("{bad"), 0o644); err != nil {
		t.Fatal(err)
	}
	var gotGUI guiConfig
	installCalled := false
	var stdout, stderr bytes.Buffer
	deps := runDeps{
		defaultConfigPath: func() string { return cfgPath },
		installDesktop: func(icon []byte) error {
			installCalled = true
			if len(icon) == 0 {
				t.Errorf("expected non-empty icon")
			}
			return errors.New("disk full")
		},
		startGUI: func(g guiConfig, _, _ io.Writer) int {
			gotGUI = g
			return 42
		},
	}
	if code := run(nil, &stdout, &stderr, deps); code != 42 {
		t.Fatalf("run exit = %d, want 42", code)
	}
	if !installCalled {
		t.Fatalf("expected desktop install to be called")
	}
	if !strings.Contains(stderr.String(), "desktop entry could not be written") {
		t.Fatalf("expected desktop warning on stderr, got %q", stderr.String())
	}
	if gotGUI.cfgErr == nil || gotGUI.cfgPath != cfgPath {
		t.Fatalf("unexpected guiConfig: %+v", gotGUI)
	}

	// Screenshot flag skips desktop install and sets QT_QPA_PLATFORM=offscreen when unset.
	t.Setenv("QT_QPA_PLATFORM", "")
	installCalled = false
	stdout.Reset()
	stderr.Reset()
	shotPath := filepath.Join(dir, "out.png")
	if code := run([]string{"--config", filepath.Join(dir, "new.json"), "--screenshot", shotPath, "--tree"}, &stdout, &stderr, deps); code != 42 {
		t.Fatalf("screenshot run exit = %d, want 42", code)
	}
	if installCalled {
		t.Fatalf("desktop install should be skipped with --screenshot")
	}
	if os.Getenv("QT_QPA_PLATFORM") != "offscreen" {
		t.Fatalf("QT_QPA_PLATFORM = %q, want offscreen", os.Getenv("QT_QPA_PLATFORM"))
	}
	if gotGUI.screenshot != shotPath || !gotGUI.tree {
		t.Fatalf("unexpected screenshot guiConfig: %+v", gotGUI)
	}
}

func TestStartWindowScreenshotSuccessAndError(t *testing.T) {
	dir := t.TempDir()
	shotPath := filepath.Join(dir, "main_shot.png")
	cfgPath := filepath.Join(dir, "config.json")

	qutetest.Run(t, func() {
		// Success path with --tree.
		var stdout, stderr bytes.Buffer
		quitCode := -1
		w := startWindow(guiConfig{
			cfg:        config.Default(),
			cfgPath:    cfgPath,
			screenshot: shotPath,
			tree:       true,
		}, &stdout, &stderr, func(code int) {
			quitCode = code
		})
		defer w.Delete()

		if !qutetest.WaitFor(func() bool { return quitCode >= 0 }, 5*time.Second) {
			t.Fatalf("startWindow screenshot callback did not run")
		}
		if quitCode != 0 {
			t.Fatalf("quitCode = %d, stderr=%q", quitCode, stderr.String())
		}
		info, err := os.Stat(shotPath)
		if err != nil || info.Size() == 0 {
			t.Fatalf("expected non-empty screenshot at %s: info=%v err=%v", shotPath, info, err)
		}
		if !strings.Contains(stdout.String(), "corruptorWindow") {
			t.Fatalf("expected widget tree JSON on stdout, got %q", stdout.String())
		}

		// Failure path when screenshot destination cannot be written.
		stdout.Reset()
		stderr.Reset()
		quitCode = -1
		w2 := startWindow(guiConfig{
			cfg:        config.Default(),
			cfgPath:    cfgPath,
			screenshot: filepath.Join(dir, "nonexistent", "out.png"),
		}, &stdout, &stderr, func(code int) {
			quitCode = code
		})
		defer w2.Delete()

		if !qutetest.WaitFor(func() bool { return quitCode >= 0 }, 5*time.Second) {
			t.Fatalf("startWindow error callback did not run")
		}
		if quitCode != 1 || !strings.Contains(stderr.String(), "corruptor:") {
			t.Fatalf("expected quitCode=1 and error on stderr, got code=%d stderr=%q", quitCode, stderr.String())
		}
	})
}

func TestRunQtAppSubprocess(t *testing.T) {
	dir := t.TempDir()
	shotPath := filepath.Join(dir, "sub.png")
	cmd := exec.Command(os.Args[0], "--config", filepath.Join(dir, "config.json"), "--screenshot", shotPath)
	cmd.Env = append(os.Environ(), "CORRUPTOR_TEST_RUN_MAIN=1", "CORRUPTOR_NO_DESKTOP_ENTRY=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("subprocess run failed: %v\n%s", err, out)
	}
	if info, err := os.Stat(shotPath); err != nil || info.Size() == 0 {
		t.Fatalf("expected subprocess screenshot at %s: info=%v err=%v", shotPath, info, err)
	}
}
