package aria2

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestSupervisorHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_SUPERVISOR_HELPER") != "1" {
		return
	}
	if os.Getenv("HELPER_MODE") == "sleep" {
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
	os.Exit(2)
}

func TestProcessSupervisorCrashBackoff(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	var mu sync.Mutex
	var backoffs []time.Duration

	sup := NewProcessSupervisor(SupervisorConfig{
		Name:           "fake-crasher",
		Command:        exe,
		Args:           []string{"-test.run=^TestSupervisorHelperProcess$"},
		Env:            append(os.Environ(), "GO_WANT_SUPERVISOR_HELPER=1", "HELPER_MODE=crash"),
		Logger:         slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
		InitialBackoff: 30 * time.Millisecond,
		MaxBackoff:     100 * time.Millisecond,
		StableDuration: 5 * time.Second,
		StopTimeout:    500 * time.Millisecond,
		OnRestart: func(_ int, backoff time.Duration) {
			mu.Lock()
			backoffs = append(backoffs, backoff)
			mu.Unlock()
		},
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := sup.Start(ctx); err != nil {
		t.Fatalf("start supervisor: %v", err)
	}

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(backoffs)
		mu.Unlock()
		if n >= 3 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer stopCancel()
	if err := sup.Stop(stopCtx); err != nil {
		t.Fatalf("stop supervisor: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(backoffs) < 3 {
		t.Fatalf("expected at least 3 restart backoffs, got %v", backoffs)
	}
	if backoffs[0] != 30*time.Millisecond || backoffs[1] != 60*time.Millisecond || backoffs[2] != 100*time.Millisecond {
		t.Fatalf("unexpected exponential backoff sequence (30ms -> 60ms -> 100ms cap): %v", backoffs)
	}
}

func TestEnsureAria2FilesPreservesExistingConfig(t *testing.T) {
	tmp := t.TempDir()
	confDir := filepath.Join(tmp, "config")
	dlDir := filepath.Join(tmp, "downloads")
	logger := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))

	if err := ensureAria2Files(confDir, dlDir, logger); err != nil {
		t.Fatalf("first ensureAria2Files: %v", err)
	}

	confPath := filepath.Join(confDir, "aria2.conf")
	data, err := os.ReadFile(confPath)
	if err != nil {
		t.Fatalf("read generated aria2.conf: %v", err)
	}
	if !bytes.Equal(data, defaultAria2Conf) {
		t.Fatalf("generated aria2.conf does not match embedded default")
	}
	if _, err := os.Stat(filepath.Join(confDir, "aria2.session")); err != nil {
		t.Fatalf("expected aria2.session to exist: %v", err)
	}

	// Verify docker/aria2.conf.default stays identical to embedded copy when full repo is mounted
	repoDefaultPath := filepath.Join("..", "..", "..", "docker", "aria2.conf.default")
	if repoDefault, err := os.ReadFile(repoDefaultPath); err == nil {
		if !bytes.Equal(bytes.ReplaceAll(repoDefault, []byte("\r\n"), []byte("\n")), bytes.ReplaceAll(defaultAria2Conf, []byte("\r\n"), []byte("\n"))) {
			t.Fatalf("docker/aria2.conf.default differs from server/internal/aria2/aria2.conf.default")
		}
	} else if !os.IsNotExist(err) {
		t.Fatalf("read docker/aria2.conf.default: %v", err)
	}

	custom := []byte("max-concurrent-downloads=2\n")
	if err := os.WriteFile(confPath, custom, 0o644); err != nil {
		t.Fatalf("write custom aria2.conf: %v", err)
	}
	if err := ensureAria2Files(confDir, dlDir, logger); err != nil {
		t.Fatalf("second ensureAria2Files: %v", err)
	}
	after, err := os.ReadFile(confPath)
	if err != nil {
		t.Fatalf("read aria2.conf after restart: %v", err)
	}
	if !bytes.Equal(after, custom) {
		t.Fatalf("existing user aria2.conf was modified: got %q, want %q", after, custom)
	}
}
