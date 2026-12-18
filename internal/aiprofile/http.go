package aiprofile

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/aivalidate"
	"github.com/CallHarborMCP/callharbor/internal/identity"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
	"github.com/CallHarborMCP/callharbor/internal/service"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

const maxBodyBytes = 32 << 10

// Store is the owner-scoped AI profile repository.
type Store interface {
	GrantStore
	ListUsableAIProfiles(ctx context.Context, userID string) ([]storage.UsableAIProfile, error)
	GetInstallationAIDefault(ctx context.Context) (storage.InstallationAIDefault, error)
	SetInstallationAIDefault(ctx context.Context, profileID *string, updatedAt string, audit storage.AuditEvent) error
	GetAIEndpointPolicy(ctx context.Context) (storage.AIEndpointPolicy, error)
	SetAIEndpointPolicy(ctx context.Context, access, updatedAt string, audit storage.AuditEvent) error
	CreateAIProfile(ctx context.Context, p storage.AIProfile) error
	GetAIProfile(ctx context.Context, ownerUserID, id string) (storage.AIProfile, error)
	ListAIProfiles(ctx context.Context, ownerUserID string) ([]storage.AIProfile, error)
	UpdateAIProfile(ctx context.Context, p storage.AIProfile) error
	SetDefaultAIProfile(ctx context.Context, ownerUserID, id string) error
	DeleteAIProfile(ctx context.Context, ownerUserID, id string) (string, error)
	SetAIConnectivity(ctx context.Context, ownerUserID, id, expectedUpdatedAt, status, reason, checkedAt string) error
	DeleteOwnedSecret(ctx context.Context, ownerUserID, id string) error
	InsertAudit(ctx context.Context, e storage.AuditEvent) error
}

// Secrets seals AI API keys. *secrets.Service satisfies it. A service without a
// master key returns secrets.ErrNoMasterKey from Put.
type Secrets interface {
	Put(ctx context.Context, owner, name, purpose string, plaintext []byte) (string, error)
}

// Validator runs the read-only connectivity probe. *aivalidate.Probe satisfies
// it.
type Validator interface {
	Check(ctx context.Context, owner, profileID string) (aivalidate.Result, error)
}

// Handler serves per-user AI profile routes. Every route is scoped to the
// signed-in owner; another user's profile is reported as not found.
type Handler struct {
	auth      *identity.Handler
	store     Store
	secrets   Secrets
	validator Validator
	now       func() time.Time
	newID     func() string
	inflight  *inflightSet
	logger    *slog.Logger
	// grants serves the owner grant routes. NewHandler wires it over the store.
	grants *GrantService
	// allowedNetworks reports the operator's private-network allowlist. It is
	// read-only here; enforcement lives in the resolver.
	allowedNetworks []string
	// chatgpt is the ChatGPT API base that a chatgpt profile endpoint must
	// name. Nil refuses every chatgpt profile.
	chatgpt *chatGPTEndpoint
}

// NewHandler builds the handler. A nil secrets value means no master key is
// configured: a write that carries a key then fails with secrets_unavailable.
// A nil validator makes the validate route answer validation_unavailable.
func NewHandler(auth *identity.Handler, store Store, secrets Secrets, validator Validator, now func() time.Time) *Handler {
	return &Handler{
		auth: auth, store: store, secrets: secrets, validator: validator,
		now: now, newID: newProfileID, inflight: newInflightSet(),
		grants: NewGrantService(store, now),
	}
}

// WithLogger sets the logger that receives the server-side cause of internal
// failures. nil logs nothing.
func (h *Handler) WithLogger(logger *slog.Logger) *Handler {
	h.logger = logger
	return h
}

// authenticate resolves the session and writes the v1 envelope on failure. The
// identity handler writes its own envelope, which carries no message, so the
// AI profile routes check the session here instead.
func (h *Handler) authenticate(w http.ResponseWriter, r *http.Request) (*identity.Principal, bool) {
	p, ok := h.auth.ResolveSession(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", msgUnauthenticated)
		return nil, false
	}
	return p, true
}

// authenticateMutating is authenticate plus the CSRF check for writes.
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

