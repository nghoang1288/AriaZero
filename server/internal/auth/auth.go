package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/nghoang1288/AriaZero/server/internal/config"
	"github.com/nghoang1288/AriaZero/server/internal/store"
)

const (
	SessionCookieName = "az_session"
	bcryptCost        = 12
	loginMaxFailures  = 5
	loginWindow       = 15 * time.Minute
)

// Dummy hash used when username does not match to keep login timing uniform.
var dummyBcryptHash = func() []byte {
	h, err := bcrypt.GenerateFromPassword([]byte("ariazero-dummy-timing-guard"), bcryptCost)
	if err != nil {
		panic(err)
	}
	return h
}()

type authFileData struct {
	Username     string `json:"username"`
	PasswordHash string `json:"password_hash"`
	CreatedAt    string `json:"created_at"`
}

// Manager handles authentication, sessions, and login rate limiting.
type Manager struct {
	cfg          *config.Config
	store        *store.Store
	logger       *slog.Logger
	limiter      *LoginLimiter
	passwordHash []byte
	nowFn        func() time.Time
}

// NewManager initializes the auth manager, resolving or generating the credential hash.
func NewManager(cfg *config.Config, st *store.Store, logger *slog.Logger) (*Manager, error) {
	if logger == nil {
		logger = slog.Default()
	}
	m := &Manager{
		cfg:     cfg,
		store:   st,
		logger:  logger.With("component", "auth"),
		limiter: NewLoginLimiter(loginMaxFailures, loginWindow),
		nowFn:   time.Now,
	}

	if !cfg.AuthDisabled {
		hash, err := m.initPasswordHash()
		if err != nil {
			return nil, err
		}
		m.passwordHash = hash
	}
	return m, nil
}

func (m *Manager) initPasswordHash() ([]byte, error) {
	if m.cfg.Password != "" {
		hash, err := bcrypt.GenerateFromPassword([]byte(m.cfg.Password), bcryptCost)
		if err != nil {
			return nil, fmt.Errorf("hash configured password: %w", err)
		}
		return hash, nil
	}

	authDir := filepath.Join(m.cfg.ConfigDir, "ariazero")
	authPath := filepath.Join(authDir, "auth.json")
	if raw, err := os.ReadFile(authPath); err == nil {
		var saved authFileData
		if err := json.Unmarshal(raw, &saved); err != nil {
			return nil, fmt.Errorf("parse %s: %w", authPath, err)
		}
		if saved.PasswordHash == "" {
			return nil, fmt.Errorf("invalid %s: empty password_hash", authPath)
		}
		m.logger.Info("loaded generated admin password hash from auth.json", "path", authPath)
		return []byte(saved.PasswordHash), nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read %s: %w", authPath, err)
	}

	generated, err := generateRandomPassword(20)
	if err != nil {
		return nil, fmt.Errorf("generate initial password: %w", err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(generated), bcryptCost)
	if err != nil {
		return nil, fmt.Errorf("hash generated password: %w", err)
	}

	if err := os.MkdirAll(authDir, 0o700); err != nil {
		return nil, fmt.Errorf("create auth dir %s: %w", authDir, err)
	}
	payload, err := json.MarshalIndent(authFileData{
		Username:     m.cfg.Username,
		PasswordHash: string(hash),
		CreatedAt:    m.nowFn().UTC().Format(time.RFC3339),
	}, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal auth.json: %w", err)
	}
	if err := os.WriteFile(authPath, payload, 0o600); err != nil {
		return nil, fmt.Errorf("write %s: %w", authPath, err)
	}
	if err := os.Chmod(authPath, 0o600); err != nil {
		return nil, fmt.Errorf("chmod %s: %w", authPath, err)
	}

	fmt.Fprintf(os.Stderr, "\n"+
		"====================================================================\n"+
		"  ARIAZERO INITIAL ADMIN CREDENTIALS (SHOWN ONCE)\n"+
		"  Username: %s\n"+
		"  Password: %s\n"+
		"  Saved hash to: %s (delete this file and restart to reset)\n"+
		"====================================================================\n\n",
		m.cfg.Username, generated, authPath,
	)
	m.logger.Info("generated initial admin password and saved hash", "username", m.cfg.Username, "path", authPath)
	return hash, nil
}

// HandleMe handles GET /api/auth/me.
func (m *Manager) HandleMe(w http.ResponseWriter, r *http.Request) {
	if m.cfg.AuthDisabled {
		writeJSON(w, http.StatusOK, map[string]any{
			"authEnabled":   false,
			"authenticated": true,
			"username":      m.cfg.Username,
		})
		return
	}

	user, ok := m.AuthenticateAndRefresh(w, r)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{
			"authEnabled":   true,
			"authenticated": false,
			"username":      "",
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"authEnabled":   true,
		"authenticated": true,
		"username":      user,
	})
}

