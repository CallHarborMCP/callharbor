package api

import (
	"net/http"
	"strings"
)

// stubAIProfiles answers every /api/v1/ai-profiles table route with 404 not_found.
// Fixtures that do not exercise the AI profile logic use it so the table can be
// mounted. The real handlers are covered in internal/aiprofile.
func stubAIProfiles() map[string]http.HandlerFunc {
	out := map[string]http.HandlerFunc{}
	for _, r := range Routes {
		if !strings.HasPrefix(r.Path, "/api/v1/ai-profiles") && !strings.HasPrefix(r.Path, "/api/v1/admin/ai-") {
			continue
		}
		out[r.Method+" "+r.Path] = func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": map[string]string{"code": "not_found", "message": "not found"}})
		}
	}
	return out
}
