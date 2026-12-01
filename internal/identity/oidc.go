package identity

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/oidclogin"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

const (
	// OIDCStateTTL bounds how long a sign-in or link flow may take. The user
	// must finish at the identity provider within this window.
	OIDCStateTTL = 10 * time.Minute
	// OIDCMaxPendingStates caps unfinished flows across all providers. A flood
	// of starts gets a retryable refusal instead of unbounded rows.
	OIDCMaxPendingStates = 256
	// OIDCMaxPendingStatesPerIP caps unfinished flows from one client address.
	// Without it a single client could use up the shared cap and deny sign-in
	// to everyone else.
	OIDCMaxPendingStatesPerIP = 8
	// oidcBindingBytes is the entropy of the per-browser binding cookie.
	oidcBindingBytes = 32
)

// Stable callback error codes. They appear in redirects, so they are fixed and
// never include provider text.
const (
	OIDCErrStateInvalid  = "state_invalid"
	OIDCErrProviderError = "provider_error"
	OIDCErrTokenInvalid  = "token_invalid"
	OIDCErrNotLinked     = "not_linked"
	OIDCErrSigninFailed  = "signin_failed"
	OIDCErrIdentityInUse = "identity_in_use"
	OIDCErrAlreadyLinked = "already_linked"
	OIDCErrUnavailable   = "unavailable"
	// OIDCErrSetupRequired means no account exists yet. Sign-in through a
	// provider must not create the first account, so first-time setup comes
	// first.
	OIDCErrSetupRequired = "setup_required"
)

var (
	// ErrOIDCUnknownProvider is returned for an id that is not configured.
	ErrOIDCUnknownProvider = errors.New("unknown identity provider")
	// ErrOIDCDisabled means no OIDC providers are configured.
	ErrOIDCDisabled = errors.New("OIDC sign-in is not configured")
	// ErrOIDCFlowRejected is any callback that cannot complete a flow. The
	// Code field of OIDCCallbackError says which stable reason applies.
	ErrOIDCFlowRejected = errors.New("OIDC sign-in could not be completed")
	// ErrOIDCBusy means too many flows are pending.
	ErrOIDCBusy = errors.New("too many sign-in attempts are pending; try again shortly")
	// ErrPasswordRequired means an unlink would leave the account with no
	// password and no identity, so it is refused.
	ErrPasswordRequired = errors.New("set a password before removing the linked sign-in")
	// ErrOIDCSetupRequired means first-time setup has not run, so provider
	// sign-in is refused and no account is created.
	ErrOIDCSetupRequired = errors.New("first-time setup must finish before sign-in with a provider")
)

// OIDCCallbackError carries the stable error code for the redirect.
type OIDCCallbackError struct {
	Code string
}

func (e *OIDCCallbackError) Error() string { return "oidc: " + e.Code }
func (e *OIDCCallbackError) Unwrap() error { return ErrOIDCFlowRejected }

func callbackErr(code string) error { return &OIDCCallbackError{Code: code} }

// OIDCProviders is the set of configured providers. Callers receive copies.
type OIDCProviders interface {
	List() []oidclogin.Provider
	Provider(id string) (oidclogin.Provider, bool)
	AuthURL(ctx context.Context, id string, a oidclogin.Attempt) (string, error)
	Exchange(ctx context.Context, id, code string, a oidclogin.Attempt) (oidclogin.Identity, error)
	// IssRequired reports whether the provider advertises that it always sends
	// the RFC 9207 iss callback parameter.
	IssRequired(ctx context.Context, id string) (bool, error)
}

// OIDC coordinates sign-in, account linking, unlinking and first-time signup
// through configured providers. It reuses the local identity service for
// sessions, audit and the user store.
type OIDC struct {
	svc       *Service
	providers OIDCProviders
	logger    *slog.Logger
}

// NewOIDC returns an OIDC coordinator. A nil or empty provider set is valid;
// every entry point then reports ErrOIDCDisabled, so local sign-in is unchanged.
// A nil logger discards its output.
func NewOIDC(svc *Service, providers OIDCProviders, logger *slog.Logger) *OIDC {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &OIDC{svc: svc, providers: providers, logger: logger}
}