// Register mounts the profile routes on mux.
//
// /api/ai-profiles is the deprecated internal alias. It is served by the same
// handlers as RegisterV1 and returns the same v1 error envelope.
// profileID returns the profile id from whichever wildcard the route mounted:
// {id} on the legacy alias or {profile_id} on /api/v1. Both routes share the
// handlers, so one of the two is always set.
func profileID(r *http.Request) string {
	if id := r.PathValue("profile_id"); id != "" {
		return id
	}
	return r.PathValue("id")
}

func (h *Handler) Register(mux *http.ServeMux) {
	h.mount(mux, "/api/ai-profiles", "{id}")
}

// V1Handlers maps each v1 operation pattern ("METHOD /api/v1/...") to the
// profile handler that serves it. The api package mounts these, and its contract
// table must list the same patterns.
func (h *Handler) V1Handlers() map[string]http.HandlerFunc {
	base := "/api/v1/ai-profiles"
	id := base + "/{profile_id}"
	out := map[string]http.HandlerFunc{
		"GET " + base:                        h.list,
		"POST " + base:                       h.create,
		"GET " + id:                          h.get,
		"PUT " + id:                          h.update,
		"DELETE " + id:                       h.remove,
		"PUT " + id + "/default":             h.setDefault,
		"POST " + id + "/validate":           h.validate,
		"GET " + id + "/grants":              h.listGrants,
		"PUT " + id + "/grants/{user_id}":    h.grant,
		"DELETE " + id + "/grants/{user_id}": h.revoke,
	}
	for pattern, fn := range h.adminV1Handlers() {
		out[pattern] = fn
	}
	return out
}

// adminV1Handlers maps the administrator installation routes. V1Handlers
// includes them, so the api package mounts one map. Its contract table lists the
// same patterns.
func (h *Handler) adminV1Handlers() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		"GET /api/v1/admin/ai-profile-default": h.getInstallationDefault,
		"PUT /api/v1/admin/ai-profile-default": h.setInstallationDefault,
		"GET /api/v1/admin/ai-endpoint-policy": h.getEndpointPolicy,
		"PUT /api/v1/admin/ai-endpoint-policy": h.setEndpointPolicy,
	}
}

// mount registers the seven profile operations under base. param is the path
// wildcard name, so the handlers read it with profileID(r) or the v1 name.
func (h *Handler) mount(mux *http.ServeMux, base, param string) {
	id := "{" + strings.Trim(param, "{}") + "}"
	mux.HandleFunc("GET "+base, h.list)
	mux.HandleFunc("POST "+base, h.create)
	mux.HandleFunc("GET "+base+"/"+id, h.get)
	mux.HandleFunc("PUT "+base+"/"+id, h.update)
	mux.HandleFunc("DELETE "+base+"/"+id, h.remove)
	mux.HandleFunc("PUT "+base+"/"+id+"/default", h.setDefault)
	mux.HandleFunc("POST "+base+"/"+id+"/validate", h.validate)
}

// profileInput is the write body. Unknown fields are rejected.
//
// Optional fields keep "omitted" distinct from "explicit null":
//   - api_key: a string replaces the key. Omitted or empty keeps it.
//   - api_secret_id: a string binds an existing ai_api_key secret. An explicit
//     null clears the binding. Omitted keeps it.
//   - headers: an object replaces the set. Omitted keeps it.
//   - handshake_timeout_seconds: omitted on create means the default of 10.
//     Omitted on update keeps the stored value.
type profileInput struct {
	Name                    string          `json:"name"`
	Protocol                string          `json:"protocol"`
	EndpointURL             string          `json:"endpoint_url"`
	Model                   string          `json:"model"`
	Voice                   string          `json:"voice"`
	Instructions            string          `json:"instructions"`
	HandshakeTimeoutSeconds *int            `json:"handshake_timeout_seconds"`
	APIKey                  *string         `json:"api_key"`
	APISecretID             json.RawMessage `json:"api_secret_id"`
	Headers                 json.RawMessage `json:"headers"`
	// CredentialSource is "api_key" or "chatgpt". Omitted on create means
	// api_key; omitted on update keeps the stored value.
	CredentialSource *string `json:"credential_source"`
	// ModelSource is "manual" or "discovered". Omitted on create means manual;
	// omitted on update keeps the stored value.
	ModelSource *string `json:"model_source"`
}