// HandleLogin handles POST /api/auth/login.
func (m *Manager) HandleLogin(w http.ResponseWriter, r *http.Request) {
	if m.cfg.AuthDisabled {
		writeJSON(w, http.StatusOK, map[string]any{
			"authenticated": true,
			"username":      m.cfg.Username,
		})
		return
	}

	clientIP := ClientIP(r, m.cfg.TrustedProxies)
	if allowed, retryAfter := m.limiter.Allow(clientIP); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(int(retryAfter.Seconds())))
		writeJSON(w, http.StatusTooManyRequests, map[string]any{
			"error": "Too many failed login attempts. Please try again later.",
		})
		return
	}

	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid JSON body"})
		return
	}

	userMatch := subtle.ConstantTimeCompare([]byte(req.Username), []byte(m.cfg.Username)) == 1
	targetHash := dummyBcryptHash
	if userMatch {
		targetHash = m.passwordHash
	}
	passErr := bcrypt.CompareHashAndPassword(targetHash, []byte(req.Password))

	if !userMatch || passErr != nil {
		blocked, retryAfter := m.limiter.RecordFailure(clientIP)
		m.logger.Warn("failed login attempt", "ip", clientIP, "username", req.Username, "blocked", blocked)
		if blocked {
			w.Header().Set("Retry-After", strconv.Itoa(int(retryAfter.Seconds())))
			writeJSON(w, http.StatusTooManyRequests, map[string]any{
				"error": "Too many failed login attempts. Please try again later.",
			})
			return
		}
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"error": "Invalid username or password",
		})
		return
	}

	m.limiter.Reset(clientIP)

	rawToken, tokenHash, err := generateSessionToken()
	if err != nil {
		m.logger.Error("generate session token failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Internal error"})
		return
	}

	now := m.nowFn().UTC()
	expiresAt := now.Add(m.cfg.SessionTTL)
	if err := m.store.CreateSession(r.Context(), store.Session{
		TokenHash: tokenHash,
		Username:  m.cfg.Username,
		CreatedAt: now,
		ExpiresAt: expiresAt,
	}); err != nil {
		m.logger.Error("persist session failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Internal error"})
		return
	}
	_ = m.store.DeleteExpiredSessions(r.Context(), now)

	m.setSessionCookie(w, r, rawToken, expiresAt)
	m.logger.Info("user logged in", "ip", clientIP, "username", m.cfg.Username)
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"username":      m.cfg.Username,
	})
}

// HandleLogout handles POST /api/auth/logout.
func (m *Manager) HandleLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(SessionCookieName); err == nil && cookie.Value != "" {
		tokenHash := hashToken(cookie.Value)
		if err := m.store.DeleteSession(r.Context(), tokenHash); err != nil {
			m.logger.Warn("delete session failed", "error", err)
		}
	}

	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(0, 0).UTC(),
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   m.shouldUseSecureCookie(r),
	})
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

// AuthenticateAndRefresh checks the session cookie and performs sliding renewal when past half TTL.
func (m *Manager) AuthenticateAndRefresh(w http.ResponseWriter, r *http.Request) (string, bool) {
	if m.cfg.AuthDisabled {
		return m.cfg.Username, true
	}

	cookie, err := r.Cookie(SessionCookieName)
	if err != nil || cookie.Value == "" {
		return "", false
	}

	tokenHash := hashToken(cookie.Value)
	sess, err := m.store.GetSession(r.Context(), tokenHash)
	if err != nil {
		return "", false
	}

	now := m.nowFn().UTC()
	if !sess.ExpiresAt.After(now) {
		_ = m.store.DeleteSession(r.Context(), tokenHash)
		return "", false
	}

	remaining := sess.ExpiresAt.Sub(now)
	if remaining < m.cfg.SessionTTL/2 {
		newExpiry := now.Add(m.cfg.SessionTTL)
		if err := m.store.UpdateSessionExpiry(r.Context(), tokenHash, newExpiry); err == nil && w != nil {
			m.setSessionCookie(w, r, cookie.Value, newExpiry)
		}
	}
	return sess.Username, true
}

// IsSessionValid checks whether the request still holds a valid non-expired session (without writing headers).
func (m *Manager) IsSessionValid(ctx context.Context, r *http.Request) bool {
	if m.cfg.AuthDisabled {
		return true
	}
	cookie, err := r.Cookie(SessionCookieName)
	if err != nil || cookie.Value == "" {
		return false
	}
	sess, err := m.store.GetSession(ctx, hashToken(cookie.Value))
	if err != nil {
		return false
	}
	return sess.ExpiresAt.After(m.nowFn().UTC())
}

func (m *Manager) setSessionCookie(w http.ResponseWriter, r *http.Request, rawToken string, expiresAt time.Time) {
	maxAge := int(time.Until(expiresAt).Seconds())
	if maxAge < 1 {
		maxAge = 1
	}
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    rawToken,
		Path:     "/",
		Expires:  expiresAt,
		MaxAge:   maxAge,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   m.shouldUseSecureCookie(r),
	})
}

func (m *Manager) shouldUseSecureCookie(r *http.Request) bool {
	switch m.cfg.CookieSecure {
	case "true":
		return true
	case "false":
		return false
	default:
		if r.TLS != nil {
			return true
		}
		if IsTrustedPeer(r, m.cfg.TrustedProxies) {
			proto := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0])
			if strings.EqualFold(proto, "https") {
				return true
			}
		}
		return false
	}
}

func generateRandomPassword(length int) (string, error) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789-_"
	buf := make([]byte, length)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	out := make([]byte, length)
	for i, b := range buf {
		out[i] = alphabet[int(b)%len(alphabet)]
	}
	return string(out), nil
}

func generateSessionToken() (raw string, tokenHash string, err error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	raw = base64.RawURLEncoding.EncodeToString(buf)
	return raw, hashToken(raw), nil
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