// Enabled reports whether any provider is configured.
func (o *OIDC) Enabled() bool {
	return o != nil && o.providers != nil && len(o.providers.List()) > 0
}

// Providers returns the public, non-secret view of configured providers.
func (o *OIDC) Providers() []oidclogin.Provider {
	if !o.Enabled() {
		return nil
	}
	return o.providers.List()
}

// StartResult is what the browser needs: the provider URL and the binding
// cookie value that must come back on the callback.
type StartResult struct {
	AuthorizationURL string
	BindingToken     string
	ExpiresAt        time.Time
}

// StartLogin begins a sign-in flow for provider id. returnTo must already be
// sanitized by SanitizeReturnTo.
func (o *OIDC) StartLogin(ctx context.Context, providerID, returnTo, clientIP string) (StartResult, error) {
	return o.start(ctx, providerID, "login", SanitizeReturnTo(returnTo), "", "", clientIP)
}

// refuseBeforeSetup returns ErrOIDCSetupRequired while no account exists. A
// store error is returned as is, so the caller reports it as internal.
func (o *OIDC) refuseBeforeSetup(ctx context.Context) error {
	required, err := o.svc.SetupRequired(ctx)
	if err != nil {
		return err
	}
	if required {
		return ErrOIDCSetupRequired
	}
	return nil
}

// StartLink begins an account-link flow for an already signed-in user. The
// session hash is stored so the callback can re-check the session, because the
// session cookie is not sent on the cross-site return.
func (o *OIDC) StartLink(ctx context.Context, providerID string, p *Principal, clientIP string) (StartResult, error) {
	if p == nil {
		return StartResult{}, ErrUnauthenticated
	}
	return o.start(ctx, providerID, "link", "/settings", p.User.ID, p.SessionID, clientIP)
}

func (o *OIDC) start(ctx context.Context, providerID, purpose, returnTo, linkUser, linkSession, clientIP string) (StartResult, error) {
	if !o.Enabled() {
		return StartResult{}, ErrOIDCDisabled
	}
	if err := o.refuseBeforeSetup(ctx); err != nil {
		return StartResult{}, err
	}
	if _, ok := o.providers.Provider(providerID); !ok {
		return StartResult{}, ErrOIDCUnknownProvider
	}
	attempt, err := oidclogin.NewAttempt()
	if err != nil {
		return StartResult{}, err
	}
	authURL, err := o.providers.AuthURL(ctx, providerID, attempt)
	if err != nil {
		return StartResult{}, err
	}
	binding, err := randomToken(oidcBindingBytes)
	if err != nil {
		return StartResult{}, err
	}
	now := o.svc.now()
	expires := now.Add(OIDCStateTTL)
	st := storage.OIDCLoginState{
		StateHash:    hashToken(attempt.State),
		ProviderID:   providerID,
		Purpose:      purpose,
		Nonce:        attempt.Nonce,
		CodeVerifier: attempt.CodeVerifier,
		ReturnTo:     returnTo,
		BindingHash:  hashToken(binding),
		CreatedAt:    ts(now),
		ExpiresAt:    ts(expires),
		ClientIP:     clientIP,
	}
	if purpose == "link" {
		st.LinkUserID = linkUser
		st.LinkSessionHash = linkSession
	}
	if err := o.svc.store.CreateOIDCLoginState(ctx, st, OIDCMaxPendingStates, OIDCMaxPendingStatesPerIP); err != nil {
		switch {
		case errors.Is(err, storage.ErrLoginStateCapacity):
			o.logger.WarnContext(ctx, "OIDC pending sign-in cap reached", "scope", "total", "cap", OIDCMaxPendingStates)
			return StartResult{}, ErrOIDCBusy
		case errors.Is(err, storage.ErrLoginStateCapacityIP):
			o.logger.WarnContext(ctx, "OIDC pending sign-in cap reached", "scope", "client", "cap", OIDCMaxPendingStatesPerIP)
			return StartResult{}, ErrOIDCBusy
		}
		return StartResult{}, err
	}
	// Opportunistic cleanup keeps the table small without a background job.
	_, _ = o.svc.store.PurgeOIDCLoginStates(ctx, ts(now))
	return StartResult{AuthorizationURL: authURL, BindingToken: binding, ExpiresAt: expires}, nil
}

