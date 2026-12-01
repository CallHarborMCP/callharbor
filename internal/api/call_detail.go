package api

import (
	"net/http"

	"github.com/CallHarborMCP/callharbor/internal/service"
)

// getCallBrief serves the call's brief. A purged brief is a 200 with
// available false; a foreign or missing call is a 404 not_found.
func (h *Handler) getCallBrief(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.actor(w, r)
	if !ok {
		return
	}
	res, err := h.svc.GetCallBrief(r.Context(), actor, r.PathValue("call_id"))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// getCallEvents serves one page of the call's sanitized event timeline. The
// cursor is opaque and bounded by the service.
func (h *Handler) getCallEvents(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.actor(w, r)
	if !ok {
		return
	}
	in := service.GetCallEventsInput{CallID: r.PathValue("call_id"), Cursor: r.URL.Query().Get("cursor")}
	res, err := h.svc.GetCallEvents(r.Context(), actor, in)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
