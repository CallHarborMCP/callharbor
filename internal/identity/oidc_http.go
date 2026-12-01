package identity

import (
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/oidclogin"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

const (
	// OIDCBindingCookieName carries the per-browser binding for one flow. It is
	// scoped to the OIDC routes so it is never sent elsewhere.
	OIDCBindingCookieName = "callharbor_oidc_binding"
	oidcCallbackPrefix    = "/api/oidc/"
)

// OIDCRoutes exposes the OIDC endpoints. It is separate from Handler so a
// deployment without providers mounts nothing extra and local sign-in is the
// only path, exactly as before.
type OIDCRoutes struct {
	h    *Handler
	oidc *OIDC
}

// NewOIDCRoutes binds the OIDC routes to the identity handler and service.
func NewOIDCRoutes(h *Handler, o *OIDC) *OIDCRoutes {
	return &OIDCRoutes{h: h, oidc: o}
}

// Register mounts the OIDC routes. The routes are mounted even when no
// provider is configured, so the public list returns an empty array and the
// other routes answer 404. That keeps the web app free of conditional routing.
func (rt *OIDCRoutes) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/oidc/providers", rt.listProviders)
	mux.HandleFunc("GET /api/oidc/{id}/login", rt.login)
	mux.HandleFunc("GET /api/oidc/{id}/callback", rt.callback)
	mux.HandleFunc("POST /api/oidc/{id}/link", rt.startLink)
	mux.HandleFunc("GET /api/oidc/identity", rt.identity)
	mux.HandleFunc("DELETE /api/oidc/identity", rt.unlink)
	mux.HandleFunc("DELETE /api/users/{id}/oidc", rt.adminUnlink)
}

// listProviders returns the public, non-secret provider list. Client secrets
// and issuers are never included.
func (rt *OIDCRoutes) listProviders(w http.ResponseWriter, r *http.Request) {
	out := []map[string]string{}
	// While setup is pending no provider is offered. A failed check also
	// hides them, so the list fails closed.
	if rt.oidc.refuseBeforeSetup(r.Context()) != nil {
		writeOK(w, http.StatusOK, out)
		return
	}
	for _, p := range rt.oidc.Providers() {
		out = append(out, map[string]string{"id": p.ID, "display_name": p.DisplayName})
	}
	writeOK(w, http.StatusOK, out)
}

func (rt *OIDCRoutes) login(w http.ResponseWriter, r *http.Request) {
	if !rt.enabled(w) {
		return
	}
	res, err := rt.oidc.StartLogin(r.Context(), r.PathValue("id"), r.URL.Query().Get("return_to"), rt.h.svc.ClientKey(r))
	// The login is a full-page navigation, so a refusal returns to the sign-in
	// page with a code instead of a JSON error.
	if errors.Is(err, ErrOIDCSetupRequired) {
		http.Redirect(w, r, "/?oidc_error="+OIDCErrSetupRequired, http.StatusSeeOther)
		return
	}
	if !rt.startedOK(w, res, err) {
		return
	}
	rt.setBinding(w, res)
	http.Redirect(w, r, res.AuthorizationURL, http.StatusFound)
}

// startLink requires a session and a CSRF token, and re-verifies the password.
// The browser then follows the returned authorization URL.
func (rt *OIDCRoutes) startLink(w http.ResponseWriter, r *http.Request) {
	if !rt.enabled(w) {
		return
	}
	p, ok := rt.h.AuthenticateMutating(w, r)
	if !ok {
		return
	}
	var in struct {
		Password string `json:"password"`
	}
	if !decode(w, r, &in) {
		return
	}
	// The password check shares the sign-in throttle. A locked user is refused,
	// and a wrong password counts toward the lockout. An account with no
	// password can never verify.
	if err := rt.h.svc.ReauthenticateForLink(r.Context(), p, in.Password, rt.h.svc.ClientKey(r)); err != nil {
		switch {
		case errors.Is(err, ErrThrottled):
			w.Header().Set("Retry-After", "900")
			writeError(w, http.StatusTooManyRequests, "throttled")
		case errors.Is(err, ErrInvalidLogin):
			writeError(w, http.StatusForbidden, "password_invalid")
		default:
			writeError(w, http.StatusInternalServerError, "internal")
		}
		return
	}
	res, err := rt.oidc.StartLink(r.Context(), r.PathValue("id"), p, rt.h.svc.ClientKey(r))
	if !rt.startedOK(w, res, err) {
		return
	}
	rt.setBinding(w, res)
	writeOK(w, http.StatusOK, map[string]string{"authorization_url": res.AuthorizationURL})
}

