package server

import (
	"io/fs"
	"log/slog"
	"net/http"
	"sync/atomic"

	"github.com/CallHarborMCP/callharbor/internal/observability"
)

const (
	contentSecurityPolicy = "default-src 'self'; base-uri 'none'; frame-ancestors 'none'; object-src 'none'"
	jsonContentType       = "application/json; charset=utf-8"
)

type Server struct {
	handler http.Handler
	ready   atomic.Bool
}

func New(logger *slog.Logger, assets fs.FS, routes ...func(*http.ServeMux)) *Server {
	s := &Server{}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handleHealth)
	mux.HandleFunc("GET /readyz", s.handleReady)
	for _, register := range routes {
		register(mux)
	}
	// Client-side routes are served the SPA shell explicitly instead of by a
	// general fallback, so no other unknown path is rewritten.
	shell := spaIndex(assets)
	for _, pattern := range spaRoutes {
		mux.Handle(pattern, shell)
	}
	mux.Handle("GET /", staticHandler(assets))

	s.handler = observability.AccessLog(logger, securityHeaders(mux))
	return s
}

// spaRoutes are the client-side routes of the web UI. Each one is registered
// explicitly; the list is the only place a new UI route must be added.
var spaRoutes = []string{
	"GET /oauth/consent",
	"GET /calls",
	"GET /calls/{call_id}",
	"GET /users",
	"GET /profiles",
	"GET /apps",
	"GET /settings",
	"GET /settings/recording",
	"GET /settings/sign-in",
	"GET /admin/users",
	"GET /admin/policies",
	"GET /admin/sharing",
	"GET /admin/audit",
	"GET /admin/diagnostics",
	"GET /admin/content",
	"GET /admin/content/calls/{call_id}",
}

// spaIndex serves index.html for one client-side route. Without a built UI it
// answers the same way staticHandler does.
func spaIndex(assets fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		body, err := fs.ReadFile(assets, "index.html")
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, `{"error":"web UI not built"}`)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	})
}

func staticHandler(assets fs.FS) http.Handler {
	files := http.FileServerFS(assets)
	if _, err := fs.Stat(assets, "index.html"); err != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusServiceUnavailable, `{"error":"web UI not built"}`)
		})
	}
	return files
}

func (s *Server) Handler() http.Handler {
	return s.handler
}

func (s *Server) SetReady(ready bool) {
	s.ready.Store(ready)
}

func handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, `{"status":"ok"}`)
}

func (s *Server) handleReady(w http.ResponseWriter, _ *http.Request) {
	if !s.ready.Load() {
		writeJSON(w, http.StatusServiceUnavailable, `{"status":"unavailable"}`)
		return
	}
	writeJSON(w, http.StatusOK, `{"status":"ready"}`)
}

func writeJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", jsonContentType)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}
