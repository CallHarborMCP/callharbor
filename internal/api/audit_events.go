package api

import (
	"net/http"
	"strconv"

	"github.com/CallHarborMCP/callharbor/internal/service"
)

// getAuditEvents serves GET /api/v1/audit-events to an administrator. Filters
// are validated here for shape and in the service for meaning. A non-admin gets
// 403 and a denied audit row.
func (h *Handler) getAuditEvents(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.adminActor(w, r, false)
	if !ok {
		return
	}
	q := r.URL.Query()
	in := service.ListAuditEventsInput{
		ActorUserID:  q.Get("actor_user_id"),
		TargetUserID: q.Get("target_user_id"),
		Action:       q.Get("action"),
		Outcome:      q.Get("outcome"),
		Since:        q.Get("since"),
		Until:        q.Get("until"),
		Cursor:       q.Get("cursor"),
	}
	if q.Has("limit") {
		n, err := strconv.Atoi(q.Get("limit"))
		if err != nil || n < service.MinLimit {
			h.fail(w, service.AsErrorWith(service.CodeInvalidInput, "limit must be an integer from 1 to 100"))
			return
		}
		in.Limit = n
	}
	res, err := h.svc.ListAuditEvents(r.Context(), actor, in)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
