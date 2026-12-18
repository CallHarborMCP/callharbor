package aiprofile

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/identity"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// Audit actions for refused reads of the admin settings. A refused read is
// audited as a denied row, as audit.read and diagnostics.read are.
const (
	actionInstallationDefaultRead = "ai_profile_default.read"
	actionEndpointPolicyRead      = "ai_endpoint_policy.read"
)

// msgAdminOnly is returned when a route needs an administrator session.
const msgAdminOnly = "Only an administrator can do that."

// msgDefaultInvalid is returned when the installation default names a profile
// that is unknown or not owned by an active administrator.
const msgDefaultInvalid = "The default AI profile must be one of the profiles an active administrator owns."

// msgEndpointPolicyInvalid is returned for an unknown private endpoint access value.
const msgEndpointPolicyInvalid = "Private endpoint access must be administrators or all_users."

// maxAdminBodyBytes bounds the small admin settings bodies.
const maxAdminBodyBytes = 4 << 10

// adminSession resolves the session and checks the administrator role. A write
// (mutating) also checks CSRF. It writes the error envelope and returns false on
// failure. A refused caller is audited as a denied row under action, for reads
// and writes alike, consistent with audit.read and diagnostics.read. An
// unauthenticated request is not audited, since it has no actor.
func (h *Handler) adminSession(w http.ResponseWriter, r *http.Request, action, resourceType string, mutating bool) (*identity.Principal, bool) {
	var p *identity.Principal
	var ok bool
	if mutating {
		p, ok = h.authenticateMutating(w, r)
	} else {
		p, ok = h.authenticate(w, r)
	}
	if !ok {
		return nil, false
	}
	if p.User.Role != identity.RoleAdmin {
		auditDenied(r.Context(), h.store, h.now, p, action, resourceType, "", "")
		writeError(w, http.StatusForbidden, "forbidden", msgAdminOnly)
		return nil, false
	}
	return p, true
}

// auditDenied records a refused AI route as one denied audit row. Every AI
// route that refuses a caller calls this, so the action, role and fields come
// from the same place. The actor role is the caller's real role, never a fixed
// value. The resource id is a fixed key or an id the caller named that passed
// the id pattern. A denied row is written only for a signed-in caller; an
// unauthenticated request has no actor.
//
// targetUserID is set only when that user exists. audit_events.target_user_id
// references users, so an unknown id would fail the insert and lose the row. An
// unknown id is left out of the row, as service.auditUserSessions does.
func auditDenied(ctx context.Context, store interface {
	InsertAudit(context.Context, storage.AuditEvent) error
	GetUserByID(context.Context, string) (storage.User, error)
}, now func() time.Time, p *identity.Principal, action, resourceType, resourceID, targetUserID string) {
	if p == nil || p.User.ID == "" {
		return
	}
	if targetUserID != "" {
		if _, err := store.GetUserByID(ctx, targetUserID); err != nil {
			targetUserID = ""
		}
	}
	_ = store.InsertAudit(ctx, storage.AuditEvent{
		OccurredAt: now().UTC().Format(storage.TimeLayout), ActorUserID: p.User.ID, ActorRole: actorRole(p),
		TargetUserID: targetUserID, Action: action, ResourceType: resourceType, ResourceID: resourceID,
		Outcome: "denied", DetailJSON: "{}",
	})
}

// decodeAdminBody reads a strict JSON object into v. It writes the invalid_input
// envelope and returns false when the body is not a single JSON object.
func decodeAdminBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		writeError(w, http.StatusBadRequest, "invalid_input", msgUnsupportedMedia)
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxAdminBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil || dec.More() {
		writeError(w, http.StatusBadRequest, "invalid_input", msgInvalidBody)
		return false
	}
	return true
}

// installationDefaultBody is the PUT body. A null profile_id clears the default.
type installationDefaultBody struct {
	ProfileID *string `json:"profile_id"`
}

// installationDefaultView is the GET and PUT response.
type installationDefaultView struct {
	ProfileID *string `json:"profile_id"`
	UpdatedAt *string `json:"updated_at"`
}

func (h *Handler) getInstallationDefault(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.adminSession(w, r, actionInstallationDefaultRead, "ai_profile", false); !ok {
		return
	}
	def, err := h.store.GetInstallationAIDefault(r.Context())
	if err != nil {
		h.writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, defaultView(def))
}