// profileView is the AI profile response. It never carries a secret reference
// or a header value. It reports whether a key is bound and which headers exist.
type profileView struct {
	ID                      string   `json:"id"`
	Name                    string   `json:"name"`
	Protocol                string   `json:"protocol"`
	PrimaryTransport        string   `json:"primary_transport"`
	EndpointURL             string   `json:"endpoint_url"`
	Model                   string   `json:"model"`
	Voice                   string   `json:"voice"`
	Instructions            string   `json:"instructions"`
	HasAPIKey               bool     `json:"has_api_key"`
	HeaderNames             []string `json:"header_names"`
	HandshakeTimeoutSeconds int      `json:"handshake_timeout_seconds"`
	IsDefault               bool     `json:"is_default"`
	ConnectivityStatus      string   `json:"connectivity_status"`
	ConnectivityReason      string   `json:"connectivity_reason"`
	ConnectivityCheckedAt   *string  `json:"connectivity_checked_at"`
	CredentialSource        string   `json:"credential_source"`
	ModelSource             string   `json:"model_source"`
	CreatedAt               string   `json:"created_at"`
	UpdatedAt               string   `json:"updated_at"`
}

func view(p storage.AIProfile) profileView {
	names := make([]string, 0, len(p.Headers))
	for k := range p.Headers {
		names = append(names, k)
	}
	sort.Strings(names)
	var checked *string
	if p.ConnectivityCheckedAt != "" {
		c := p.ConnectivityCheckedAt
		checked = &c
	}
	return profileView{
		ID: p.ID, Name: p.Name, Protocol: string(p.Protocol), PrimaryTransport: "websocket",
		EndpointURL: p.EndpointURL, Model: p.Model, Voice: p.Voice, Instructions: p.Instructions,
		HasAPIKey: p.APISecretID != "", HeaderNames: names,
		HandshakeTimeoutSeconds: p.HandshakeTimeoutSeconds, IsDefault: p.IsDefault,
		ConnectivityStatus: p.ConnectivityStatus, ConnectivityReason: p.ConnectivityReason,
		ConnectivityCheckedAt: checked, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
		CredentialSource: orDefault(p.CredentialSource, storage.AICredentialAPIKey),
		ModelSource:      orDefault(p.ModelSource, storage.AIModelManual),
	}
}

// orDefault returns v, or def when v is empty.
func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// ownerListView is one owned profile in the list: the unchanged profile view
// plus the additive access value.
type ownerListView struct {
	profileView
	Access string `json:"access"`
}

// grantedListView is one profile shared with the caller. It carries only the
// non-secret fields. Endpoint, headers, instructions, key state and the owner's
// configuration are never included for a grantee.
type grantedListView struct {
	ID                    string  `json:"id"`
	Name                  string  `json:"name"`
	Protocol              string  `json:"protocol"`
	PrimaryTransport      string  `json:"primary_transport"`
	Model                 string  `json:"model"`
	Voice                 string  `json:"voice"`
	ConnectivityStatus    string  `json:"connectivity_status"`
	ConnectivityReason    string  `json:"connectivity_reason"`
	ConnectivityCheckedAt *string `json:"connectivity_checked_at"`
	IsInstallationDefault bool    `json:"is_installation_default"`
	Access                string  `json:"access"`
}

// list returns the profiles the caller may use: owned profiles, with the
// unchanged view plus access "owner", and profiles granted to the caller, with
// access "granted" and only non-secret fields.
func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	p, ok := h.authenticate(w, r)
	if !ok {
		return
	}
	usable, err := h.store.ListUsableAIProfiles(r.Context(), p.User.ID)
	if err != nil {
		service.LogCause(h.logger, "rest", service.InternalWithCause(err))
		writeError(w, http.StatusInternalServerError, "internal", msgInternal)
		return
	}
	def, err := h.store.GetInstallationAIDefault(r.Context())
	if err != nil {
		service.LogCause(h.logger, "rest", service.InternalWithCause(err))
		writeError(w, http.StatusInternalServerError, "internal", msgInternal)
		return
	}
	out := make([]any, 0, len(usable))
	for _, u := range usable {
		if u.Access == storage.AIAccessOwner {
			out = append(out, ownerListView{profileView: view(u.AIProfile), Access: storage.AIAccessOwner})
			continue
		}
		out = append(out, grantedView(u.AIProfile, def.ProfileID == u.ID))
	}
	writeJSON(w, http.StatusOK, map[string]any{"profiles": out})
}

