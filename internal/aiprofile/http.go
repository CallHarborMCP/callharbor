package aiprofile

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/aivalidate"
	"github.com/CallHarborMCP/callharbor/internal/identity"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

const maxBodyBytes = 32 << 10

// Store is the owner-scoped AI profile repository.
type Store interface {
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
}

// NewHandler builds the handler. A nil secrets value means no master key is
// configured: a write that carries a key then fails with secrets_unavailable.
// A nil validator makes the validate route answer validation_unavailable.
func NewHandler(auth *identity.Handler, store Store, secrets Secrets, validator Validator, now func() time.Time) *Handler {
	return &Handler{
		auth: auth, store: store, secrets: secrets, validator: validator,
		now: now, newID: newProfileID, inflight: newInflightSet(),
	}
}

// Register mounts the profile routes on mux.
func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/ai-profiles", h.list)
	mux.HandleFunc("POST /api/ai-profiles", h.create)
	mux.HandleFunc("GET /api/ai-profiles/{id}", h.get)
	mux.HandleFunc("PUT /api/ai-profiles/{id}", h.update)
	mux.HandleFunc("DELETE /api/ai-profiles/{id}", h.remove)
	mux.HandleFunc("PUT /api/ai-profiles/{id}/default", h.setDefault)
	mux.HandleFunc("POST /api/ai-profiles/{id}/validate", h.validate)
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
	}
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	p, ok := h.auth.Authenticate(w, r)
	if !ok {
		return
	}
	profiles, err := h.store.ListAIProfiles(r.Context(), p.User.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal")
		return
	}
	out := make([]profileView, 0, len(profiles))
	for _, prof := range profiles {
		out = append(out, view(prof))
	}
	writeJSON(w, http.StatusOK, map[string]any{"profiles": out})
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	p, ok := h.auth.Authenticate(w, r)
	if !ok {
		return
	}
	prof, err := h.store.GetAIProfile(r.Context(), p.User.ID, r.PathValue("id"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view(prof))
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	p, ok := h.auth.AuthenticateMutating(w, r)
	if !ok {
		return
	}
	in, ok := decode(w, r)
	if !ok {
		return
	}
	id := h.newID()
	now := h.timestamp()
	prof, written, ok := h.build(w, r, in, p.User.ID, id, storage.AIProfile{})
	if !ok {
		return
	}
	prof.CreatedAt, prof.UpdatedAt = now, now
	if err := h.store.CreateAIProfile(r.Context(), prof); err != nil {
		// Only a key this request wrote is removed. A key the caller bound is
		// never touched here.
		h.dropKey(r.Context(), p.User.ID, written)
		writeStoreError(w, err)
		return
	}
	h.audit(r.Context(), p, "ai_profile.create", id, "success")
	// Respond with the stored row. Storage decides is_default and resets
	// connectivity, so the in-memory struct is not what the caller should see.
	stored, err := h.store.GetAIProfile(r.Context(), p.User.ID, id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, view(stored))
}

