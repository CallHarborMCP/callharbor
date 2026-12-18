package chatgptconn

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/CallHarborMCP/callharbor/internal/identity"
	"github.com/CallHarborMCP/callharbor/internal/service"
)

// Route patterns. The api package mounts these under its contract table.
const (
	RouteConnection  = "/api/v1/chatgpt-connection"
	RouteAuthorize   = RouteConnection + "/authorize"
	RouteCallback    = RouteConnection + "/callback"
	RouteModels      = RouteConnection + "/models"
	maxBodyBytes     = 8 << 10
	maxCallbackBytes = 4096
)

// Fixed messages. A message never echoes input, provider text or a token.
const (
	msgUnauthenticated  = "Sign in to continue."
	msgCSRF             = "Your session changed. Reload the page and try again."
	msgInvalidBody      = "The request body is not valid JSON for this route."
	msgUnsupportedMedia = "The request must be sent as application/json."
	msgInvalidCallback  = "The pasted ChatGPT link is not valid for this sign-in. Start again and paste the full link from the browser."
	msgConflict         = "This ChatGPT account is not the one connected here. Sign in with the connected account, or disconnect first."
	msgRateLimited      = "Too many ChatGPT sign-ins are waiting. Finish or wait for them, then try again."
	msgNotConnected     = "ChatGPT is not connected. Connect it first."
	msgReauth           = "ChatGPT sign-in has expired. Sign in again."
	msgUnavailable      = "ChatGPT could not be reached. Try again shortly."
	msgMisconfigured    = "ChatGPT sign-in is not configured correctly on this server."
	msgStorage          = "CallHarbor cannot store credentials right now. Check the server's master key configuration."
	msgInternal         = "The request could not be completed. Try again later."
)

// Handler serves the ChatGPT connection routes for the signed-in owner.
type Handler struct {
	auth   *identity.Handler
	svc    *Service
	logger *slog.Logger
}

// NewHandler builds the handler. A nil logger logs nothing.
func NewHandler(auth *identity.Handler, svc *Service, logger *slog.Logger) *Handler {
	return &Handler{auth: auth, svc: svc, logger: logger}
}

// V1Handlers maps each route pattern to its handler, for the api package.
func (h *Handler) V1Handlers() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		"GET " + RouteConnection:    h.status,
		"POST " + RouteAuthorize:    h.authorize,
		"POST " + RouteCallback:     h.callback,
		"DELETE " + RouteConnection: h.disconnect,
		"GET " + RouteModels:        h.models,
	}
}

// connectionView is the ChatGPT connection response. It never carries a token,
// a subject or a provider identifier.
type connectionView struct {
	Status           string  `json:"status"`
	Email            *string `json:"email"`
	ConnectedAt      *string `json:"connected_at"`
	AccessExpiresAt  *string `json:"access_expires_at"`
	PlanUsageEnabled bool    `json:"plan_usage_enabled"`
}

func connView(c Connection) connectionView {
	return connectionView{
		Status: c.Status, Email: opt(c.Email), ConnectedAt: opt(c.ConnectedAt),
		AccessExpiresAt: opt(c.AccessExpiresAt), PlanUsageEnabled: c.PlanUsageEnabled,
	}
}

// opt maps an empty string to null.
func opt(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (h *Handler) status(w http.ResponseWriter, r *http.Request) {
	p, ok := h.authenticate(w, r)
	if !ok {
		return
	}
	c, err := h.svc.Status(r.Context(), p.User.ID)
	if err != nil {
		h.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, connView(c))
}

func (h *Handler) authorize(w http.ResponseWriter, r *http.Request) {
	p, ok := h.authenticateMutating(w, r)
	if !ok {
		return
	}
	if !decodeEmpty(w, r) {
		return
	}
	a, err := h.svc.Authorize(r.Context(), p.User.ID, actorRole(p))
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{
		"authorization_url": a.URL, "redirect_uri": a.RedirectURI, "expires_at": a.ExpiresAt,
	})
}

// callbackBody is the paste-back request. Unknown fields are refused.
type callbackBody struct {
	CallbackURL string `json:"callback_url"`
}

