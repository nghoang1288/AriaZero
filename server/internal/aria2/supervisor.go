package aria2

import (
	"bufio"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nghoang1288/AriaZero/server/internal/config"
)

//go:embed aria2.conf.default
var defaultAria2Conf []byte

// SupervisorConfig configures a supervised child process with restart backoff and readiness probing.
type SupervisorConfig struct {
	Name           string
	Command        string
	Args           []string
	Env            []string
	Logger         *slog.Logger
	ProbeInterval  time.Duration
	ReadyTimeout   time.Duration
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
	StableDuration time.Duration
	StopTimeout    time.Duration
	ReadyCheck     func(ctx context.Context) error
	BeforeStop     func(ctx context.Context) error
	OnRestart      func(attempt int, backoff time.Duration)
}

// ProcessSupervisor manages a single child process lifecycle, stdout/stderr logging, and exponential backoff restarts.
type ProcessSupervisor struct {
	cfg      SupervisorConfig
	logger   *slog.Logger
	up       atomic.Bool
	stopping atomic.Bool

	mu         sync.Mutex
	cmd        *exec.Cmd
	childDone  chan struct{}
	loopCancel context.CancelFunc
	loopDone   chan struct{}
	started    bool
}

// NewProcessSupervisor creates a ProcessSupervisor with safe defaults.
func NewProcessSupervisor(cfg SupervisorConfig) *ProcessSupervisor {
	if cfg.ProbeInterval <= 0 {
		cfg.ProbeInterval = 200 * time.Millisecond
	}
	if cfg.ReadyTimeout <= 0 {
		cfg.ReadyTimeout = 15 * time.Second
	}
	if cfg.InitialBackoff <= 0 {
		cfg.InitialBackoff = 1 * time.Second
	}
	if cfg.MaxBackoff <= 0 {
		cfg.MaxBackoff = 30 * time.Second
	}
	if cfg.StableDuration <= 0 {
		cfg.StableDuration = 60 * time.Second
	}
	if cfg.StopTimeout <= 0 {
		cfg.StopTimeout = 10 * time.Second
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &ProcessSupervisor{
		cfg:    cfg,
		logger: logger.With("component", cfg.Name),
	}
}

// IsUp reports whether the supervised process is currently passing readiness checks.
func (s *ProcessSupervisor) IsUp() bool {
	return s.up.Load()
}

// Start launches the supervision loop in the background.
func (s *ProcessSupervisor) Start(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started {
		return errors.New("supervisor already started")
	}
	loopCtx, cancel := context.WithCancel(ctx)
	s.loopCancel = cancel
	s.loopDone = make(chan struct{})
	s.started = true

	go s.runLoop(loopCtx)
	return nil
}

// WaitReady blocks until the process becomes ready or ctx/timeout expires.
func (s *ProcessSupervisor) WaitReady(ctx context.Context) error {
	if s.IsUp() {
		return nil
	}
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		if s.IsUp() {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// Stop gracefully shuts down the supervised process and waits for the loop to exit.
func (s *ProcessSupervisor) Stop(ctx context.Context) error {
	s.stopping.Store(true)

	if s.cfg.BeforeStop != nil && s.IsUp() {
		hookCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		if err := s.cfg.BeforeStop(hookCtx); err != nil {
			s.logger.Warn("pre-stop hook failed", "error", err)
		}
		cancel()
	}

	s.mu.Lock()
	cancel := s.loopCancel
	cmd := s.cmd
	childDone := s.childDone
	loopDone := s.loopDone
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}

	if cmd != nil && cmd.Process != nil && childDone != nil {
		if err := terminateProcess(cmd.Process); err != nil && !errors.Is(err, os.ErrProcessDone) {
			s.logger.Warn("failed to send terminate signal", "error", err)
		}
		timer := time.NewTimer(s.cfg.StopTimeout)
		select {
		case <-childDone:
			timer.Stop()
		case <-timer.C:
			s.logger.Warn("process did not exit in time; sending SIGKILL")
			if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
				s.logger.Warn("failed to kill process", "error", err)
			}
			<-childDone
		case <-ctx.Done():
			timer.Stop()
			_ = cmd.Process.Kill()
			<-childDone
		}
	}

	if loopDone != nil {
		select {
		case <-loopDone:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	s.up.Store(false)
	return nil
}

func (s *ProcessSupervisor) runLoop(ctx context.Context) {
	defer close(s.loopDone)

	backoff := s.cfg.InitialBackoff
	attempt := 0

	for {
		if ctx.Err() != nil || s.stopping.Load() {
			return
		}

		startedAt := time.Now()
		exitErr := s.runOnce(ctx)
		uptime := time.Since(startedAt)
		s.up.Store(false)

		if ctx.Err() != nil || s.stopping.Load() {
			return
		}

		if uptime >= s.cfg.StableDuration {
			backoff = s.cfg.InitialBackoff
			attempt = 0
		} else {
			attempt++
		}

		s.logger.Error("child process exited unexpectedly", "error", exitErr, "uptime", uptime.Round(time.Millisecond), "backoff", backoff)
		if s.cfg.OnRestart != nil {
			s.cfg.OnRestart(attempt, backoff)
		}

		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}

		backoff *= 2
		if backoff > s.cfg.MaxBackoff {
			backoff = s.cfg.MaxBackoff
		}
	}
}

func (s *ProcessSupervisor) runOnce(ctx context.Context) error {
	cmd := exec.Command(s.cfg.Command, s.cfg.Args...)
	if len(s.cfg.Env) > 0 {
		cmd.Env = s.cfg.Env
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", s.cfg.Command, err)
	}

	childDone := make(chan struct{})
	s.mu.Lock()
	s.cmd = cmd
	s.childDone = childDone
	s.mu.Unlock()

	var ioWG sync.WaitGroup
	ioWG.Add(2)
	go s.streamLogs(&ioWG, stdout, slog.LevelInfo)
	go s.streamLogs(&ioWG, stderr, slog.LevelWarn)

	probeCtx, cancelProbe := context.WithCancel(ctx)
	probeDone := make(chan struct{})
	go func() {
		defer close(probeDone)
		s.probeReadiness(probeCtx)
	}()

	ioWG.Wait()
	waitErr := cmd.Wait()
	cancelProbe()
	<-probeDone
	close(childDone)

	s.mu.Lock()
	if s.cmd == cmd {
		s.cmd = nil
		s.childDone = nil
	}
	s.mu.Unlock()

	return waitErr
}

func (s *ProcessSupervisor) probeReadiness(ctx context.Context) {
	if s.cfg.ReadyCheck == nil {
		s.up.Store(true)
		return
	}

	deadline := time.NewTimer(s.cfg.ReadyTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(s.cfg.ProbeInterval)
	defer ticker.Stop()

	for {
		checkCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := s.cfg.ReadyCheck(checkCtx)
		cancel()
		if err == nil {
			if !s.up.Swap(true) {
				s.logger.Info("service is ready")
			}
			return
		}

		select {
		case <-ctx.Done():
			return
		case <-deadline.C:
			s.logger.Warn("readiness check timed out", "timeout", s.cfg.ReadyTimeout, "last_error", err)
			return
		case <-ticker.C:
		}
	}
}

func (s *ProcessSupervisor) streamLogs(wg *sync.WaitGroup, r io.Reader, level slog.Level) {
	defer wg.Done()
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 16*1024), 512*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		s.logger.Log(context.Background(), level, line)
	}
}

// Aria2Manager prepares aria2 config/session files and supervises the aria2c process.
type Aria2Manager struct {
	cfg        *config.Config
	secret     string
	rpcClient  *RPCClient
	supervisor *ProcessSupervisor
	logger     *slog.Logger
}

// NewAria2Manager prepares aria2 config/session files and initializes the aria2c supervisor.
func NewAria2Manager(cfg *config.Config, logger *slog.Logger) (*Aria2Manager, error) {
	if logger == nil {
		logger = slog.Default()
	}
	secret := cfg.Aria2RPCSecret
	if !cfg.Aria2RPCExpose {
		var err error
		secret, err = generateInternalSecret()
		if err != nil {
			return nil, fmt.Errorf("generate internal aria2 secret: %w", err)
		}
	}

	if err := ensureAria2Files(cfg.ConfigDir, cfg.DownloadDir, logger); err != nil {
		return nil, err
	}

	confPath := filepath.Join(cfg.ConfigDir, "aria2.conf")
	sessionPath := filepath.Join(cfg.ConfigDir, "aria2.session")

	// Note: --rpc-secret is passed on the aria2c CLI and may be visible via /proc inside the container;
	// this is accepted per PLAN-v1.md §8.2 because the container isolates aria2c and only ariazero-server handles external traffic.
	args := []string{
		"--conf-path=" + confPath,
		"--dir=" + cfg.DownloadDir,
		"--input-file=" + sessionPath,
		"--save-session=" + sessionPath,
		"--save-session-interval=60",
		"--force-save=false",
		"--enable-rpc=true",
		"--rpc-listen-port=" + strconv.Itoa(cfg.Aria2RPCPort),
		"--rpc-listen-all=" + strconv.FormatBool(cfg.Aria2RPCExpose),
		"--rpc-allow-origin-all=false",
		"--rpc-secret=" + secret,
		"--rpc-max-request-size=32M",
		"--listen-port=" + strconv.Itoa(cfg.Aria2BTPort),
		"--dht-listen-port=" + strconv.Itoa(cfg.Aria2BTPort),
	}

	rpcClient := NewRPCClient(cfg.Aria2RPCPort, secret)
	sup := NewProcessSupervisor(SupervisorConfig{
		Name:       "aria2",
		Command:    cfg.Aria2cPath,
		Args:       args,
		Logger:     logger,
		ReadyCheck: rpcClient.GetVersion,
		BeforeStop: rpcClient.SaveSession,
	})

	return &Aria2Manager{
		cfg:        cfg,
		secret:     secret,
		rpcClient:  rpcClient,
		supervisor: sup,
		logger:     logger.With("component", "aria2"),
	}, nil
}

// Secret returns the active internal (or exposed) RPC secret.
func (m *Aria2Manager) Secret() string {
	return m.secret
}

// IsUp reports whether aria2c is responding to JSON-RPC readiness checks.
func (m *Aria2Manager) IsUp() bool {
	return m.supervisor.IsUp()
}

// Start launches aria2c supervision.
func (m *Aria2Manager) Start(ctx context.Context) error {
	return m.supervisor.Start(ctx)
}

// WaitReady waits until aria2c passes getVersion or ctx expires.
func (m *Aria2Manager) WaitReady(ctx context.Context) error {
	return m.supervisor.WaitReady(ctx)
}

// Stop gracefully saves the aria2 session and terminates aria2c.
func (m *Aria2Manager) Stop(ctx context.Context) error {
	return m.supervisor.Stop(ctx)
}

// LegacyAPIManager supervises the internal Python disk_space_api.py process.
type LegacyAPIManager struct {
	cfg        *config.Config
	secret     string
	supervisor *ProcessSupervisor
	httpClient *http.Client
}

// NewLegacyAPIManager creates a supervisor for the internal Python legacy API.
func NewLegacyAPIManager(cfg *config.Config, internalSecret string, logger *slog.Logger) *LegacyAPIManager {
	httpClient := &http.Client{Timeout: 2 * time.Second}
	healthURL := fmt.Sprintf("http://127.0.0.1:%d/api/disk", cfg.LegacyAPIPort)

	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"ARIA2_RPC_SECRET=" + internalSecret,
		"ARIA2_RPC_PORT=" + strconv.Itoa(cfg.Aria2RPCPort),
		"LEGACY_API_PORT=" + strconv.Itoa(cfg.LegacyAPIPort),
		"ARIAZERO_CONFIG_DIR=" + cfg.ConfigDir,
		"ARIAZERO_DOWNLOAD_DIR=" + cfg.DownloadDir,
		"JACKETT_URL=" + cfg.JackettURL,
		"JACKETT_API_KEY=" + cfg.JackettAPIKey,
		"OMDB_API_KEY=" + cfg.OMDbAPIKey,
		"TZ=" + cfg.TZ,
	}

	mgr := &LegacyAPIManager{
		cfg:        cfg,
		secret:     internalSecret,
		httpClient: httpClient,
	}
	mgr.supervisor = NewProcessSupervisor(SupervisorConfig{
		Name:    "legacy-api",
		Command: cfg.LegacyAPIPython,
		Args:    []string{"-u", cfg.LegacyAPIScript},
		Env:     env,
		Logger:  logger,
		ReadyCheck: func(ctx context.Context) error {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, healthURL, nil)
			if err != nil {
				return err
			}
			if internalSecret != "" {
				req.Header.Set("Authorization", "Bearer "+internalSecret)
			}
			resp, err := httpClient.Do(req)
			if err != nil {
				return err
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return fmt.Errorf("legacy API returned HTTP %d", resp.StatusCode)
			}
			return nil
		},
	})
	return mgr
}

