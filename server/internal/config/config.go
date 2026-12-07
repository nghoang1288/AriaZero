package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
)

// Config holds the runtime configuration for ariazero-server.
type Config struct {
	Port           int
	Username       string
	Password       string
	AuthDisabled   bool
	SessionTTL     time.Duration
	CookieSecure   string
	TrustedProxies []netip.Prefix
	AllowedOrigins []string
	ConfigDir      string
	DownloadDir    string
	LogLevel       slog.Level

	Aria2cPath     string
	Aria2RPCPort   int
	Aria2BTPort    int
	Aria2RPCExpose bool
	Aria2RPCSecret string

	LegacyAPIPort   int
	LegacyAPIPython string
	LegacyAPIScript string

	JackettURL       string
	JackettAPIKey    string
	JackettPublicURL string
	OMDbAPIKey       string
	TZ               string

	Warnings []string
}

// Load reads configuration from the process environment and validates it.
func Load() (*Config, error) {
	return LoadFrom(os.LookupEnv)
}

// LoadFrom reads configuration from a custom lookup function and validates it.
func LoadFrom(lookup func(string) (string, bool)) (*Config, error) {
	cfg := &Config{
		Port:            8080,
		Username:        "admin",
		SessionTTL:      720 * time.Hour,
		CookieSecure:    "auto",
		ConfigDir:       "/config",
		DownloadDir:     "/downloads",
		LogLevel:        slog.LevelInfo,
		Aria2cPath:      "/usr/local/bin/aria2c",
		Aria2RPCPort:    6800,
		Aria2BTPort:     6881,
		LegacyAPIPort:   8081,
		LegacyAPIPython: "python3",
		LegacyAPIScript: "/usr/local/bin/disk_space_api.py",
		TZ:              "UTC",
	}

	var err error
	if cfg.Port, err = parsePort(lookup, "ARIAZERO_PORT", cfg.Port); err != nil {
		return nil, err
	}

	if v, ok := lookup("ARIAZERO_USERNAME"); ok && strings.TrimSpace(v) != "" {
		cfg.Username = strings.TrimSpace(v)
	} else if legacyUser, ok := lookup("BASIC_AUTH_USER"); ok && strings.TrimSpace(legacyUser) != "" {
		cfg.Username = strings.TrimSpace(legacyUser)
		cfg.Warnings = append(cfg.Warnings, "BASIC_AUTH_USER is deprecated and will be removed in v2; use ARIAZERO_USERNAME instead")
	}

	if v, ok := lookup("ARIAZERO_PASSWORD"); ok && v != "" {
		cfg.Password = v
	} else if legacyPass, ok := lookup("BASIC_AUTH_PASSWORD"); ok && legacyPass != "" {
		cfg.Password = legacyPass
		cfg.Warnings = append(cfg.Warnings, "BASIC_AUTH_PASSWORD is deprecated and will be removed in v2; use ARIAZERO_PASSWORD instead")
	}

	if v, ok := lookup("SMB_USER"); ok && strings.TrimSpace(v) != "" {
		cfg.Warnings = append(cfg.Warnings, "SMB_USER is deprecated and ignored (Samba was removed in v1.0)")
	}
	if v, ok := lookup("SMB_PASSWORD"); ok && v != "" {
		cfg.Warnings = append(cfg.Warnings, "SMB_PASSWORD is deprecated and ignored (Samba was removed in v1.0)")
	}

	if cfg.AuthDisabled, err = parseBool(lookup, "ARIAZERO_AUTH_DISABLED", false); err != nil {
		return nil, err
	}
	if cfg.AuthDisabled {
		cfg.Warnings = append(cfg.Warnings, "ARIAZERO_AUTH_DISABLED=true: built-in authentication is disabled; ensure an external auth proxy protects AriaZero")
	}

	if v, ok := lookup("ARIAZERO_SESSION_TTL"); ok && strings.TrimSpace(v) != "" {
		d, err := time.ParseDuration(strings.TrimSpace(v))
		if err != nil || d <= 0 {
			return nil, fmt.Errorf("invalid ARIAZERO_SESSION_TTL %q: must be a positive duration", v)
		}
		cfg.SessionTTL = d
	}

	if v, ok := lookup("ARIAZERO_COOKIE_SECURE"); ok && strings.TrimSpace(v) != "" {
		mode := strings.ToLower(strings.TrimSpace(v))
		switch mode {
		case "auto", "true", "false":
			cfg.CookieSecure = mode
		default:
			return nil, fmt.Errorf("invalid ARIAZERO_COOKIE_SECURE %q: must be auto, true, or false", v)
		}
	}

	if v, ok := lookup("ARIAZERO_TRUSTED_PROXIES"); ok && strings.TrimSpace(v) != "" {
		prefixes, err := parseCIDRs(v)
		if err != nil {
			return nil, fmt.Errorf("invalid ARIAZERO_TRUSTED_PROXIES: %w", err)
		}
		cfg.TrustedProxies = prefixes
	}

	if v, ok := lookup("ARIAZERO_ALLOWED_ORIGINS"); ok && strings.TrimSpace(v) != "" {
		origins, err := parseOrigins(v)
		if err != nil {
			return nil, fmt.Errorf("invalid ARIAZERO_ALLOWED_ORIGINS: %w", err)
		}
		cfg.AllowedOrigins = origins
	}

	if v, ok := lookup("ARIAZERO_CONFIG_DIR"); ok && strings.TrimSpace(v) != "" {
		cfg.ConfigDir = strings.TrimSpace(v)
	}
	if v, ok := lookup("ARIAZERO_DOWNLOAD_DIR"); ok && strings.TrimSpace(v) != "" {
		clean := path.Clean(strings.ReplaceAll(strings.TrimSpace(v), "\\", "/"))
		if !strings.HasPrefix(clean, "/") {
			return nil, fmt.Errorf("invalid ARIAZERO_DOWNLOAD_DIR %q: must be an absolute POSIX path", v)
		}
		cfg.DownloadDir = clean
	}

	if v, ok := lookup("ARIAZERO_LOG_LEVEL"); ok && strings.TrimSpace(v) != "" {
		lvl, err := parseLogLevel(v)
		if err != nil {
			return nil, err
		}
		cfg.LogLevel = lvl
	}

	if v, ok := lookup("ARIA2C_PATH"); ok && strings.TrimSpace(v) != "" {
		cfg.Aria2cPath = strings.TrimSpace(v)
	}
	if cfg.Aria2RPCPort, err = parsePort(lookup, "ARIA2_RPC_PORT", cfg.Aria2RPCPort); err != nil {
		return nil, err
	}
	if cfg.Aria2BTPort, err = parsePort(lookup, "ARIA2_BT_PORT", cfg.Aria2BTPort); err != nil {
		return nil, err
	}
	if cfg.Aria2RPCExpose, err = parseBool(lookup, "ARIA2_RPC_EXPOSE", false); err != nil {
		return nil, err
	}
	if v, ok := lookup("ARIA2_RPC_SECRET"); ok {
		cfg.Aria2RPCSecret = strings.TrimSpace(v)
	}

	if cfg.Aria2RPCExpose && cfg.Aria2RPCSecret == "" {
		return nil, errors.New("ARIA2_RPC_SECRET is required when ARIA2_RPC_EXPOSE=true")
	}

	if cfg.LegacyAPIPort, err = parsePort(lookup, "LEGACY_API_PORT", cfg.LegacyAPIPort); err != nil {
		return nil, err
	}
	if v, ok := lookup("LEGACY_API_PYTHON"); ok && strings.TrimSpace(v) != "" {
		cfg.LegacyAPIPython = strings.TrimSpace(v)
	}
	if v, ok := lookup("LEGACY_API_SCRIPT"); ok && strings.TrimSpace(v) != "" {
		cfg.LegacyAPIScript = strings.TrimSpace(v)
	}

	if v, ok := lookup("JACKETT_URL"); ok && strings.TrimSpace(v) != "" {
		normalized, err := validateHTTPURL(v)
		if err != nil {
			return nil, fmt.Errorf("invalid JACKETT_URL: %w", err)
		}
		cfg.JackettURL = normalized
	}
	if v, ok := lookup("JACKETT_API_KEY"); ok {
		cfg.JackettAPIKey = strings.TrimSpace(v)
	}
	if v, ok := lookup("JACKETT_PUBLIC_URL"); ok && strings.TrimSpace(v) != "" {
		normalized, err := validateHTTPURL(v)
		if err != nil {
			return nil, fmt.Errorf("invalid JACKETT_PUBLIC_URL: %w", err)
		}
		cfg.JackettPublicURL = normalized
	}
	if v, ok := lookup("OMDB_API_KEY"); ok {
		cfg.OMDbAPIKey = strings.TrimSpace(v)
	}
	if v, ok := lookup("TZ"); ok && strings.TrimSpace(v) != "" {
		cfg.TZ = strings.TrimSpace(v)
	}

	return cfg, nil
}

