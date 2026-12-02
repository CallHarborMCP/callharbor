package api

import (
	"net/http"
)

// getCallPolicyDefaults serves GET /api/v1/admin/call-policy-defaults to an
// administrator. A non-admin session gets 403 and a denied audit row.
func (h *Handler) getCallPolicyDefaults(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.adminActor(w, r, false)
	if !ok {
		return
	}
	view, err := h.svc.GetCallPolicyDefaults(r.Context(), actor)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// putCallPolicyDefaults serves PUT /api/v1/admin/call-policy-defaults. It needs
// the CSRF token, an administrator, and the same strict body as the per-user
// policy. The write is audited in the same transaction.
func (h *Handler) putCallPolicyDefaults(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.adminActor(w, r, true)
	if !ok {
		return
	}
	in, refusal := decodeCallPolicy(w, r)
	if refusal != nil {
		h.fail(w, h.svc.RefuseCallPolicyDefaultsWrite(r.Context(), actor, refusal))
		return
	}
	view, err := h.svc.PutCallPolicyDefaults(r.Context(), actor, in)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}
