package api

import (
	"net/http"

	"github.com/CallHarborMCP/callharbor/internal/service"
)

// Administrator content access. Each route is GET only, requires an
// administrator session, and needs a reason query parameter. The response
// bodies and query parameters are the owner endpoints'. The service records the
// access before it reads, so a missing or refused reason returns invalid_input
// or forbidden with no data.

// adminContentReason reads the required reason query parameter. The service
// validates its length and content, so this only enforces presence.
func adminContentReason(r *http.Request) string {
	return r.URL.Query().Get("reason")
}

// adminContentActor resolves the administrator session for a GET. A session
// without the admin role still gets an actor, so the service can refuse it and
// write the denied row.
func (h *Handler) adminContentActor(w http.ResponseWriter, r *http.Request) (service.Actor, bool) {
	return h.adminActor(w, r, false)
}

// getAdminUserCalls serves one page of a user's calls to an administrator.
func (h *Handler) getAdminUserCalls(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.adminContentActor(w, r)
	if !ok {
		return
	}
	in, err := listCallsInput(r)
	if err != nil {
		h.fail(w, err)
		return
	}
	res, err := h.svc.AdminListUserCalls(r.Context(), actor, r.PathValue("user_id"), adminContentReason(r), in)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// getAdminCall serves one call to an administrator.
func (h *Handler) getAdminCall(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.adminContentActor(w, r)
	if !ok {
		return
	}
	res, err := h.svc.AdminGetCall(r.Context(), actor, r.PathValue("call_id"), adminContentReason(r))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// getAdminCallBrief serves a call's brief to an administrator.
func (h *Handler) getAdminCallBrief(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.adminContentActor(w, r)
	if !ok {
		return
	}
	res, err := h.svc.AdminGetCallBrief(r.Context(), actor, r.PathValue("call_id"), adminContentReason(r))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// getAdminCallEvents serves one page of a call's event timeline to an
// administrator.
func (h *Handler) getAdminCallEvents(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.adminContentActor(w, r)
	if !ok {
		return
	}
	in := service.GetCallEventsInput{Cursor: r.URL.Query().Get("cursor")}
	res, err := h.svc.AdminGetCallEvents(r.Context(), actor, r.PathValue("call_id"), adminContentReason(r), in)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// getAdminCallTranscript serves one page of a call's transcript to an
// administrator.
func (h *Handler) getAdminCallTranscript(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.adminContentActor(w, r)
	if !ok {
		return
	}
	in := service.GetTranscriptInput{Cursor: r.URL.Query().Get("cursor")}
	res, err := h.svc.AdminGetTranscript(r.Context(), actor, r.PathValue("call_id"), adminContentReason(r), in)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// getAdminCallRecording serves a call's recording metadata to an administrator.
func (h *Handler) getAdminCallRecording(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.adminContentActor(w, r)
	if !ok {
		return
	}
	res, err := h.svc.AdminGetRecording(r.Context(), actor, r.PathValue("call_id"), adminContentReason(r))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// getAdminCallRecordingAudio streams a call's WAV audio to an administrator.
// The Range handling and headers are the owner endpoint's; only the actor and
// the service call differ.
func (h *Handler) getAdminCallRecordingAudio(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.adminContentActor(w, r)
	if !ok {
		return
	}
	h.serveRecordingAudio(w, r, func(rangeHeader string) (service.RecordingAudio, error) {
		return h.svc.AdminOpenRecordingAudio(r.Context(), actor, r.PathValue("call_id"), adminContentReason(r), rangeHeader)
	})
}
