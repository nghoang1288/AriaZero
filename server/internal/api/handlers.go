package api

import (
	"encoding/json"
	"net/http"
)

// StatusChecker reports the readiness of a supervised backend process.
type StatusChecker interface {
	IsUp() bool
}

// Handlers serves native Go API endpoints (/api/health, /api/config).
type Handlers struct {
	version          string
	jackettURL       string
	jackettPublicURL string
	aria2            StatusChecker
	legacyAPI        StatusChecker
}

// NewHandlers constructs the native Go API handlers.
func NewHandlers(version, jackettURL, jackettPublicURL string, aria2Status, legacyStatus StatusChecker) *Handlers {
	return &Handlers{
		version:          version,
		jackettURL:       jackettURL,
		jackettPublicURL: jackettPublicURL,
		aria2:            aria2Status,
		legacyAPI:        legacyStatus,
	}
}

// HandleHealth serves GET /api/health without authentication.
func (h *Handlers) HandleHealth(w http.ResponseWriter, _ *http.Request) {
	aria2State := "down"
	if h.aria2 != nil && h.aria2.IsUp() {
		aria2State = "up"
	}
	legacyState := "down"
	if h.legacyAPI != nil && h.legacyAPI.IsUp() {
		legacyState = "up"
	}

	writeJSON(w, http.StatusOK, map[string]string{
		"status":    "ok",
		"aria2":     aria2State,
		"legacyApi": legacyState,
	})
}

// HandleConfig serves GET /api/config (authenticated), replacing legacy config.js without secrets.
func (h *Handlers) HandleConfig(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"version": h.version,
		"features": map[string]bool{
			"search": h.jackettURL != "",
		},
		"jackettPublicUrl": h.jackettPublicURL,
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
