package chatgptsim

import (
	"net/http"
	"strings"
)

// modelsHandler serves the catalog to a caller with a currently valid access
// token. The catalog is returned whole, in configured order: visibility
// filtering and deduplication are the client's job, and the fake's catalog
// deliberately contains hidden and duplicate entries to exercise them.
func (s *Sim) modelsHandler(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.counts.Models++
	fault := s.fault
	s.mu.Unlock()

	if fault == FaultModels5xx {
		writeOAuthError(w, http.StatusInternalServerError, "server_error")
		return
	}
	if fault == FaultModels401 {
		writeOAuthError(w, http.StatusUnauthorized, "invalid_token")
		return
	}

	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if token == "" || !s.ValidAccessToken(token) {
		writeOAuthError(w, http.StatusUnauthorized, "invalid_token")
		return
	}

	s.mu.Lock()
	entries := make([]map[string]string, 0, len(s.models))
	for _, m := range s.models {
		entries = append(entries, map[string]string{
			"slug":         m.Slug,
			"display_name": m.DisplayName,
			"visibility":   m.Visibility,
		})
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"models": entries})
}
