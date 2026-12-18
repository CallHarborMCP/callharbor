package api

import (
	"net/http"
	"strings"
)

// stubChatGPT answers every /api/v1/chatgpt-connection table route with 404
// not_found. Fixtures that do not exercise the ChatGPT logic use it so the
// table can be mounted. The real handlers are covered in internal/chatgptconn.
func stubChatGPT() map[string]http.HandlerFunc {
	out := map[string]http.HandlerFunc{}
	for _, r := range Routes {
		if !strings.HasPrefix(r.Path, "/api/v1/chatgpt-connection") {
			continue
		}
		out[r.Method+" "+r.Path] = func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": map[string]string{"code": "not_found", "message": "not found"}})
		}
	}
	return out
}