// Start launches the legacy Python API process.
func (m *LegacyAPIManager) Start(ctx context.Context) error {
	return m.supervisor.Start(ctx)
}

// IsUp reports whether the legacy Python API is ready.
func (m *LegacyAPIManager) IsUp() bool {
	return m.supervisor.IsUp()
}

// Stop terminates the legacy Python API process.
func (m *LegacyAPIManager) Stop(ctx context.Context) error {
	return m.supervisor.Stop(ctx)
}

func generateInternalSecret() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func ensureAria2Files(configDir, downloadDir string, logger *slog.Logger) error {
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		return fmt.Errorf("create config dir %s: %w", configDir, err)
	}
	if err := os.MkdirAll(downloadDir, 0o755); err != nil {
		return fmt.Errorf("create download dir %s: %w", downloadDir, err)
	}

	confPath := filepath.Join(configDir, "aria2.conf")
	if _, err := os.Stat(confPath); errors.Is(err, os.ErrNotExist) {
		if err := os.WriteFile(confPath, defaultAria2Conf, 0o644); err != nil {
			return fmt.Errorf("write default aria2.conf: %w", err)
		}
		logger.Info("wrote default aria2.conf template", "path", confPath)
	} else if err != nil {
		return fmt.Errorf("stat aria2.conf: %w", err)
	} else {
		logger.Info("using existing aria2.conf; CLI flags override rpc-secret and rpc-listen-all", "path", confPath)
	}

	sessionPath := filepath.Join(configDir, "aria2.session")
	f, err := os.OpenFile(sessionPath, os.O_CREATE|os.O_RDONLY, 0o644)
	if err != nil {
		return fmt.Errorf("touch aria2.session: %w", err)
	}
	_ = f.Close()
	return nil
}