// grantedView maps a granted profile to the grantee view. The secret reference
// and endpoint are dropped by construction, since the struct has no such field.
func grantedView(p storage.AIProfile, isDefault bool) grantedListView {
	var checked *string
	if p.ConnectivityCheckedAt != "" {
		c := p.ConnectivityCheckedAt
		checked = &c
	}
	return grantedListView{
		ID: p.ID, Name: p.Name, Protocol: string(p.Protocol), PrimaryTransport: "websocket",
		Model: p.Model, Voice: p.Voice,
		ConnectivityStatus: p.ConnectivityStatus, ConnectivityReason: p.ConnectivityReason,
		ConnectivityCheckedAt: checked, IsInstallationDefault: isDefault,
		Access: storage.AIAccessGranted,
	}
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	p, ok := h.authenticate(w, r)
	if !ok {
		return
	}
	prof, err := h.store.GetAIProfile(r.Context(), p.User.ID, profileID(r))
	if err != nil {
		h.writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view(prof))
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	p, ok := h.authenticateMutating(w, r)
	if !ok {
		return
	}
	in, ok := decode(w, r)
	if !ok {
		return
	}
	id := h.newID()
	now := h.timestamp()
	prof, written, ok := h.build(w, r, in, p.User.ID, id, storage.AIProfile{}, true)
	if !ok {
		return
	}
	prof.CreatedAt, prof.UpdatedAt = now, now
	if err := h.store.CreateAIProfile(r.Context(), prof); err != nil {
		// Only a key this request wrote is removed. A key the caller bound is
		// never touched here.
		h.dropKey(r.Context(), p.User.ID, written)
		h.writeStoreError(w, err)
		return
	}
	h.audit(r.Context(), p, "ai_profile.create", id, "success")
	// Respond with the stored row. Storage decides is_default and resets
	// connectivity, so the in-memory struct is not what the caller should see.
	stored, err := h.store.GetAIProfile(r.Context(), p.User.ID, id)
	if err != nil {
		h.writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, view(stored))
}

func (h *Handler) update(w http.ResponseWriter, r *http.Request) {
	p, ok := h.authenticateMutating(w, r)
	if !ok {
		return
	}
	in, ok := decode(w, r)
	if !ok {
		return
	}
	id := profileID(r)
	existing, err := h.store.GetAIProfile(r.Context(), p.User.ID, id)
	if err != nil {
		h.writeStoreError(w, err)
		return
	}
	prof, written, ok := h.build(w, r, in, p.User.ID, id, existing, false)
	if !ok {
		return
	}
	prof.CreatedAt = existing.CreatedAt
	prof.UpdatedAt = h.advance(existing.UpdatedAt)
	if err := h.store.UpdateAIProfile(r.Context(), prof); err != nil {
		h.dropKey(r.Context(), p.User.ID, written)
		h.writeStoreError(w, err)
		return
	}
	// The key this update replaced or cleared is unreferenced now. Remove it only
	// when the profile routes sealed it. A key the caller bound through
	// api_secret_id is theirs and stays. Storage keeps a key that something else
	// still points at.
	if existing.APIKeyOwned && existing.APISecretID != "" && existing.APISecretID != prof.APISecretID {
		h.dropKey(r.Context(), p.User.ID, existing.APISecretID)
	}
	h.audit(r.Context(), p, "ai_profile.update", id, "success")
	// Respond with the stored row: storage resets connectivity on every edit.
	stored, err := h.store.GetAIProfile(r.Context(), p.User.ID, id)
	if err != nil {
		h.writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view(stored))
}

func (h *Handler) remove(w http.ResponseWriter, r *http.Request) {
	p, ok := h.authenticateMutating(w, r)
	if !ok {
		return
	}
	id := profileID(r)
	if _, err := h.store.DeleteAIProfile(r.Context(), p.User.ID, id); err != nil {
		if errors.Is(err, storage.ErrAIProfileInUse) {
			h.audit(r.Context(), p, "ai_profile.delete", id, "denied")
		}
		h.writeStoreError(w, err)
		return
	}
	h.audit(r.Context(), p, "ai_profile.delete", id, "success")
	w.WriteHeader(http.StatusNoContent)
}

