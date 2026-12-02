package api

import (
	"net/http"
)

// revokeUserSessions serves POST /api/v1/users/{user_id}/sessions/revoke. It
// needs an administrator and the CSRF token. The service writes the audit row
// in the same transaction as the revocation.
func (h *Handler) revokeUserSessions(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.adminActor(w, r, true)
	if !ok {
		return
	}
	res, err := h.svc.RevokeUserSessions(r.Context(), actor, r.PathValue("user_id"))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