func (h *Handler) setInstallationDefault(w http.ResponseWriter, r *http.Request) {
	const action, resourceType = "ai_profile.installation_default", "ai_profile"
	p, ok := h.adminSession(w, r, action, resourceType, true)
	if !ok {
		return
	}
	var body installationDefaultBody
	if !decodeAdminBody(w, r, &body) {
		auditDenied(r.Context(), h.store, h.now, p, action, resourceType, "", "")
		return
	}
	if body.ProfileID != nil && !validAIID(*body.ProfileID) {
		auditDenied(r.Context(), h.store, h.now, p, action, resourceType, "", "")
		writeError(w, http.StatusBadRequest, "invalid_input", msgDefaultInvalid)
		return
	}
	now := h.now().UTC().Format(storage.TimeLayout)
	audit := storage.AuditEvent{
		OccurredAt: now, ActorUserID: p.User.ID, ActorRole: "admin",
		Action: "ai_profile.installation_default", ResourceType: "ai_profile",
		Outcome: "success", DetailJSON: "{}",
	}
	if body.ProfileID != nil {
		audit.ResourceID = *body.ProfileID
	}
	err := h.store.SetInstallationAIDefault(r.Context(), body.ProfileID, now, audit)
	switch {
	case errors.Is(err, storage.ErrAIProfileNotFound), errors.Is(err, storage.ErrAIDefaultNotAdminOwned),
		errors.Is(err, storage.ErrAIProfileNotShareable):
		auditDenied(r.Context(), h.store, h.now, p, action, resourceType, "", "")
		writeError(w, http.StatusBadRequest, "invalid_input", msgDefaultInvalid)
		return
	case err != nil:
		h.writeStoreError(w, err)
		return
	}
	def, err := h.store.GetInstallationAIDefault(r.Context())
	if err != nil {
		h.writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, defaultView(def))
}

// defaultView renders the setting. An empty profile id is reported as null, so
// "no default" is explicit in the response.
func defaultView(def storage.InstallationAIDefault) installationDefaultView {
	var out installationDefaultView
	if def.ProfileID != "" {
		id := def.ProfileID
		out.ProfileID = &id
		updated := def.UpdatedAt
		out.UpdatedAt = &updated
	}
	return out
}

// endpointPolicyBody is the PUT body.
type endpointPolicyBody struct {
	Access string `json:"access"`
}

// endpointPolicyView is the GET and PUT response. allowed_networks lists the
// operator's allowlist prefixes. The UI and API can read them but never widen them.
type endpointPolicyView struct {
	Access          string   `json:"access"`
	AllowedNetworks []string `json:"allowed_networks"`
	UpdatedAt       *string  `json:"updated_at"`
	UpdatedBy       *string  `json:"updated_by"`
}

func (h *Handler) getEndpointPolicy(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.adminSession(w, r, actionEndpointPolicyRead, "ai_endpoint_policy", false); !ok {
		return
	}
	pol, err := h.store.GetAIEndpointPolicy(r.Context())
	if err != nil {
		h.writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, h.endpointPolicyView(pol))
}

func (h *Handler) setEndpointPolicy(w http.ResponseWriter, r *http.Request) {
	const action, resourceType = "ai_endpoint_policy.update", "ai_endpoint_policy"
	p, ok := h.adminSession(w, r, action, resourceType, true)
	if !ok {
		return
	}
	var body endpointPolicyBody
	if !decodeAdminBody(w, r, &body) {
		auditDenied(r.Context(), h.store, h.now, p, action, resourceType, storage.AIPrivateEndpointAccessKey, "")
		return
	}
	if body.Access != storage.AIPrivateAccessAdministrators && body.Access != storage.AIPrivateAccessAllUsers {
		auditDenied(r.Context(), h.store, h.now, p, action, resourceType, storage.AIPrivateEndpointAccessKey, "")
		writeError(w, http.StatusBadRequest, "invalid_input", msgEndpointPolicyInvalid)
		return
	}
	now := h.now().UTC().Format(storage.TimeLayout)
	audit := storage.AuditEvent{
		OccurredAt: now, ActorUserID: p.User.ID, ActorRole: "admin",
		Action: "ai_endpoint_policy.update", ResourceType: "ai_endpoint_policy",
		ResourceID: storage.AIPrivateEndpointAccessKey, Outcome: "success",
		DetailJSON: `{"access":"` + body.Access + `"}`,
	}
	if err := h.store.SetAIEndpointPolicy(r.Context(), body.Access, now, audit); err != nil {
		h.writeStoreError(w, err)
		return
	}
	pol, err := h.store.GetAIEndpointPolicy(r.Context())
	if err != nil {
		h.writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, h.endpointPolicyView(pol))
}

// endpointPolicyView builds the response, with the operator allowlist copied
// so a caller cannot change the stored slice.
func (h *Handler) endpointPolicyView(pol storage.AIEndpointPolicy) endpointPolicyView {
	nets := make([]string, len(h.allowedNetworks))
	copy(nets, h.allowedNetworks)
	out := endpointPolicyView{Access: pol.Access, AllowedNetworks: nets}
	if pol.UpdatedAt != "" {
		at := pol.UpdatedAt
		out.UpdatedAt = &at
	}
	if pol.UpdatedBy != "" {
		by := pol.UpdatedBy
		out.UpdatedBy = &by
	}
	return out
}

// WithAllowedNetworks sets the operator's private-network allowlist that the
// endpoint policy route reports. The values are the CALLHARBOR_AI_PRIVATE_NETWORKS
// entries. Reporting them does not change enforcement, which lives in the resolver.
func (h *Handler) WithAllowedNetworks(networks []string) *Handler {
	h.allowedNetworks = append([]string(nil), networks...)
	return h
}