// listGrants returns the grants on a profile the caller owns. A non-admin gets
// 403 and another owner's profile gets 404, as the telephony routes do.
func (h *Handler) listGrants(w http.ResponseWriter, r *http.Request) {
	p, ok := h.authenticate(w, r)
	if !ok {
		return
	}
	grants, err := h.grants.ListGrants(r.Context(), p, profileID(r))
	if err != nil {
		h.writeGrantError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"grants": grants})
}

// grant gives a user use of a profile the caller owns. It answers 204.
func (h *Handler) grant(w http.ResponseWriter, r *http.Request) {
	p, ok := h.authenticateMutating(w, r)
	if !ok {
		return
	}
	if _, err := h.grants.Grant(r.Context(), p, profileID(r), r.PathValue("user_id")); err != nil {
		h.writeGrantError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// revoke removes a grant on a profile the caller owns. It answers 204.
func (h *Handler) revoke(w http.ResponseWriter, r *http.Request) {
	p, ok := h.authenticateMutating(w, r)
	if !ok {
		return
	}
	if err := h.grants.Revoke(r.Context(), p, profileID(r), r.PathValue("user_id")); err != nil {
		h.writeGrantError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) setDefault(w http.ResponseWriter, r *http.Request) {
	p, ok := h.authenticateMutating(w, r)
	if !ok {
		return
	}
	id := profileID(r)
	if err := h.store.SetDefaultAIProfile(r.Context(), p.User.ID, id); err != nil {
		h.writeStoreError(w, err)
		return
	}
	prof, err := h.store.GetAIProfile(r.Context(), p.User.ID, id)
	if err != nil {
		h.writeStoreError(w, err)
		return
	}
	h.audit(r.Context(), p, "ai_profile.default", id, "success")
	writeJSON(w, http.StatusOK, view(prof))
}

// validateResponse is the POST validate response. It carries no endpoint, key
// or provider text.
type validateResponse struct {
	ProfileID          string `json:"profile_id"`
	ConnectivityStatus string `json:"connectivity_status"`
	ConnectivityReason string `json:"connectivity_reason"`
	CheckedAt          string `json:"checked_at"`
}

func (h *Handler) validate(w http.ResponseWriter, r *http.Request) {
	p, ok := h.authenticateMutating(w, r)
	if !ok {
		return
	}
	id := profileID(r)
	if h.validator == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", msgValidationDisabled)
		return
	}
	// One validation per owner at a time. A second request while one runs gets
	// 429 rate_limited, so a burst cannot open many provider sockets.
	release, ok, installationFull := h.inflight.tryAcquire(p.User.ID)
	if !ok {
		// The refusal is either this owner's running validation or the
		// installation cap. Each gets its own message.
		msg := msgValidationRunning
		if installationFull {
			msg = msgInstallationBusy
		}
		writeError(w, http.StatusTooManyRequests, "rate_limited", msg)
		return
	}
	defer release()

	before, err := h.store.GetAIProfile(r.Context(), p.User.ID, id)
	if err != nil {
		h.writeStoreError(w, err)
		return
	}
	res, err := h.validator.Check(r.Context(), p.User.ID, id)
	if err != nil {
		h.writeStoreError(w, err)
		return
	}
	checked := h.timestamp()
	if err := h.store.SetAIConnectivity(r.Context(), p.User.ID, id, before.UpdatedAt, res.Status, res.Reason, checked); err != nil {
		if errors.Is(err, storage.ErrAIProfileChanged) {
			// The profile was edited during the probe. The stale result is not
			// stored, and the caller is told to re-run validation.
			// Same outcome and fixed detail as telephonyprofile's race audit.
			h.auditDetail(r.Context(), p, "ai_profile.validate", id, "failed", raceAuditDetail)
			writeError(w, http.StatusConflict, "conflict", msgStaleEdit)
			return
		}
		h.writeStoreError(w, err)
		return
	}
	outcome := "success"
	if res.Status == aivalidate.StatusFailed {
		outcome = "failed"
	}
	if res.CloseUnconfirmed && h.logger != nil {
		// The handshake passed. Only the provider's close acknowledgement is
		// missing. The log carries the profile id and no provider text.
		h.logger.Warn("ai profile validation: provider did not acknowledge session close", "profile_id", id)
	}
	h.audit(r.Context(), p, "ai_profile.validate", id, outcome)
	writeJSON(w, http.StatusOK, validateResponse{
		ProfileID: id, ConnectivityStatus: res.Status, ConnectivityReason: res.Reason, CheckedAt: checked,
	})
}

// build turns a write body into a profile for owner. prev is the stored profile
// on update and the zero value on create. It resolves the key and headers
// under the PUT rules. It returns the id of a key this call wrote, so the
// caller can remove it if the profile write fails. On failure the response is
// already written and ok is false.
func (h *Handler) build(w http.ResponseWriter, r *http.Request, in profileInput, owner, id string, prev storage.AIProfile, creating bool) (prof storage.AIProfile, written string, ok bool) {
	prof = storage.AIProfile{
		ID:                      id,
		OwnerUserID:             owner,
		Name:                    strings.TrimSpace(in.Name),
		Protocol:                storage.AIProtocol(in.Protocol),
		EndpointURL:             strings.TrimSpace(in.EndpointURL),
		Model:                   strings.TrimSpace(in.Model),
		Voice:                   strings.TrimSpace(in.Voice),
		Instructions:            in.Instructions,
		HandshakeTimeoutSeconds: prev.HandshakeTimeoutSeconds,
		IsDefault:               prev.IsDefault,
		ConnectivityStatus:      prev.ConnectivityStatus,
	}
	// Omitted keeps the stored value on update and takes the default of 10 on
	// create. An explicit value, including 0, is range-checked and never replaced.
	if in.HandshakeTimeoutSeconds != nil {
		prof.HandshakeTimeoutSeconds = *in.HandshakeTimeoutSeconds
	} else if creating {
		prof.HandshakeTimeoutSeconds = 10
	}
	if prof.HandshakeTimeoutSeconds < realtimeMinHandshake || prof.HandshakeTimeoutSeconds > realtimeMaxHandshake {
		writeError(w, http.StatusBadRequest, "invalid_input", msgInvalidInput)
		return prof, "", false
	}

	// Headers: omitted keeps the stored set; an object replaces it. Values are
	// stored but never returned.
	prof.Headers = prev.Headers
	if len(in.Headers) > 0 {
		var hdrs map[string]string
		if err := json.Unmarshal(in.Headers, &hdrs); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_input", msgInvalidInput)
			return prof, "", false
		}
		prof.Headers = hdrs
	}

	// The credential source. Omitted keeps the stored source on update and means
	// api_key on create. A chatgpt profile has its own rules and no key slot.
	prof.CredentialSource = storage.AICredentialAPIKey
	prof.ModelSource = storage.AIModelManual
	if !creating {
		prof.CredentialSource = orDefault(prev.CredentialSource, storage.AICredentialAPIKey)
		prof.ModelSource = orDefault(prev.ModelSource, storage.AIModelManual)
	}
	if in.CredentialSource != nil {
		prof.CredentialSource = *in.CredentialSource
	}
	if in.ModelSource != nil {
		prof.ModelSource = *in.ModelSource
	}
	if prof.CredentialSource == storage.AICredentialChatGPT {
		if !h.buildChatGPT(w, in, &prof) {
			return prof, "", false
		}
		return prof, "", true
	}

	// Key binding. Omitted keeps the stored binding. An explicit null clears it.
	// A string binds an existing ai_api_key secret owned by this user.
	prof.APISecretID = prev.APISecretID
	prof.APIKeyOwned = prev.APIKeyOwned
	if len(in.APISecretID) > 0 {
		if string(in.APISecretID) == "null" {
			prof.APISecretID = ""
			prof.APIKeyOwned = false
		} else {
			var sid string
			if err := json.Unmarshal(in.APISecretID, &sid); err != nil {
				writeError(w, http.StatusBadRequest, "invalid_input", msgInvalidInput)
				return prof, "", false
			}
			// An explicit binding is the caller's own secret. It is never owned.
			prof.APISecretID = sid
			prof.APIKeyOwned = false
		}
	}

	// A plaintext api_key replaces the binding. It is sealed as a new ai_api_key
	// secret, and that secret is the only one this request writes.
	if in.APIKey != nil && *in.APIKey != "" {
		if h.secrets == nil {
			writeError(w, http.StatusServiceUnavailable, "unavailable", msgSecretsUnavailable)
			return prof, "", false
		}
		// Each write gets a fresh secret name. Secret names are unique per
		// owner, and an update can write a second key while the first still
		// exists until the profile write succeeds.
		sid, err := h.secrets.Put(r.Context(), owner, "ai-key-"+h.newID(), secrets.PurposeAIAPIKey, []byte(*in.APIKey))
		if err != nil {
			switch {
			case errors.Is(err, secrets.ErrNoMasterKey):
				writeError(w, http.StatusServiceUnavailable, "unavailable", msgSecretsUnavailable)
			case errors.Is(err, secrets.ErrInvalidSecret):
				writeError(w, http.StatusBadRequest, "invalid_input", msgInvalidInput)
			default:
				// A storage or sealing failure is the server's fault. Log the
				// cause, and send only the fixed message.
				service.LogCause(h.logger, "rest", service.InternalWithCause(err))
				writeError(w, http.StatusInternalServerError, "internal", msgInternal)
			}
			return prof, "", false
		}
		prof.APISecretID = sid
		prof.APIKeyOwned = true
		written = sid
	}
	return prof, written, true
}

// dropKey removes a key a request wrote when the profile write did not keep
// it. Storage keeps a key that a profile still references, so a failure here
// is not reported to the caller.
func (h *Handler) dropKey(ctx context.Context, owner, id string) {
	if id == "" {
		return
	}
	_ = h.store.DeleteOwnedSecret(ctx, owner, id)
}

// raceAuditDetail is the fixed audit detail for a validation that lost a race.
// It matches telephonyprofile's race detail.
const raceAuditDetail = `{"reason":"changed_during_validation"}`

// audit records one AI profile action. The detail is always empty: no key,
// header, endpoint or provider text reaches the audit log.
func (h *Handler) audit(ctx context.Context, p *identity.Principal, action, profileID, outcome string) {
	h.auditDetail(ctx, p, action, profileID, outcome, "{}")
}

// auditDetail is audit with a caller-chosen detail. Only fixed JSON constants
// are passed here, never user or provider text.
func (h *Handler) auditDetail(ctx context.Context, p *identity.Principal, action, profileID, outcome, detail string) {
	role := "user"
	if p.User.Role == identity.RoleAdmin {
		role = "admin"
	}
	_ = h.store.InsertAudit(ctx, storage.AuditEvent{
		OccurredAt: h.timestamp(), ActorUserID: p.User.ID, ActorRole: role, TargetUserID: p.User.ID,
		Action: action, ResourceType: "ai_profile", ResourceID: profileID, Outcome: outcome, DetailJSON: detail,
	})
}

func (h *Handler) timestamp() string {
	return h.now().UTC().Format("2006-01-02T15:04:05.000Z")
}

// advance returns the clock's timestamp, moved forward when it is not later than
// prev. updated_at is the optimistic-concurrency token for connectivity writes.
// Two writes inside one clock tick would otherwise share a token, and a probe
// that began before the second write would wrongly still match. The result is
// always strictly after prev, even when the clock is coarse or fixed.
func (h *Handler) advance(prev string) string {
	cur := h.now().UTC()
	if old, err := time.Parse("2006-01-02T15:04:05.000Z", prev); err == nil && !cur.After(old) {
		cur = old.Add(time.Millisecond)
	}
	return cur.Format("2006-01-02T15:04:05.000Z")
}

// newProfileID returns "ai_" plus 16 random bytes in base64url. The id is
// server-generated, so a client never chooses it.
func newProfileID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return "ai_" + base64.RawURLEncoding.EncodeToString(b[:])
}