func parsePort(lookup func(string) (string, bool), key string, fallback int) (int, error) {
	v, ok := lookup(key)
	if !ok || strings.TrimSpace(v) == "" {
		return fallback, nil
	}
	p, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || p < 1 || p > 65535 {
		return 0, fmt.Errorf("invalid %s %q: must be between 1 and 65535", key, v)
	}
	return p, nil
}

func parseBool(lookup func(string) (string, bool), key string, fallback bool) (bool, error) {
	v, ok := lookup(key)
	if !ok || strings.TrimSpace(v) == "" {
		return fallback, nil
	}
	b, err := strconv.ParseBool(strings.TrimSpace(v))
	if err != nil {
		return false, fmt.Errorf("invalid %s %q: %w", key, v, err)
	}
	return b, nil
}

func parseCIDRs(raw string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, part := range strings.Split(raw, ",") {
		item := strings.TrimSpace(part)
		if item == "" {
			continue
		}
		if !strings.Contains(item, "/") {
			addr, err := netip.ParseAddr(item)
			if err != nil {
				return nil, fmt.Errorf("invalid IP or CIDR %q: %w", item, err)
			}
			out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
			continue
		}
		p, err := netip.ParsePrefix(item)
		if err != nil {
			return nil, fmt.Errorf("invalid CIDR %q: %w", item, err)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

func parseOrigins(raw string) ([]string, error) {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		item := strings.TrimSpace(part)
		if item == "" {
			continue
		}
		u, err := url.Parse(item)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Path != "" && u.Path != "/" {
			return nil, fmt.Errorf("invalid origin %q", item)
		}
		out = append(out, strings.ToLower(u.Scheme)+"://"+strings.ToLower(u.Host))
	}
	return out, nil
}

func validateHTTPURL(raw string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("must be an http or https URL with host, got %q", raw)
	}
	return u.String(), nil
}

func parseLogLevel(raw string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("invalid ARIAZERO_LOG_LEVEL %q: must be debug, info, warn, or error", raw)
	}
}