// CallbackOutcome is the result of a successful callback. For a link it names
// the linked user; for a login it carries the new session.
type CallbackOutcome struct {
	Purpose string
	Login   LoginResult
	// ReturnTo is the sanitized same-origin path to redirect to.
	ReturnTo string
}

// Callback completes a flow. bindingToken is the browser's binding cookie and
// iss is the RFC 9207 `iss` parameter, which may be empty. Every failure returns
// an error wrapping ErrOIDCFlowRejected with a stable code, except unavailable
// dependencies, which return their own error.
func (o *OIDC) Callback(ctx context.Context, providerID, state, code, iss, providerErr, bindingToken string) (out CallbackOutcome, err error) {
	if !o.Enabled() {
		return CallbackOutcome{}, ErrOIDCDisabled
	}
	// Checked before the state is consumed, so a refused callback leaves the
	// flow untouched and creates nothing.
	if err := o.refuseBeforeSetup(ctx); err != nil {
		if errors.Is(err, ErrOIDCSetupRequired) {
			return CallbackOutcome{}, callbackErr(OIDCErrSetupRequired)
		}
		return CallbackOutcome{}, err
	}
	// purpose is set once the state is consumed. Failures after that point
	// report it, so the browser returns to the page that started the flow.
	var purpose string
	defer func() {
		if err != nil {
			out = CallbackOutcome{Purpose: purpose}
		}
	}()
	provider, ok := o.providers.Provider(providerID)
	if !ok {
		return CallbackOutcome{}, callbackErr(OIDCErrStateInvalid)
	}
	if state == "" || bindingToken == "" {
		return CallbackOutcome{}, callbackErr(OIDCErrStateInvalid)
	}
	now := o.svc.now()
	st, err := o.svc.store.ConsumeOIDCLoginState(ctx, hashToken(state), ts(now))
	if err != nil {
		if errors.Is(err, storage.ErrLoginStateUnusable) {
			return CallbackOutcome{}, callbackErr(OIDCErrStateInvalid)
		}
		return CallbackOutcome{}, err
	}
	purpose = st.Purpose
	// The binding check uses the hash stored with the state, so a stolen
	// state from another browser is refused. Constant-time comparison avoids
	// leaking the hash through timing.
	if st.ProviderID != providerID || !constantEqual(st.BindingHash, hashToken(bindingToken)) {
		o.audit(ctx, nil, "auth.oidc", "denied", providerID, `{"reason":"state_invalid"}`)
		return CallbackOutcome{}, callbackErr(OIDCErrStateInvalid)
	}
	// The provider ended the flow with an error, for example the user chose
	// Deny. The state is already spent, so the flow cannot be retried.
	if providerErr != "" {
		o.audit(ctx, nil, "auth.oidc", "denied", providerID, `{"reason":"provider_error"}`)
		return CallbackOutcome{}, callbackErr(OIDCErrProviderError)
	}
	if code == "" {
		return CallbackOutcome{}, callbackErr(OIDCErrStateInvalid)
	}
	// RFC 9207: a present iss must match the configured issuer.
	if !oidclogin.CallbackIssuerOK(provider, iss) {
		o.audit(ctx, nil, "auth.oidc", "denied", providerID, `{"reason":"token_invalid"}`)
		return CallbackOutcome{}, callbackErr(OIDCErrTokenInvalid)
	}
	// A provider that advertises iss support always sends it. A callback
	// without it is therefore not from that provider's flow, so it is refused.
	// If discovery cannot be read, the flow fails as unavailable.
	if iss == "" {
		required, err := o.providers.IssRequired(ctx, providerID)
		if err != nil {
			if errors.Is(err, oidclogin.ErrUnavailable) {
				return CallbackOutcome{}, callbackErr(OIDCErrUnavailable)
			}
			return CallbackOutcome{}, err
		}
		if required {
			o.audit(ctx, nil, "auth.oidc", "denied", providerID, `{"reason":"token_invalid"}`)
			return CallbackOutcome{}, callbackErr(OIDCErrTokenInvalid)
		}
	}

	id, err := o.providers.Exchange(ctx, providerID, code, oidclogin.Attempt{
		State: state, Nonce: st.Nonce, CodeVerifier: st.CodeVerifier,
	})
	if err != nil {
		if errors.Is(err, oidclogin.ErrUnavailable) {
			return CallbackOutcome{}, callbackErr(OIDCErrUnavailable)
		}
		if errors.Is(err, oidclogin.ErrProviderRejected) {
			o.audit(ctx, nil, "auth.oidc", "denied", providerID, `{"reason":"provider_error"}`)
			return CallbackOutcome{}, callbackErr(OIDCErrProviderError)
		}
		o.audit(ctx, nil, "auth.oidc", "denied", providerID, `{"reason":"token_invalid"}`)
		return CallbackOutcome{}, callbackErr(OIDCErrTokenInvalid)
	}

	if st.Purpose == "link" {
		return o.completeLink(ctx, st, provider, id)
	}
	return o.completeLogin(ctx, st, provider, id)
}

