package aiprofile

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/identity"
	"github.com/CallHarborMCP/callharbor/internal/service"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// Sentinel errors for grant and installation default operations. They map to
// the shared envelope in writeGrantError. Messages are fixed and caller-safe.
var (
	errGrantForbidden = errors.New("aiprofile: forbidden")
	errGrantNotFound  = errors.New("aiprofile: not found")
	errGrantInvalid   = errors.New("aiprofile: invalid input")
)

// Audit actions for grant operations. A refusal and a success use the same
// action name and differ only in outcome.
const (
	actionGrantGrant  = "ai_profile.grant"
	actionGrantRevoke = "ai_profile.revoke"
	actionGrantList   = "ai_profile.grants_list"
)

// GrantStore is the repository the grant service needs. The owner-scoped
// profile read decides whether the caller owns the profile. The grant methods
// write and read the grant rows. Users resolves grantees.
type GrantStore interface {
	GetAIProfile(ctx context.Context, ownerUserID, id string) (storage.AIProfile, error)
	UpsertAIProfileGrant(ctx context.Context, g storage.AIProfileGrant) error
	DeleteAIProfileGrant(ctx context.Context, profileID, granteeUserID string) error
	ListAIProfileGrants(ctx context.Context, profileID string) ([]storage.AIProfileGrant, error)
	GetUserByID(ctx context.Context, id string) (storage.User, error)
	InsertAudit(ctx context.Context, e storage.AuditEvent) error
}

// GrantService enforces the AI profile grant rules. They mirror the telephony
// grant rules: only an admin who owns the profile may grant, list or revoke.
// Another owner's profile is not found. A grantee must be an active user.
type GrantService struct {
	store GrantStore
	now   func() time.Time
}

// NewGrantService builds the service. now is the clock for timestamps.
func NewGrantService(store GrantStore, now func() time.Time) *GrantService {
	return &GrantService{store: store, now: now}
}

// Grant is one grant as the API reports it.
type Grant struct {
	UserID    string `json:"user_id"`
	GrantedBy string `json:"granted_by"`
	CreatedAt string `json:"created_at"`
}

// aiIDPattern bounds ids to the same shape the telephony service accepts. A
// malformed id is simply not found.
var aiIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func validAIID(id string) bool { return aiIDPattern.MatchString(id) }

// requireOwnerAdmin enforces the admin-owner rule for every grant operation.
func requireOwnerAdmin(p *identity.Principal) error {
	if p == nil || p.User.ID == "" {
		return errGrantForbidden
	}
	if p.User.Role != identity.RoleAdmin {
		return errGrantForbidden
	}
	return nil
}

// refuseGrant records the denial of a grant operation and returns err unchanged,
// so a caller can write `return g.refuseGrant(...)`. Every refusal the grant
// service makes is audited through here. An id that fails the id pattern is not
// written, so caller text never reaches the audit log.
func (g *GrantService) refuseGrant(ctx context.Context, p *identity.Principal, action, profileID, granteeID string, err error) error {
	if !validAIID(profileID) {
		profileID = ""
	}
	if granteeID != "" && !validAIID(granteeID) {
		granteeID = ""
	}
	auditDenied(ctx, g.store, g.now, p, action, "ai_profile", profileID, granteeID)
	return err
}

// ownedProfile returns the profile when the caller owns it. Another owner's
// profile is reported as not found, as the profile routes do.
func (g *GrantService) ownedProfile(ctx context.Context, owner, profileID string) error {
	if !validAIID(profileID) {
		return errGrantNotFound
	}
	if _, err := g.store.GetAIProfile(ctx, owner, profileID); err != nil {
		if errors.Is(err, storage.ErrAIProfileNotFound) {
			return errGrantNotFound
		}
		return err
	}
	return nil
}

// ListGrants returns the grants on a profile the caller owns.
func (g *GrantService) ListGrants(ctx context.Context, p *identity.Principal, profileID string) ([]Grant, error) {
	if err := requireOwnerAdmin(p); err != nil {
		return nil, g.refuseGrant(ctx, p, actionGrantList, profileID, "", err)
	}
	if err := g.ownedProfile(ctx, p.User.ID, profileID); err != nil {
		return nil, g.refuseGrant(ctx, p, actionGrantList, profileID, "", err)
	}
	rows, err := g.store.ListAIProfileGrants(ctx, profileID)
	if err != nil {
		return nil, err
	}
	out := make([]Grant, 0, len(rows))
	for _, row := range rows {
		out = append(out, Grant{UserID: row.GranteeUserID, GrantedBy: row.GrantedByUserID, CreatedAt: row.CreatedAt})
	}
	return out, nil
}