const (
	realtimeMinHandshake = 2
	realtimeMaxHandshake = 30
)

func decode(w http.ResponseWriter, r *http.Request) (profileInput, bool) {
	var in profileInput
	// A non-JSON body is 400 invalid_input, the same as telephony. No v1 route
	// documents 415.
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		writeError(w, http.StatusBadRequest, "invalid_input", msgUnsupportedMedia)
		return in, false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_input", msgInvalidBody)
		return in, false
	}
	return in, true
}

func (h *Handler) writeStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, storage.ErrAIProfileNotFound), errors.Is(err, aivalidate.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", msgNotFound)
	case errors.Is(err, storage.ErrAIProfileConflict):
		writeError(w, http.StatusConflict, "conflict", msgNameTaken)
	case errors.Is(err, storage.ErrAIProfileInUse):
		writeError(w, http.StatusConflict, "conflict", msgInUse)
	case errors.Is(err, storage.ErrAIProfileChanged):
		writeError(w, http.StatusConflict, "conflict", msgStaleEdit)
	case errors.Is(err, storage.ErrAIProfileShared):
		writeError(w, http.StatusConflict, "conflict", msgChatGPTShared)
	case errors.Is(err, storage.ErrAIProfileNotShareable):
		writeError(w, http.StatusBadRequest, "invalid_input", msgInvalidInput)
	case errors.Is(err, storage.ErrInvalidAIProfile):
		writeError(w, http.StatusBadRequest, "invalid_input", msgInvalidInput)
	default:
		service.LogCause(h.logger, "rest", service.InternalWithCause(err))
		writeError(w, http.StatusInternalServerError, "internal", msgInternal)
	}
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// Error messages are fixed English strings keyed by the specific case, not by
// the enum code, because several cases share one code (for example conflict).
// A message never echoes input, provider text or a secret.
const (
	msgUnauthenticated    = "Sign in to continue."
	msgCSRF               = "Your session changed. Reload the page and try again."
	msgNotFound           = "The AI profile was not found."
	msgNameTaken          = "A profile with this name already exists."
	msgStaleEdit          = "The profile changed while it was being validated. Validate it again."
	msgInUse              = "This profile is used by existing calls and cannot be deleted."
	msgChatGPTShared      = "This profile is shared or is the installation default. Remove its grants and the default before it uses ChatGPT."
	msgInstallationBusy   = "The server is busy checking connections. Try again shortly."
	msgValidationRunning  = "A validation is already running. Wait for it to finish, then try again."
	msgSecretsUnavailable = "The server cannot store API keys right now. Ask the administrator to check the master key."
	msgValidationDisabled = "Validation is not available on this server."
	msgInvalidBody        = "The request body is not valid JSON for this route."
	msgUnsupportedMedia   = "The request must be sent as application/json."
	msgInvalidInput       = "The AI profile is not valid. Check the fields and try again."
	msgInternal           = "The request could not be completed. Try again later."
	msgForbidden          = "Only an administrator who owns this profile can do that."
)