func (o *OIDC) completeLogin(ctx context.Context, st storage.OIDCLoginState, p oidclogin.Provider, id oidclogin.Identity) (CallbackOutcome, error) {
	u, err := o.svc.store.GetUserByOIDCIdentity(ctx, id.Issuer, id.Subject)
	switch {
	case err == nil:
	case errors.Is(err, storage.ErrNotFound):
		if !p.AllowSignup {
			o.audit(ctx, nil, "auth.oidc", "denied", "", oidcDetail(p.ID, "not_linked"))
			return CallbackOutcome{}, callbackErr(OIDCErrNotLinked)
		}
		u, err = o.createOIDCUser(ctx, id)
		if err != nil {
			return CallbackOutcome{}, err
		}
	default:
		return CallbackOutcome{}, err
	}
	if !u.Active {
		o.audit(ctx, nil, "auth.oidc", "denied", u.ID, oidcDetail(p.ID, "inactive"))
		return CallbackOutcome{}, callbackErr(OIDCErrSigninFailed)
	}
	res, err := o.svc.OpenSession(ctx, u, oidcDetail(p.ID, "login"))
	if err != nil {
		return CallbackOutcome{}, err
	}
	return CallbackOutcome{Purpose: "login", Login: res, ReturnTo: st.ReturnTo}, nil
}

func (o *OIDC) completeLink(ctx context.Context, st storage.OIDCLoginState, p oidclogin.Provider, id oidclogin.Identity) (CallbackOutcome, error) {
	// The session must still be the one that started the flow. Sessions that
	// were revoked, expired or swapped in the meantime fail here.
	principal, err := o.svc.AuthenticateSessionHash(ctx, st.LinkSessionHash)
	if err != nil || principal.User.ID != st.LinkUserID || !principal.User.Active {
		// A session that vanished mid-flow means this link state no longer
		// applies. It is reported as an invalid state, not a separate code.
		return CallbackOutcome{}, callbackErr(OIDCErrStateInvalid)
	}
	if principal.User.OIDCIssuer != "" {
		return CallbackOutcome{}, callbackErr(OIDCErrAlreadyLinked)
	}
	now := ts(o.svc.now())
	err = o.svc.store.LinkOIDCIdentity(ctx, principal.User.ID, id.Issuer, id.Subject, now,
		o.svc.audit(principal, principal.User.ID, "user.oidc_link", "user", principal.User.ID, "success", oidcDetail(p.ID, "link")))
	switch {
	case err == nil:
	case errors.Is(err, storage.ErrConflict):
		return CallbackOutcome{}, callbackErr(OIDCErrIdentityInUse)
	case errors.Is(err, storage.ErrAlreadyLinked):
		return CallbackOutcome{}, callbackErr(OIDCErrAlreadyLinked)
	default:
		return CallbackOutcome{}, err
	}
	return CallbackOutcome{Purpose: "link", ReturnTo: "/settings"}, nil
}