// Grant gives granteeID use of a profile the caller owns. The grantee must be
// an active user. The grant never copies secrets or endpoint data.
func (g *GrantService) Grant(ctx context.Context, p *identity.Principal, profileID, granteeID string) (Grant, error) {
	if err := requireOwnerAdmin(p); err != nil {
		return Grant{}, g.refuseGrant(ctx, p, actionGrantGrant, profileID, granteeID, err)
	}
	if err := g.ownedProfile(ctx, p.User.ID, profileID); err != nil {
		return Grant{}, g.refuseGrant(ctx, p, actionGrantGrant, profileID, granteeID, err)
	}
	if !validAIID(granteeID) {
		return Grant{}, g.refuseGrant(ctx, p, actionGrantGrant, profileID, "", fmt.Errorf("%w: grantee", errGrantInvalid))
	}
	u, err := g.store.GetUserByID(ctx, granteeID)
	switch {
	case errors.Is(err, storage.ErrNotFound):
		return Grant{}, g.refuseGrant(ctx, p, actionGrantGrant, profileID, "", fmt.Errorf("%w: grantee", errGrantInvalid))
	case err != nil:
		return Grant{}, err
	case !u.Active:
		return Grant{}, g.refuseGrant(ctx, p, actionGrantGrant, profileID, granteeID, fmt.Errorf("%w: grantee", errGrantInvalid))
	}
	now := g.timestamp()
	if err := g.store.UpsertAIProfileGrant(ctx, storage.AIProfileGrant{
		ProfileID: profileID, GranteeUserID: granteeID, GrantedByUserID: p.User.ID, CreatedAt: now,
	}); err != nil {
		// A chatgpt profile's credential is its owner's alone and is never shared.
		if errors.Is(err, storage.ErrAIProfileNotShareable) {
			return Grant{}, g.refuseGrant(ctx, p, actionGrantGrant, profileID, granteeID, fmt.Errorf("%w: chatgpt profile", errGrantInvalid))
		}
		return Grant{}, err
	}
	g.audit(ctx, p, "ai_profile.grant", profileID, granteeID, "success", "{}")
	return Grant{UserID: granteeID, GrantedBy: p.User.ID, CreatedAt: now}, nil
}

// Revoke removes a grant on a profile the caller owns.
func (g *GrantService) Revoke(ctx context.Context, p *identity.Principal, profileID, granteeID string) error {
	if err := requireOwnerAdmin(p); err != nil {
		return g.refuseGrant(ctx, p, actionGrantRevoke, profileID, granteeID, err)
	}
	if err := g.ownedProfile(ctx, p.User.ID, profileID); err != nil {
		return g.refuseGrant(ctx, p, actionGrantRevoke, profileID, granteeID, err)
	}
	if !validAIID(granteeID) {
		return g.refuseGrant(ctx, p, actionGrantRevoke, profileID, "", errGrantNotFound)
	}
	err := g.store.DeleteAIProfileGrant(ctx, profileID, granteeID)
	switch {
	case errors.Is(err, storage.ErrAIProfileGrantNotFound):
		return g.refuseGrant(ctx, p, actionGrantRevoke, profileID, granteeID, errGrantNotFound)
	case err != nil:
		return err
	}
	g.audit(ctx, p, "ai_profile.revoke", profileID, granteeID, "success", "{}")
	return nil
}

func (g *GrantService) timestamp() string {
	return g.now().UTC().Format("2006-01-02T15:04:05.000Z")
}

// audit records one grant change. The target is the grantee, and the resource
// is the profile. The detail is fixed JSON, never caller text.
func (g *GrantService) audit(ctx context.Context, p *identity.Principal, action, profileID, targetUserID, outcome, detail string) {
	_ = g.store.InsertAudit(ctx, storage.AuditEvent{
		OccurredAt: g.timestamp(), ActorUserID: p.User.ID, ActorRole: actorRole(p), TargetUserID: targetUserID,
		Action: action, ResourceType: "ai_profile", ResourceID: profileID, Outcome: outcome, DetailJSON: detail,
	})
}

// actorRole is the audit role for the caller: admin for an administrator, user
// otherwise. Success and denied rows both use it, so the role is never fixed.
func actorRole(p *identity.Principal) string {
	if p != nil && p.User.Role == identity.RoleAdmin {
		return "admin"
	}
	return "user"
}

// writeGrantError maps a grant sentinel to the v1 envelope. Anything else is
// internal, and the cause is logged, never rendered.
func (h *Handler) writeGrantError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errGrantForbidden):
		writeError(w, http.StatusForbidden, "forbidden", msgForbidden)
	case errors.Is(err, errGrantNotFound):
		writeError(w, http.StatusNotFound, "not_found", msgNotFound)
	case errors.Is(err, errGrantInvalid):
		writeError(w, http.StatusBadRequest, "invalid_input", msgInvalidInput)
	default:
		service.LogCause(h.logger, "rest", service.InternalWithCause(err))
		writeError(w, http.StatusInternalServerError, "internal", msgInternal)
	}
}