// callback completes a flow. Every outcome is a 303 redirect, so a failure can
// be shown in the UI and a successful sign-in lands on a clean page. The
// binding cookie is cleared in all cases, so a state cannot be retried.
func (rt *OIDCRoutes) callback(w http.ResponseWriter, r *http.Request) {
	rt.clearBinding(w)
	q := r.URL.Query()
	providerID := r.PathValue("id")
	binding := ""
	if c, err := r.Cookie(OIDCBindingCookieName); err == nil {
		binding = c.Value
	}
	if !rt.enabled(w) {
		return
	}
	out, err := rt.oidc.Callback(r.Context(), providerID, q.Get("state"), q.Get("code"),
		q.Get("iss"), q.Get("error"), binding)
	if err != nil {
		rt.redirectError(w, r, out.Purpose, err)
		return
	}
	if out.Purpose == "link" {
		http.Redirect(w, r, "/settings?oidc_linked=1", http.StatusSeeOther)
		return
	}
	// A login sets the session cookie and returns to the requested page.
	http.SetCookie(w, sessionCookie(out.Login.Token, out.Login.ExpiresAt))
	http.Redirect(w, r, out.ReturnTo, http.StatusSeeOther)
}

func (rt *OIDCRoutes) identity(w http.ResponseWriter, r *http.Request) {
	if !rt.enabled(w) {
		return
	}
	p, ok := rt.h.Authenticate(w, r)
	if !ok {
		return
	}
	writeOK(w, http.StatusOK, map[string]any{"linked": p.User.OIDCIssuer != ""})
}

func (rt *OIDCRoutes) unlink(w http.ResponseWriter, r *http.Request) {
	if !rt.enabled(w) {
		return
	}
	p, ok := rt.h.AuthenticateMutating(w, r)
	if !ok {
		return
	}
	if err := rt.oidc.Unlink(r.Context(), p); err != nil {
		writeUnlinkError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (rt *OIDCRoutes) adminUnlink(w http.ResponseWriter, r *http.Request) {
	if !rt.enabled(w) {
		return
	}
	p, ok := rt.h.AuthenticateMutating(w, r)
	if !ok {
		return
	}
	if err := rt.oidc.AdminUnlink(r.Context(), p, r.PathValue("id")); err != nil {
		writeUnlinkError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeUnlinkError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrPasswordRequired):
		writeError(w, http.StatusConflict, "password_required")
	case errors.Is(err, storage.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_linked")
	case errors.Is(err, ErrForbidden):
		writeError(w, http.StatusForbidden, "forbidden")
	case errors.Is(err, ErrUnauthenticated):
		writeError(w, http.StatusUnauthorized, "unauthenticated")
	default:
		writeError(w, http.StatusInternalServerError, "internal")
	}
}

func (rt *OIDCRoutes) enabled(w http.ResponseWriter) bool {
	if rt.oidc.Enabled() {
		return true
	}
	writeError(w, http.StatusNotFound, "not_found")
	return false
}

// startedOK maps a flow-start error to a response. It returns true on success.
func (rt *OIDCRoutes) startedOK(w http.ResponseWriter, _ StartResult, err error) bool {
	switch {
	case err == nil:
		return true
	case errors.Is(err, ErrOIDCUnknownProvider):
		writeError(w, http.StatusNotFound, "not_found")
	case errors.Is(err, ErrOIDCBusy):
		w.Header().Set("Retry-After", "30")
		writeError(w, http.StatusServiceUnavailable, "busy")
	case errors.Is(err, ErrOIDCSetupRequired):
		writeError(w, http.StatusConflict, OIDCErrSetupRequired)
	case errors.Is(err, ErrUnauthenticated):
		writeError(w, http.StatusUnauthorized, "unauthenticated")
	case isUnavailable(err):
		writeError(w, http.StatusServiceUnavailable, "unavailable")
	default:
		writeError(w, http.StatusInternalServerError, "internal")
	}
	return false
}

// redirectError sends the browser back to the page that started the flow with
// a stable code. A link returns to /settings, a sign-in to /.
func (rt *OIDCRoutes) redirectError(w http.ResponseWriter, r *http.Request, purpose string, err error) {
	code := OIDCErrSigninFailed
	var cbErr *OIDCCallbackError
	switch {
	case errors.As(err, &cbErr):
		code = cbErr.Code
	case isUnavailable(err):
		code = OIDCErrUnavailable
	}
	target := "/"
	if purpose == "link" {
		target = "/settings"
	}
	http.Redirect(w, r, target+"?oidc_error="+url.QueryEscape(code), http.StatusSeeOther)
}

// setBinding stores the binding cookie for the flow. It expires with the flow.
func (rt *OIDCRoutes) setBinding(w http.ResponseWriter, res StartResult) {
	http.SetCookie(w, &http.Cookie{
		Name: OIDCBindingCookieName, Value: res.BindingToken, Path: oidcCallbackPrefix,
		Expires: res.ExpiresAt, MaxAge: int(OIDCStateTTL / time.Second),
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
}

func (rt *OIDCRoutes) clearBinding(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: OIDCBindingCookieName, Value: "", Path: oidcCallbackPrefix, MaxAge: -1,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
}

func isUnavailable(err error) bool {
	return errors.Is(err, oidclogin.ErrUnavailable)
}