// writeError writes the v1 error envelope {error:{code,message}}. The code is
// one of the ErrorCode enum values. The message is fixed for the case.
func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": msg}})
}

// maxInstallationValidations bounds validations running at once across the
// whole installation. Each one opens provider sockets, so the cap is global,
// not per owner.
const maxInstallationValidations = 8

// inflightSet allows one validation per owner at a time and at most
// maxInstallationValidations in total.
type inflightSet struct {
	mu    sync.Mutex
	busy  map[string]bool
	count int
}

func newInflightSet() *inflightSet {
	return &inflightSet{busy: map[string]bool{}}
}

// acquire reserves the owner's slot. It returns false when the owner already
// has one running or the installation is at its cap. The returned func releases
// the slot.
func (s *inflightSet) acquire(owner string) (func(), bool) {
	release, ok, _ := s.tryAcquire(owner)
	return release, ok
}

// tryAcquire is acquire that also reports, under the same lock, whether a
// refusal came from the installation-wide cap rather than the owner's slot.
func (s *inflightSet) tryAcquire(owner string) (release func(), ok bool, installationFull bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.count >= maxInstallationValidations {
		return nil, false, true
	}
	if s.busy[owner] {
		return nil, false, false
	}
	s.busy[owner] = true
	s.count++
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.busy[owner] {
			delete(s.busy, owner)
			s.count--
		}
	}, true, false
}