// createOIDCUser creates a standard-role, password-less account for a first
// sign-in with an allowed provider. It is never attached to an existing account.
func (o *OIDC) createOIDCUser(ctx context.Context, id oidclogin.Identity) (storage.User, error) {
	base := sanitizeUsername(id.PreferredUsername)
	if base == "" {
		base = sanitizeUsername(strings.SplitN(id.Email, "@", 2)[0])
	}
	if base == "" {
		base = "user"
	}
	recDays, trDays := o.svc.newUserRetention()
	for attempt := 0; attempt < 20; attempt++ {
		name := base
		if attempt > 0 {
			name = fmt.Sprintf("%s-%d", base, attempt+1)
		}
		now := ts(o.svc.now())
		u := storage.User{
			ID: newID(), Username: name, Role: RoleUser, PasswordHash: "",
			Active: true, CreatedAt: now, UpdatedAt: now,
			RecordingRetentionDays: recDays, TranscriptRetentionDays: trDays,
			OIDCIssuer: id.Issuer, OIDCSubject: id.Subject,
		}
		err := o.svc.store.CreateUser(ctx, u,
			o.svc.audit(nil, u.ID, "user.create", "user", u.ID, "success", `{"source":"oidc"}`))
		if err == nil {
			return u, nil
		}
		if !errors.Is(err, storage.ErrConflict) {
			return storage.User{}, err
		}
		// A conflict on username is retried with a suffix. A conflict on the
		// identity itself means a racing sign-in already created it.
		if existing, lookupErr := o.svc.store.GetUserByOIDCIdentity(ctx, id.Issuer, id.Subject); lookupErr == nil {
			return existing, nil
		}
	}
	return storage.User{}, callbackErr(OIDCErrSigninFailed)
}

// Unlink removes the caller's linked identity. The store refuses when the
// account has no password, so the user keeps a way to sign in.
func (o *OIDC) Unlink(ctx context.Context, p *Principal) error {
	if p == nil {
		return ErrUnauthenticated
	}
	err := o.svc.store.UnlinkOIDCIdentity(ctx, p.User.ID, ts(o.svc.now()),
		o.svc.audit(p, p.User.ID, "user.oidc_unlink", "user", p.User.ID, "success", "{}"))
	return mapUnlinkErr(err)
}

// AdminUnlink removes another user's linked identity. Only admins may do this.
func (o *OIDC) AdminUnlink(ctx context.Context, actor *Principal, targetID string) error {
	if err := requireAdmin(actor); err != nil {
		o.svc.denied(ctx, actor, "user.oidc_unlink", targetID)
		return err
	}
	err := o.svc.store.UnlinkOIDCIdentity(ctx, targetID, ts(o.svc.now()),
		o.svc.audit(actor, targetID, "user.oidc_unlink", "user", targetID, "success", `{"by":"admin"}`))
	return mapUnlinkErr(err)
}

func mapUnlinkErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, storage.ErrPasswordRequired):
		return ErrPasswordRequired
	case errors.Is(err, storage.ErrNotFound):
		return storage.ErrNotFound
	default:
		return err
	}
}

func (o *OIDC) audit(ctx context.Context, actor *Principal, action, outcome, target, detail string) {
	_ = o.svc.store.InsertAudit(ctx, o.svc.audit(actor, target, action, "session", "", outcome, detail))
}

// SanitizeReturnTo accepts only a same-origin absolute path: one leading slash,
// no protocol-relative form, no backslash, no scheme, bounded length. Anything
// else becomes "/".
func SanitizeReturnTo(raw string) string {
	if len(raw) == 0 || len(raw) > maxReturnTo {
		return "/"
	}
	// A single leading slash rules out absolute URLs and schemes, since those
	// must start with a scheme rather than "/". "//" is protocol-relative.
	if raw[0] != '/' || strings.HasPrefix(raw, "//") {
		return "/"
	}
	for i := 0; i < len(raw); i++ {
		// Reject backslashes (browsers treat them as slashes) and every ASCII
		// control character, including DEL.
		if c := raw[i]; c == '\\' || c < 0x20 || c == 0x7f {
			return "/"
		}
	}
	return raw
}

const maxReturnTo = 512

var usernameStrip = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// sanitizeUsername keeps only the characters the username rule allows and
// bounds the result. It returns "" when nothing usable remains.
func sanitizeUsername(raw string) string {
	s := usernameStrip.ReplaceAllString(raw, "-")
	s = strings.Trim(s, "-.")
	if len(s) > 48 {
		s = s[:48]
	}
	if !usernamePattern.MatchString(s) {
		return ""
	}
	return s
}

func oidcDetail(providerID, reason string) string {
	return fmt.Sprintf(`{"provider":%q,"reason":%q}`, providerID, reason)
}

func constantEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := 0; i < len(a); i++ {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}