func (h *Handler) callback(w http.ResponseWriter, r *http.Request) {
	p, ok := h.authenticateMutating(w, r)
	if !ok {
		return
	}
	var body callbackBody
	if !decode(w, r, &body) {
		return
	}
	if body.CallbackURL == "" || len(body.CallbackURL) > maxCallbackBytes {
		writeError(w, http.StatusBadRequest, "invalid_input", msgInvalidCallback)
		return
	}
	c, err := h.svc.Callback(r.Context(), p.User.ID, actorRole(p), body.CallbackURL)
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, connView(c))
}

func (h *Handler) disconnect(w http.ResponseWriter, r *http.Request) {
	p, ok := h.authenticateMutating(w, r)
	if !ok {
		return
	}
	c, remote, err := h.svc.Disconnect(r.Context(), p.User.ID, actorRole(p))
	if err != nil {
		h.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"connection": connView(c), "remote_revocation": remote})
}

func (h *Handler) models(w http.ResponseWriter, r *http.Request) {
	p, ok := h.authenticate(w, r)
	if !ok {
		return
	}
	list, err := h.svc.Models(r.Context(), p.User.ID)
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	type modelView struct {
		ID          string `json:"id"`
		DisplayName string `json:"display_name"`
	}
	models := make([]modelView, 0, len(list.Models))
	for _, m := range list.Models {
		models = append(models, modelView(m))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"models": models, "fetched_at": list.FetchedAt, "voice_capability": "unverified",
	})
}

// writeServiceError maps a service failure to the envelope. Anything unknown is
// internal, and its cause is logged, never rendered.
func (h *Handler) writeServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalidCallback):
		writeError(w, http.StatusBadRequest, "invalid_input", msgInvalidCallback)
	case errors.Is(err, ErrConflict):
		writeError(w, http.StatusConflict, "conflict", msgConflict)
	case errors.Is(err, ErrRateLimited):
		writeError(w, http.StatusTooManyRequests, "rate_limited", msgRateLimited)
	case errors.Is(err, ErrNotConnected):
		writeError(w, http.StatusConflict, "conflict", msgNotConnected)
	case errors.Is(err, ErrReauthRequired):
		writeError(w, http.StatusConflict, "conflict", msgReauth)
	case errors.Is(err, ErrMisconfigured):
		// Same 503 code as an outage, so the enum is unchanged. The message says
		// the server is at fault, so the owner does not retry a provider outage.
		writeError(w, http.StatusServiceUnavailable, "unavailable", msgMisconfigured)
	case errors.Is(err, ErrStorageUnavailable):
		writeError(w, http.StatusServiceUnavailable, "unavailable", msgStorage)
	case errors.Is(err, ErrUnavailable):
		writeError(w, http.StatusServiceUnavailable, "unavailable", msgUnavailable)
	default:
		h.internal(w, err)
	}
}

func (h *Handler) internal(w http.ResponseWriter, err error) {
	service.LogCause(h.logger, "rest", service.InternalWithCause(err))
	writeError(w, http.StatusInternalServerError, "internal", msgInternal)
}

// authenticate resolves the session and writes the v1 envelope on failure.
func (h *Handler) authenticate(w http.ResponseWriter, r *http.Request) (*identity.Principal, bool) {
	p, ok := h.auth.ResolveSession(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", msgUnauthenticated)
		return nil, false
	}
	return p, true
}

// authenticateMutating adds the CSRF check that every write requires.
func (h *Handler) authenticateMutating(w http.ResponseWriter, r *http.Request) (*identity.Principal, bool) {
	p, ok := h.authenticate(w, r)
	if !ok {
		return nil, false
	}
	if !h.auth.CSRFValid(r, p) {
		writeError(w, http.StatusForbidden, "forbidden", msgCSRF)
		return nil, false
	}
	return p, true
}

// decode reads a JSON object body with no unknown fields.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		writeError(w, http.StatusBadRequest, "invalid_input", msgUnsupportedMedia)
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_input", msgInvalidBody)
		return false
	}
	return true
}

// decodeEmpty accepts only an empty object body, as the authorize route takes
// no fields.
func decodeEmpty(w http.ResponseWriter, r *http.Request) bool {
	var empty struct{}
	return decode(w, r, &empty)
}

// actorRole is the audit role for the caller.
func actorRole(p *identity.Principal) string {
	if p != nil && p.User.Role == identity.RoleAdmin {
		return "admin"
	}
	return "user"
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// writeError writes the v1 error envelope.
func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": msg}})
}
