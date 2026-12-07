package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/nghoang1288/AriaZero/server/internal/api"
	"github.com/nghoang1288/AriaZero/server/internal/aria2"
	"github.com/nghoang1288/AriaZero/server/internal/auth"
	"github.com/nghoang1288/AriaZero/server/internal/config"
	"github.com/nghoang1288/AriaZero/server/internal/rpcproxy"
	"github.com/nghoang1288/AriaZero/server/internal/store"
	"github.com/nghoang1288/AriaZero/server/internal/web"
)

var version = "dev"

func main() {
	subcmd := "serve"
	if len(os.Args) > 1 {
		subcmd = os.Args[1]
	}

	switch subcmd {
	case "serve":
		if err := runServe(); err != nil {
			fmt.Fprintf(os.Stderr, "ariazero-server fatal error: %v\n", err)
			os.Exit(1)
		}
	case "healthcheck":
		if err := runHealthcheck(); err != nil {
			fmt.Fprintf(os.Stderr, "healthcheck failed: %v\n", err)
			os.Exit(1)
		}
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand %q (expected serve or healthcheck)\n", subcmd)
		os.Exit(2)
	}
}

func runHealthcheck() error {
	port := 8080
	if raw := os.Getenv("ARIAZERO_PORT"); raw != "" {
		if p, err := strconv.Atoi(raw); err == nil && p > 0 && p <= 65535 {
			port = p
		}
	}
	client := &http.Client{Timeout: 4 * time.Second}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/api/health", port))
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected HTTP status %d", resp.StatusCode)
	}
	return nil
}

func runServe() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: cfg.LogLevel,
	}))
	for _, w := range cfg.Warnings {
		logger.Warn(w)
	}

	st, err := store.Open(filepath.Join(cfg.ConfigDir, "ariazero", "ariazero.db"))
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer func() { _ = st.Close() }()

	authMgr, err := auth.NewManager(cfg, st, logger)
	if err != nil {
		return fmt.Errorf("init auth: %w", err)
	}

	aria2Mgr, err := aria2.NewAria2Manager(cfg, logger)
	if err != nil {
		return fmt.Errorf("init aria2 supervisor: %w", err)
	}

	rootCtx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stopSignals()

	if err := aria2Mgr.Start(rootCtx); err != nil {
		return fmt.Errorf("start aria2 supervisor: %w", err)
	}

	readyCtx, readyCancel := context.WithTimeout(rootCtx, 15*time.Second)
	if err := aria2Mgr.WaitReady(readyCtx); err != nil {
		logger.Warn("aria2 did not report ready within startup window; continuing supervision", "error", err)
	}
	readyCancel()

	legacyMgr := aria2.NewLegacyAPIManager(cfg, aria2Mgr.Secret(), logger)
	if err := legacyMgr.Start(rootCtx); err != nil {
		return fmt.Errorf("start legacy API supervisor: %w", err)
	}

	apiHandlers := api.NewHandlers(version, cfg.JackettURL, cfg.JackettPublicURL, aria2Mgr, legacyMgr)
	legacyGW, err := api.NewLegacyGateway(cfg, aria2Mgr.Secret(), logger)
	if err != nil {
		return fmt.Errorf("init legacy gateway: %w", err)
	}
	rpcHandler := rpcproxy.NewProxy(cfg.Aria2RPCPort, aria2Mgr.Secret(), cfg.DownloadDir, authMgr, logger)
	webHandler, err := web.NewHandler()
	if err != nil {
		return fmt.Errorf("init static web handler: %w", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", apiHandlers.HandleHealth)
	mux.HandleFunc("GET /api/auth/me", authMgr.HandleMe)
	mux.Handle("POST /api/auth/login", authMgr.RequireOriginMiddleware(http.HandlerFunc(authMgr.HandleLogin)))
	mux.Handle("POST /api/auth/logout", authMgr.RequireOriginMiddleware(authMgr.RequireAuthMiddleware(http.HandlerFunc(authMgr.HandleLogout))))
	mux.Handle("GET /api/config", authMgr.RequireAuthMiddleware(http.HandlerFunc(apiHandlers.HandleConfig)))

	protectedLegacy := authMgr.RequireOriginMiddleware(authMgr.RequireAuthMiddleware(legacyGW))
	mux.Handle("/api/", protectedLegacy)

	protectedRPC := authMgr.RequireOriginMiddleware(authMgr.RequireAuthMiddleware(rpcHandler))
	mux.Handle("/jsonrpc", protectedRPC)

	mux.Handle("/", webHandler)

	// Middleware order per §8.3: recover -> access log -> security headers -> router (origin/auth per route)
	rootHandler := auth.RecoverMiddleware(
		logger,
		auth.AccessLogMiddleware(
			logger,
			authMgr,
			auth.SecurityHeadersMiddleware(mux),
		),
	)

	srv := &http.Server{
		Addr:              net.JoinHostPort("", strconv.Itoa(cfg.Port)),
		Handler:           rootHandler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	serverErr := make(chan error, 1)
	go func() {
		logger.Info("ariazero-server listening", "addr", srv.Addr, "version", version)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
		close(serverErr)
	}()

	select {
	case err := <-serverErr:
		if err != nil {
			logger.Error("HTTP server error", "error", err)
		}
	case <-rootCtx.Done():
		logger.Info("shutdown signal received")
	}

	// Shutdown sequence per §8.2 & Bổ sung #1 C2: HTTP (5s) -> legacy-api (10s) -> aria2 saveSession + stop (10s)
	httpCtx, httpCancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := srv.Shutdown(httpCtx); err != nil {
		logger.Warn("HTTP shutdown timed out", "error", err)
	}
	httpCancel()

	legacyCtx, legacyCancel := context.WithTimeout(context.Background(), 12*time.Second)
	if err := legacyMgr.Stop(legacyCtx); err != nil {
		logger.Warn("legacy API stop error", "error", err)
	}
	legacyCancel()

	aria2Ctx, aria2Cancel := context.WithTimeout(context.Background(), 15*time.Second)
	if err := aria2Mgr.Stop(aria2Ctx); err != nil {
		logger.Warn("aria2 stop error", "error", err)
	}
	aria2Cancel()

	return nil
}
