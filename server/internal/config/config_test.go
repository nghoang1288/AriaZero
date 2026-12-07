package config

import (
	"log/slog"
	"strings"
	"testing"
	"time"
)

func mapLookup(env map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	}
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := LoadFrom(mapLookup(map[string]string{}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Port != 8080 {
		t.Fatalf("expected Port=8080, got %d", cfg.Port)
	}
	if cfg.Username != "admin" {
		t.Fatalf("expected Username=admin, got %q", cfg.Username)
	}
	if cfg.SessionTTL != 720*time.Hour {
		t.Fatalf("expected SessionTTL=720h, got %v", cfg.SessionTTL)
	}
	if cfg.Aria2BTPort != 6881 {
		t.Fatalf("expected Aria2BTPort=6881, got %d", cfg.Aria2BTPort)
	}
	if cfg.LegacyAPIPort != 8081 {
		t.Fatalf("expected LegacyAPIPort=8081, got %d", cfg.LegacyAPIPort)
	}
	if cfg.CookieSecure != "auto" {
		t.Fatalf("expected CookieSecure=auto, got %q", cfg.CookieSecure)
	}
	if cfg.LogLevel != slog.LevelInfo {
		t.Fatalf("expected LogLevel=info, got %v", cfg.LogLevel)
	}
}

func TestLoadExposeRequiresSecret(t *testing.T) {
	_, err := LoadFrom(mapLookup(map[string]string{
		"ARIA2_RPC_EXPOSE": "true",
	}))
	if err == nil || !strings.Contains(err.Error(), "ARIA2_RPC_SECRET") {
		t.Fatalf("expected ARIA2_RPC_SECRET validation error, got %v", err)
	}

	cfg, err := LoadFrom(mapLookup(map[string]string{
		"ARIA2_RPC_EXPOSE": "true",
		"ARIA2_RPC_SECRET": "supersecret",
	}))
	if err != nil {
		t.Fatalf("unexpected error when secret provided: %v", err)
	}
	if !cfg.Aria2RPCExpose || cfg.Aria2RPCSecret != "supersecret" {
		t.Fatalf("unexpected expose config: %+v", cfg)
	}
}

func TestDeprecatedEnvMappingAndWarnings(t *testing.T) {
	cfg, err := LoadFrom(mapLookup(map[string]string{
		"BASIC_AUTH_USER":        "legacyuser",
		"BASIC_AUTH_PASSWORD":    "legacypassword",
		"SMB_USER":               "smbuser",
		"SMB_PASSWORD":           "smbpass",
		"ARIAZERO_AUTH_DISABLED": "true",
	}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Username != "legacyuser" || cfg.Password != "legacypassword" {
		t.Fatalf("expected deprecated basic auth mapping, got user=%q pass=%q", cfg.Username, cfg.Password)
	}
	if len(cfg.Warnings) != 5 {
		t.Fatalf("expected 5 warnings, got %d: %v", len(cfg.Warnings), cfg.Warnings)
	}

	// New variables take precedence over deprecated ones
	cfg2, err := LoadFrom(mapLookup(map[string]string{
		"ARIAZERO_USERNAME":   "newuser",
		"ARIAZERO_PASSWORD":   "newpass",
		"BASIC_AUTH_USER":     "legacyuser",
		"BASIC_AUTH_PASSWORD": "legacypassword",
	}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg2.Username != "newuser" || cfg2.Password != "newpass" {
		t.Fatalf("expected new vars to take precedence, got user=%q pass=%q", cfg2.Username, cfg2.Password)
	}
	if len(cfg2.Warnings) != 0 {
		t.Fatalf("expected no warnings when overridden, got %v", cfg2.Warnings)
	}
}

func TestInvalidConfigValues(t *testing.T) {
	cases := []map[string]string{
		{"ARIAZERO_PORT": "99999"},
		{"ARIAZERO_SESSION_TTL": "-5s"},
		{"ARIAZERO_COOKIE_SECURE": "sometimes"},
		{"ARIAZERO_TRUSTED_PROXIES": "not-a-cidr"},
		{"ARIAZERO_ALLOWED_ORIGINS": "ftp://example.com"},
		{"JACKETT_URL": "not-a-url"},
		{"ARIAZERO_LOG_LEVEL": "verbose"},
	}
	for _, tc := range cases {
		if _, err := LoadFrom(mapLookup(tc)); err == nil {
			t.Errorf("expected error for %v, got nil", tc)
		}
	}
}
