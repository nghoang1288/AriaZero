package api

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/nghoang1288/AriaZero/server/internal/auth"
	"github.com/nghoang1288/AriaZero/server/internal/config"
)

const maxLegacyAPIBodyBytes = 1 << 20 // 1 MiB

var allowedGDriveHosts = map[string]struct{}{
	"drive.google.com":             {},
	"docs.google.com":              {},
	"drive.usercontent.google.com": {},
}

type ipRateLimiter struct {
	mu       sync.Mutex
	rps      rate.Limit
	burst    int
	visitors map[string]*visitorEntry
}

type visitorEntry struct {
	limiter  *rate.Limiter
	lastSeen time.Time
}

func newIPRateLimiter(rps rate.Limit, burst int) *ipRateLimiter {
	return &ipRateLimiter{
		rps:      rps,
		burst:    burst,
		visitors: make(map[string]*visitorEntry),
	}
}

func (l *ipRateLimiter) allow(ip string) bool {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()

	if len(l.visitors) > 1024 {
		for k, v := range l.visitors {
			if now.Sub(v.lastSeen) > 10*time.Minute {
				delete(l.visitors, k)
			}
		}
	}

	v, ok := l.visitors[ip]
	if !ok {
		v = &visitorEntry{limiter: rate.NewLimiter(l.rps, l.burst)}
		l.visitors[ip] = v
	}
	v.lastSeen = now
	return v.limiter.Allow()
}

// LegacyGateway reverse-proxies /api/* requests to the internal Python legacy API with rate limiting and SSRF guards.
type LegacyGateway struct {
	cfg           *config.Config
	secret        string
	proxy         *httputil.ReverseProxy
	searchLimiter *ipRateLimiter
	apiLimiter    *ipRateLimiter
	logger        *slog.Logger
}

// NewLegacyGateway builds a LegacyGateway targeting http://127.0.0.1:<LegacyAPIPort>.
func NewLegacyGateway(cfg *config.Config, internalSecret string, logger *slog.Logger) (*LegacyGateway, error) {
	if logger == nil {
		logger = slog.Default()
	}
	target, err := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", cfg.LegacyAPIPort))
	if err != nil {
		return nil, fmt.Errorf("parse legacy API target: %w", err)
	}

	gw := &LegacyGateway{
		cfg:           cfg,
		secret:        internalSecret,
		searchLimiter: newIPRateLimiter(2, 5),
		apiLimiter:    newIPRateLimiter(10, 20),
		logger:        logger.With("component", "legacy-gateway"),
	}

	rp := httputil.NewSingleHostReverseProxy(target)
	origDirector := rp.Director
	rp.Director = func(req *http.Request) {
		origDirector(req)
		req.Header.Del("Authorization")
		if gw.secret != "" {
			req.Header.Set("Authorization", "Bearer "+gw.secret)
		}
	}
	rp.ModifyResponse = func(resp *http.Response) error {
		for name := range resp.Header {
			if strings.HasPrefix(strings.ToLower(name), "access-control-") {
				resp.Header.Del(name)
			}
		}
		return nil
	}
	rp.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, err error) {
		gw.logger.Warn("legacy API proxy error", "error", err)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "Legacy API unavailable"})
	}
	gw.proxy = rp

	return gw, nil
}

// ServeHTTP enforces rate limiting, 1 MiB body limit, SSRF/path guards, and proxies to legacy Python API.
func (g *LegacyGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ip := auth.ClientIP(r, g.cfg.TrustedProxies)
	limiter := g.apiLimiter
	if r.URL.Path == "/api/search" || r.URL.Path == "/api/trending" {
		limiter = g.searchLimiter
	}
	if !limiter.allow(ip) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "Rate limit exceeded"})
		return
	}

	if err := g.validateRequest(r); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	if r.ContentLength > maxLegacyAPIBodyBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "Payload too large"})
		return
	}
	if r.Body != nil && (r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch) {
		limited := http.MaxBytesReader(w, r.Body, maxLegacyAPIBodyBytes)
		bodyBytes, err := io.ReadAll(limited)
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "Payload too large"})
				return
			}
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Failed to read request body"})
			return
		}
		_ = r.Body.Close()
		r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
		r.ContentLength = int64(len(bodyBytes))
	}

	g.proxy.ServeHTTP(w, r)
}

func (g *LegacyGateway) validateRequest(r *http.Request) error {
	switch r.URL.Path {
	case "/api/resolve-torrent":
		rawURL := strings.TrimSpace(r.URL.Query().Get("url"))
		return g.validateResolveTorrentURL(rawURL)
	case "/api/resolve-gdrive":
		rawURL := strings.TrimSpace(r.URL.Query().Get("url"))
		return validateResolveGDriveURL(rawURL)
	case "/api/resolve-media-dir":
		baseDir := strings.TrimSpace(r.URL.Query().Get("base_dir"))
		if baseDir == "" {
			return nil
		}
		return validateBaseDir(baseDir, g.cfg.DownloadDir)
	default:
		return nil
	}
}

func (g *LegacyGateway) validateResolveTorrentURL(rawURL string) error {
	if rawURL == "" {
		return errors.New("missing url query parameter")
	}
	if g.cfg.JackettURL == "" {
		return errors.New("jackett search is not configured")
	}
	targetHostPort, err := normalizedHTTPURLHostPort(rawURL)
	if err != nil {
		return fmt.Errorf("invalid torrent url: %w", err)
	}
	jackettHostPort, err := normalizedHTTPURLHostPort(g.cfg.JackettURL)
	if err != nil {
		return fmt.Errorf("invalid configured jackett url: %w", err)
	}
	if targetHostPort != jackettHostPort {
		return fmt.Errorf("torrent url host %q does not match configured Jackett host", targetHostPort)
	}
	return nil
}

func validateResolveGDriveURL(rawURL string) error {
	if rawURL == "" {
		return errors.New("missing url query parameter")
	}
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return errors.New("invalid Google Drive URL")
	}
	host := strings.ToLower(u.Hostname())
	if _, ok := allowedGDriveHosts[host]; !ok {
		return fmt.Errorf("disallowed Google Drive host %q", host)
	}
	return nil
}

func validateBaseDir(baseDir, downloadDir string) error {
	if strings.Contains(baseDir, "\\") || strings.ContainsRune(baseDir, 0) || !strings.HasPrefix(baseDir, "/") {
		return errors.New("base_dir must be inside download directory")
	}
	cleanDL := path.Clean(strings.ReplaceAll(downloadDir, "\\", "/"))
	cleanTarget := path.Clean(baseDir)
	if cleanTarget == cleanDL {
		return nil
	}
	prefix := cleanDL
	if prefix != "/" {
		prefix += "/"
	}
	if !strings.HasPrefix(cleanTarget, prefix) {
		return errors.New("base_dir must be inside download directory")
	}
	return nil
}

func normalizedHTTPURLHostPort(rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return "", errors.New("must be an http or https URL without userinfo")
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "", errors.New("missing hostname")
	}
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	return host + ":" + port, nil
}