func (h *Handler) update(w http.ResponseWriter, r *http.Request) {
	p, ok := h.auth.AuthenticateMutating(w, r)
	if !ok {
		return
	}
	in, ok := decode(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	existing, err := h.store.GetAIProfile(r.Context(), p.User.ID, id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	prof, written, ok := h.build(w, r, in, p.User.ID, id, existing)
	if !ok {
		return
	}
	prof.CreatedAt = existing.CreatedAt
	prof.UpdatedAt = h.advance(existing.UpdatedAt)
	if err := h.store.UpdateAIProfile(r.Context(), prof); err != nil {
		h.dropKey(r.Context(), p.User.ID, written)
		writeStoreError(w, err)
		return
	}
	// The key this update replaced or cleared is unreferenced now. Remove it.
	// Storage keeps it if anything else still points at it.
	if existing.APISecretID != "" && existing.APISecretID != prof.APISecretID {
		h.dropKey(r.Context(), p.User.ID, existing.APISecretID)
	}
	h.audit(r.Context(), p, "ai_profile.update", id, "success")
	// Respond with the stored row: storage resets connectivity on every edit.
	stored, err := h.store.GetAIProfile(r.Context(), p.User.ID, id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view(stored))
}

func (h *Handler) remove(w http.ResponseWriter, r *http.Request) {
	p, ok := h.auth.AuthenticateMutating(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if _, err := h.store.DeleteAIProfile(r.Context(), p.User.ID, id); err != nil {
		if errors.Is(err, storage.ErrAIProfileInUse) {
			h.audit(r.Context(), p, "ai_profile.delete", id, "denied")
		}
		writeStoreError(w, err)
		return
	}
	h.audit(r.Context(), p, "ai_profile.delete", id, "success")
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) setDefault(w http.ResponseWriter, r *http.Request) {
	p, ok := h.auth.AuthenticateMutating(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if err := h.store.SetDefaultAIProfile(r.Context(), p.User.ID, id); err != nil {
		writeStoreError(w, err)
		return
	}
	prof, err := h.store.GetAIProfile(r.Context(), p.User.ID, id)
	if err != nil {
		writeStoreError(w, err)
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
	p, ok := h.auth.AuthenticateMutating(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if h.validator == nil {
		writeError(w, http.StatusServiceUnavailable, "validation_unavailable")
		return
	}
	// One validation per owner at a time. A second request while one runs gets
	// 429 rate_limited, so a burst cannot open many provider sockets.
	release, ok := h.inflight.acquire(p.User.ID)
	if !ok {
		writeError(w, http.StatusTooManyRequests, "rate_limited")
		return
	}
	defer release()

	before, err := h.store.GetAIProfile(r.Context(), p.User.ID, id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	res, err := h.validator.Check(r.Context(), p.User.ID, id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	checked := h.timestamp()
	if err := h.store.SetAIConnectivity(r.Context(), p.User.ID, id, before.UpdatedAt, res.Status, res.Reason, checked); err != nil {
		if errors.Is(err, storage.ErrAIProfileChanged) {
			// The profile was edited during the probe. The stale result is not
			// stored, and the caller is told to re-run validation.
			h.audit(r.Context(), p, "ai_profile.validate", id, "failed")
			writeError(w, http.StatusConflict, "conflict")
			return
		}
		writeStoreError(w, err)
		return
	}
	outcome := "success"
	if res.Status == aivalidate.StatusFailed {
		outcome = "failed"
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
func (h *Handler) build(w http.ResponseWriter, r *http.Request, in profileInput, owner, id string, prev storage.AIProfile) (prof storage.AIProfile, written string, ok bool) {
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
	if in.HandshakeTimeoutSeconds != nil {
		prof.HandshakeTimeoutSeconds = *in.HandshakeTimeoutSeconds
	}
	if prof.HandshakeTimeoutSeconds == 0 {
		prof.HandshakeTimeoutSeconds = 10
	}
	if prof.HandshakeTimeoutSeconds < realtimeMinHandshake || prof.HandshakeTimeoutSeconds > realtimeMaxHandshake {
		writeError(w, http.StatusBadRequest, "invalid_input")
		return prof, "", false
	}

	// Headers: omitted keeps the stored set; an object replaces it. Values are
	// stored but never returned.
	prof.Headers = prev.Headers
	if len(in.Headers) > 0 {
		var hdrs map[string]string
		if err := json.Unmarshal(in.Headers, &hdrs); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_input")
			return prof, "", false
		}
		prof.Headers = hdrs
	}

	// Key binding. Omitted keeps the stored binding. An explicit null clears it.
	// A string binds an existing ai_api_key secret owned by this user.
	prof.APISecretID = prev.APISecretID
	if len(in.APISecretID) > 0 {
		if string(in.APISecretID) == "null" {
			prof.APISecretID = ""
		} else {
			var sid string
			if err := json.Unmarshal(in.APISecretID, &sid); err != nil {
				writeError(w, http.StatusBadRequest, "invalid_input")
				return prof, "", false
			}
			prof.APISecretID = sid
		}
	}

	// A plaintext api_key replaces the binding. It is sealed as a new ai_api_key
	// secret, and that secret is the only one this request writes.
	if in.APIKey != nil && *in.APIKey != "" {
		if h.secrets == nil {
			writeError(w, http.StatusServiceUnavailable, "secrets_unavailable")
			return prof, "", false
		}
		// Each write gets a fresh secret name. Secret names are unique per
		// owner, and an update can write a second key while the first still
		// exists until the profile write succeeds.
		sid, err := h.secrets.Put(r.Context(), owner, "ai-key-"+h.newID(), secrets.PurposeAIAPIKey, []byte(*in.APIKey))
		if err != nil {
			if errors.Is(err, secrets.ErrNoMasterKey) {
				writeError(w, http.StatusServiceUnavailable, "secrets_unavailable")
				return prof, "", false
			}
			writeError(w, http.StatusBadRequest, "invalid_input")
			return prof, "", false
		}
		prof.APISecretID = sid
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

// audit records one AI profile action. The detail is always empty: no key,
// header, endpoint or provider text reaches the audit log.
func (h *Handler) audit(ctx context.Context, p *identity.Principal, action, profileID, outcome string) {
	role := "user"
	if p.User.Role == identity.RoleAdmin {
		role = "admin"
	}
	_ = h.store.InsertAudit(ctx, storage.AuditEvent{
		OccurredAt: h.timestamp(), ActorUserID: p.User.ID, ActorRole: role, TargetUserID: p.User.ID,
		Action: action, ResourceType: "ai_profile", ResourceID: profileID, Outcome: outcome, DetailJSON: "{}",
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
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type")
		return in, false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json")
		return in, false
	}
	return in, true
}

func writeStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, storage.ErrAIProfileNotFound), errors.Is(err, aivalidate.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found")
	case errors.Is(err, storage.ErrAIProfileConflict):
		writeError(w, http.StatusConflict, "conflict")
	case errors.Is(err, storage.ErrAIProfileInUse):
		writeError(w, http.StatusConflict, "in_use")
	case errors.Is(err, storage.ErrAIProfileChanged):
		writeError(w, http.StatusConflict, "conflict")
	case errors.Is(err, storage.ErrInvalidAIProfile):
		writeError(w, http.StatusBadRequest, "invalid_input")
	default:
		writeError(w, http.StatusInternalServerError, "internal")
	}
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code}})
}

// inflightSet allows one validation per owner at a time.
type inflightSet struct {
	mu   sync.Mutex
	busy map[string]bool
}

func newInflightSet() *inflightSet {
	return &inflightSet{busy: map[string]bool{}}
}

// acquire reserves the owner's slot. It returns false when one is already held.
// The returned func releases it.
func (s *inflightSet) acquire(owner string) (func(), bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy[owner] {
		return nil, false
	}
	s.busy[owner] = true
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.busy, owner)
	}, true
}
