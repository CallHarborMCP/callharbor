package identity

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/clientip"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

const (
	RoleAdmin = "admin"
	RoleUser  = "user"

	SessionAbsoluteTTL = 12 * time.Hour
	SessionIdleTTL     = 30 * time.Minute

	throttleWindow     = 15 * time.Minute
	throttleMaxFails   = 5
	throttleIPMaxFails = 50
	throttleLockout    = 15 * time.Minute

	timeLayout = "2006-01-02T15:04:05.000Z"
)

var (
	ErrUnauthenticated = errors.New("authentication required")
	ErrInvalidLogin    = errors.New("invalid username or password")
	ErrThrottled       = errors.New("too many failed login attempts")
	ErrForbidden       = errors.New("forbidden")
	ErrInvalidInput    = errors.New("invalid input")
	ErrInactive        = errors.New("account is inactive")

	usernamePattern = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,64}$`)
)

type Service struct {
	store *storage.Store
	now   func() time.Time
	dummy string
	// recordingRetentionDays and transcriptRetentionDays are written to every
	// new user. They come from configuration through WithRetentionDefaults.
	recordingRetentionDays  int
	transcriptRetentionDays int
	// Installation maximums a user's own retention may not exceed, and the
	// audit retention shown to users. Set through WithRetentionLimits.
	recordingMaxDays  int
	transcriptMaxDays int
	auditDays         int
	// trustedProxies are the peers whose X-Forwarded-For selects the client
	// address for throttles and pending-flow caps. Set through WithTrustedProxies.
	trustedProxies []netip.Prefix
}

// WithTrustedProxies sets the proxy peers whose X-Forwarded-For is believed when
// the client address is picked. It is the same list the OAuth limiters use, so
// one setting governs every client-keyed limit. Empty trusts no proxy.
func (s *Service) WithTrustedProxies(prefixes []netip.Prefix) *Service {
	s.trustedProxies = prefixes
	return s
}

// ClientKey is the throttle and pending-cap key for a request's client.
func (s *Service) ClientKey(r *http.Request) string {
	return clientip.Key(r, s.trustedProxies)
}

// Built-in new-user retention defaults, used until WithRetentionDefaults sets
// the configured values. They match the config package defaults.
const (
	defaultRecordingRetentionDays  = 30
	defaultTranscriptRetentionDays = 90
	defaultRecordingMaxDays        = 365
	defaultTranscriptMaxDays       = 365
	defaultAuditDays               = 365
)

// WithRetentionLimits sets the installation maximums and the audit window that
// the retention preference API reports and enforces. Values outside 1..3650
// are ignored and the built-in default stays.
func (s *Service) WithRetentionLimits(recordingMaxDays, transcriptMaxDays, auditDays int) *Service {
	if recordingMaxDays >= 1 && recordingMaxDays <= 3650 {
		s.recordingMaxDays = recordingMaxDays
	}
	if transcriptMaxDays >= 1 && transcriptMaxDays <= 3650 {
		s.transcriptMaxDays = transcriptMaxDays
	}
	if auditDays >= 1 && auditDays <= 3650 {
		s.auditDays = auditDays
	}
	return s
}

// WithRetentionDefaults sets the retention each new user is created with.
// Values outside 1..3650 are ignored, so a bad caller cannot write an invalid
// row. Recording opt-in is not affected: it is always created OFF.
func (s *Service) WithRetentionDefaults(recordingDays, transcriptDays int) *Service {
	if recordingDays >= 1 && recordingDays <= 3650 {
		s.recordingRetentionDays = recordingDays
	}
	if transcriptDays >= 1 && transcriptDays <= 3650 {
		s.transcriptRetentionDays = transcriptDays
	}
	return s
}

func (s *Service) newUserRetention() (int, int) {
	rec, tr := s.recordingRetentionDays, s.transcriptRetentionDays
	if rec == 0 {
		rec = defaultRecordingRetentionDays
	}
	if tr == 0 {
		tr = defaultTranscriptRetentionDays
	}
	return rec, tr
}

type Principal struct {
	User      storage.User
	SessionID string
	CSRFToken string
}

type LoginResult struct {
	Token     string
	CSRFToken string
	ExpiresAt time.Time
	User      storage.User
}

func NewService(store *storage.Store, now func() time.Time) (*Service, error) {
	if now == nil {
		now = time.Now
	}
	dummy, err := HashPassword("callharbor-timing-equalizer")
	if err != nil {
		return nil, err
	}
	return &Service{
		store: store, now: func() time.Time { return now().UTC() }, dummy: dummy,
		recordingMaxDays: defaultRecordingMaxDays, transcriptMaxDays: defaultTranscriptMaxDays,
		auditDays: defaultAuditDays,
	}, nil
}

func ts(t time.Time) string { return t.UTC().Format(timeLayout) }

func validUsername(name string) bool {
	return usernamePattern.MatchString(name)
}

func (s *Service) audit(actor *Principal, target, action, resType, resID, outcome string, detail string) storage.AuditEvent {
	e := storage.AuditEvent{
		OccurredAt:   ts(s.now()),
		Action:       action,
		ResourceType: resType,
		ResourceID:   resID,
		Outcome:      outcome,
		TargetUserID: target,
		DetailJSON:   detail,
	}
	if e.DetailJSON == "" {
		e.DetailJSON = "{}"
	}
	if actor != nil {
		e.ActorUserID = actor.User.ID
		e.ActorRole = actor.User.Role
	} else {
		e.ActorRole = "system"
	}
	return e
}

// Setup creates the first administrator. It only succeeds while no users exist.
func (s *Service) Setup(ctx context.Context, username, password string) (storage.User, error) {
	if !validUsername(username) || ValidatePassword(password) != nil {
		return storage.User{}, ErrInvalidInput
	}
	hash, err := HashPassword(password)
	if err != nil {
		return storage.User{}, err
	}
	now := ts(s.now())
	recDays, trDays := s.newUserRetention()
	u := storage.User{
		ID: newID(), Username: username, Role: RoleAdmin, PasswordHash: hash,
		Active: true, CreatedAt: now, UpdatedAt: now,
		RecordingRetentionDays: recDays, TranscriptRetentionDays: trDays,
	}
	audit := s.audit(nil, u.ID, "setup.first_admin", "user", u.ID, "success", "{}")
	if err := s.store.CreateFirstAdmin(ctx, u, audit); err != nil {
		if errors.Is(err, storage.ErrSetupComplete) {
			return storage.User{}, storage.ErrSetupComplete
		}
		if errors.Is(err, storage.ErrConflict) {
			return storage.User{}, storage.ErrConflict
		}
		return storage.User{}, err
	}
	return u, nil
}

// SetupRequired reports whether no user exists yet.
func (s *Service) SetupRequired(ctx context.Context) (bool, error) {
	n, err := s.store.CountUsers(ctx)
	if err != nil {
		return false, err
	}
	return n == 0, nil
}

func userThrottleKey(username string) string {
	return "user:" + strings.ToLower(username)
}

func ipThrottleKey(clientIP string) string {
	return "ip:" + clientIP
}

func failureLimit(key string) int {
	if strings.HasPrefix(key, "ip:") {
		return throttleIPMaxFails
	}
	return throttleMaxFails
}

func (s *Service) isLocked(ctx context.Context, key string, now time.Time) (bool, error) {
	t, err := s.store.GetThrottle(ctx, key)
	if err != nil {
		return false, err
	}
	if t.LockedUntil == "" {
		return false, nil
	}
	until, err := time.Parse(timeLayout, t.LockedUntil)
	return err == nil && now.Before(until), nil
}

func (s *Service) recordFailure(ctx context.Context, keys []string, now time.Time) error {
	for _, k := range keys {
		limit := failureLimit(k)
		err := s.store.UpdateThrottle(ctx, k, ts(now), func(cur storage.Throttle) storage.Throttle {
			start, err := time.Parse(timeLayout, cur.WindowStartedAt)
			if cur.WindowStartedAt == "" || err != nil || now.Sub(start) > throttleWindow {
				cur.WindowStartedAt = ts(now)
				cur.Failures = 0
			}
			cur.Failures++
			if cur.Failures >= limit {
				cur.LockedUntil = ts(now.Add(throttleLockout))
				cur.Failures = 0
				cur.WindowStartedAt = ""
			}
			return cur
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) clearThrottle(ctx context.Context, keys []string, now time.Time) error {
	for _, k := range keys {
		err := s.store.UpdateThrottle(ctx, k, ts(now), func(storage.Throttle) storage.Throttle {
			return storage.Throttle{}
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// Login verifies credentials and applies brute-force throttling. A locked
// username is denied outright. A locked client IP only denies failed attempts,
// so correct credentials are never refused because of another user's failures
// sharing the same (possibly proxy) address. Invalid usernames are not stored.
func (s *Service) Login(ctx context.Context, username, password, clientIP string) (LoginResult, error) {
	now := s.now()
	ipKey := ipThrottleKey(clientIP)
	var userKey string
	if validUsername(username) {
		userKey = userThrottleKey(username)
		locked, err := s.isLocked(ctx, userKey, now)
		if err != nil {
			return LoginResult{}, err
		}
		if locked {
			_ = s.store.InsertAudit(ctx, s.audit(nil, "", "auth.login", "session", "", "denied", `{"reason":"throttled"}`))
			return LoginResult{}, ErrThrottled
		}
	}
	ipLocked, err := s.isLocked(ctx, ipKey, now)
	if err != nil {
		return LoginResult{}, err
	}

	u, err := s.store.GetUserByUsername(ctx, username)
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return LoginResult{}, err
	}
	hash := s.dummy
	if err == nil && u.PasswordHash != "" {
		hash = u.PasswordHash
	}
	// An account with no password (OIDC-only) must never verify. The dummy
	// hash is public and its password is a known constant, so the verified
	// result is only trusted when a real password hash was checked.
	ok := VerifyPassword(password, hash) && err == nil && u.PasswordHash != ""
	if err != nil || !ok || !u.Active {
		keys := []string{ipKey}
		if userKey != "" {
			keys = append(keys, userKey)
		}
		if rerr := s.recordFailure(ctx, keys, now); rerr != nil {
			return LoginResult{}, rerr
		}
		reason := "invalid_credentials"
		if err == nil && u.PasswordHash != "" && ok && !u.Active {
			reason = "inactive"
		}
		_ = s.store.InsertAudit(ctx, s.audit(nil, u.ID, "auth.login", "session", "", "denied", fmt.Sprintf(`{"reason":%q}`, reason)))
		if ipLocked {
			return LoginResult{}, ErrThrottled
		}
		if reason == "inactive" {
			return LoginResult{}, ErrInactive
		}
		return LoginResult{}, ErrInvalidLogin
	}

	if userKey != "" {
		if err := s.clearThrottle(ctx, []string{userKey}, now); err != nil {
			return LoginResult{}, err
		}
	}
	return s.OpenSession(ctx, u, "{}")
}

// ReauthenticateForLink re-checks the signed-in user's password before a link
// flow starts. It uses the same throttle as Login: a locked user is refused, a
// wrong password counts as a failure, and a correct one clears the user's
// failures. A password-less account never verifies. The result is ErrThrottled
// when locked and ErrInvalidLogin for a wrong or missing password.
func (s *Service) ReauthenticateForLink(ctx context.Context, p *Principal, password, clientIP string) error {
	if p == nil {
		return ErrUnauthenticated
	}
	now := s.now()
	userKey := userThrottleKey(p.User.Username)
	ipKey := ipThrottleKey(clientIP)
	// The same two locks as Login: the user and the client address. A locked
	// address is refused even when the user is not, so one client cannot
	// keep guessing against the account from another address.
	locked, err := s.isLocked(ctx, userKey, now)
	if err != nil {
		return err
	}
	ipLocked, err := s.isLocked(ctx, ipKey, now)
	if err != nil {
		return err
	}
	if locked || ipLocked {
		_ = s.store.InsertAudit(ctx, s.audit(p, p.User.ID, "user.oidc_link", "user", p.User.ID, "denied", `{"reason":"throttled"}`))
		return ErrThrottled
	}
	ok := p.User.PasswordHash != "" && VerifyPassword(password, p.User.PasswordHash)
	if !ok {
		if rerr := s.recordFailure(ctx, []string{ipKey, userKey}, now); rerr != nil {
			return rerr
		}
		_ = s.store.InsertAudit(ctx, s.audit(p, p.User.ID, "user.oidc_link", "user", p.User.ID, "denied", `{"reason":"password_invalid"}`))
		return ErrInvalidLogin
	}
	return s.clearThrottle(ctx, []string{userKey}, now)
}

// OpenSession starts a session for u and audits the sign-in. detail is the
// audit detail JSON. Local and OIDC sign-in both call it, so the lifetime,
// token format and CSRF rules are identical.
func (s *Service) OpenSession(ctx context.Context, u storage.User, detail string) (LoginResult, error) {
	now := s.now()
	token, err := randomToken(32)
	if err != nil {
		return LoginResult{}, err
	}
	csrf, err := randomToken(32)
	if err != nil {
		return LoginResult{}, err
	}
	expires := now.Add(SessionAbsoluteTTL)
	if err := s.store.CreateSession(ctx, storage.Session{
		TokenHash: hashToken(token), CSRFToken: csrf, UserID: u.ID,
		CreatedAt: ts(now), LastSeenAt: ts(now), ExpiresAt: ts(expires),
	}); err != nil {
		return LoginResult{}, err
	}
	p := &Principal{User: u}
	_ = s.store.InsertAudit(ctx, s.audit(p, u.ID, "auth.login", "session", "", "success", detail))
	return LoginResult{Token: token, CSRFToken: csrf, ExpiresAt: expires, User: u}, nil
}

// Authenticate resolves a session token to a principal, enforcing absolute
// expiry, idle timeout, revocation and active status.
func (s *Service) Authenticate(ctx context.Context, token string) (*Principal, error) {
	if token == "" {
		return nil, ErrUnauthenticated
	}
	return s.AuthenticateSessionHash(ctx, hashToken(token))
}

// AuthenticateSessionHash is Authenticate for a session named by its stored
// hash. The OIDC link callback uses it, because the session cookie is not sent
// on the cross-site return from the identity provider.
func (s *Service) AuthenticateSessionHash(ctx context.Context, h string) (*Principal, error) {
	sess, err := s.store.GetSession(ctx, h)
	if err != nil {
		return nil, ErrUnauthenticated
	}
	now := s.now()
	expires, _ := time.Parse(timeLayout, sess.ExpiresAt)
	lastSeen, _ := time.Parse(timeLayout, sess.LastSeenAt)
	if sess.RevokedAt != "" || !now.Before(expires) || now.Sub(lastSeen) > SessionIdleTTL || !sess.User.Active {
		return nil, ErrUnauthenticated
	}
	if err := s.store.TouchSession(ctx, h, ts(now)); err != nil {
		return nil, err
	}
	return &Principal{User: sess.User, SessionID: h, CSRFToken: sess.CSRFToken}, nil
}

// Logout revokes the session identified by token. Revoking an already revoked
// or unknown session is a no-op.
func (s *Service) Logout(ctx context.Context, p *Principal) error {
	if p == nil {
		return nil
	}
	return s.store.RevokeSession(ctx, p.SessionID, ts(s.now()), s.audit(p, p.User.ID, "auth.logout", "session", "", "success", "{}"))
}

var (
	appearanceThemes  = map[string]bool{"system": true, "light": true, "dark": true}
	appearancePresets = map[string]bool{"console": true, "harbor": true}
	appearanceAccents = map[string]bool{"blue": true, "teal": true, "violet": true, "green": true}
	appearanceDensity = map[string]bool{"comfortable": true, "compact": true}
)

// Appearance is the per-user display preference set. Values are validated
// against closed sets before they are stored.
type Appearance struct {
	Theme   string `json:"theme"`
	Preset  string `json:"preset"`
	Accent  string `json:"accent"`
	Density string `json:"density"`
}

// DefaultAppearance is returned when a user has not saved preferences yet.
var DefaultAppearance = Appearance{Theme: "system", Preset: "console", Accent: "blue", Density: "comfortable"}

func (a Appearance) valid() bool {
	return appearanceThemes[a.Theme] && appearancePresets[a.Preset] && appearanceAccents[a.Accent] && appearanceDensity[a.Density]
}

// GetAppearance returns the caller's own appearance preferences.
func (s *Service) GetAppearance(ctx context.Context, actor *Principal) (Appearance, error) {
	if actor == nil {
		return Appearance{}, ErrUnauthenticated
	}
	a, ok, err := s.store.GetAppearance(ctx, actor.User.ID)
	if err != nil {
		return Appearance{}, err
	}
	if !ok {
		return DefaultAppearance, nil
	}
	return Appearance{Theme: a.Theme, Preset: a.Preset, Accent: a.Accent, Density: a.Density}, nil
}

// SetAppearance stores the caller's own appearance preferences. A user can only
// write their own record; the target is always the authenticated principal.
func (s *Service) SetAppearance(ctx context.Context, actor *Principal, in Appearance) (Appearance, error) {
	if actor == nil {
		return Appearance{}, ErrUnauthenticated
	}
	if !in.valid() {
		return Appearance{}, ErrInvalidInput
	}
	if err := s.store.SetAppearance(ctx, actor.User.ID, storage.Appearance{
		Theme: in.Theme, Preset: in.Preset, Accent: in.Accent, Density: in.Density,
	}, ts(s.now())); err != nil {
		return Appearance{}, err
	}
	return in, nil
}

func requireAdmin(p *Principal) error {
	if p == nil || p.User.Role != RoleAdmin {
		return ErrForbidden
	}
	return nil
}

// CreateUser lets an administrator create a local account. Admins may create
// other admins (multi-admin).
func (s *Service) CreateUser(ctx context.Context, actor *Principal, username, password, role string) (storage.User, error) {
	if err := requireAdmin(actor); err != nil {
		s.denied(ctx, actor, "user.create", "")
		return storage.User{}, err
	}
	if !validUsername(username) || ValidatePassword(password) != nil || (role != RoleAdmin && role != RoleUser) {
		return storage.User{}, ErrInvalidInput
	}
	hash, err := HashPassword(password)
	if err != nil {
		return storage.User{}, err
	}
	now := ts(s.now())
	recDays, trDays := s.newUserRetention()
	u := storage.User{
		ID: newID(), Username: username, Role: role, PasswordHash: hash,
		Active: true, CreatedAt: now, UpdatedAt: now,
		RecordingRetentionDays: recDays, TranscriptRetentionDays: trDays,
	}
	if err := s.store.CreateUser(ctx, u, s.audit(actor, u.ID, "user.create", "user", u.ID, "success", fmt.Sprintf(`{"role":%q}`, role))); err != nil {
		return storage.User{}, err
	}
	return u, nil
}

func (s *Service) ListUsers(ctx context.Context, actor *Principal) ([]storage.User, error) {
	if err := requireAdmin(actor); err != nil {
		s.denied(ctx, actor, "user.list", "")
		return nil, err
	}
	return s.store.ListUsers(ctx)
}

// UpdateUser changes role and/or active status. Deactivation revokes sessions.
func (s *Service) UpdateUser(ctx context.Context, actor *Principal, targetID string, role *string, active *bool) error {
	if err := requireAdmin(actor); err != nil {
		s.denied(ctx, actor, "user.update", targetID)
		return err
	}
	if role != nil && *role != RoleAdmin && *role != RoleUser {
		return ErrInvalidInput
	}
	if targetID == actor.User.ID && active != nil && !*active {
		return ErrForbidden
	}
	detail := "{}"
	if role != nil {
		detail = fmt.Sprintf(`{"role":%q}`, *role)
	}
	err := s.store.UpdateUser(ctx, targetID, role, active, ts(s.now()),
		s.audit(actor, targetID, "user.update", "user", targetID, "success", detail))
	if errors.Is(err, storage.ErrLastAdmin) {
		s.denied(ctx, actor, "user.update", targetID)
	}
	return err
}

// ResetPassword lets an administrator set a new password for any user and
// revokes that user's sessions.
func (s *Service) ResetPassword(ctx context.Context, actor *Principal, targetID, password string) error {
	if err := requireAdmin(actor); err != nil {
		s.denied(ctx, actor, "user.password_reset", targetID)
		return err
	}
	if ValidatePassword(password) != nil {
		return ErrInvalidInput
	}
	hash, err := HashPassword(password)
	if err != nil {
		return err
	}
	return s.store.SetPasswordHash(ctx, targetID, hash, ts(s.now()),
		s.audit(actor, targetID, "user.password_reset", "user", targetID, "success", "{}"))
}

// GetUser returns a user visible to the actor. Non-admins may only read themselves.
func (s *Service) GetUser(ctx context.Context, actor *Principal, targetID string) (storage.User, error) {
	if actor == nil {
		return storage.User{}, ErrUnauthenticated
	}
	if actor.User.ID != targetID && actor.User.Role != RoleAdmin {
		s.denied(ctx, actor, "user.read", targetID)
		return storage.User{}, ErrForbidden
	}
	u, err := s.store.GetUserByID(ctx, targetID)
	if err != nil {
		return storage.User{}, ErrForbidden
	}
	return u, nil
}

// UserSessionCounts returns, per user id, the live web sessions and the live
// OAuth grant families. A user with none is absent from the map, which reads
// as zero. Only an administrator may read them. The idle rule is the one
// AuthenticateSessionHash applies, so a count and an authentication agree.
func (s *Service) UserSessionCounts(ctx context.Context, actor *Principal) (sessions, grants map[string]int, err error) {
	if err := requireAdmin(actor); err != nil {
		return nil, nil, err
	}
	now := s.now()
	sessions, err = s.store.CountActiveSessionsByUser(ctx, ts(now), ts(now.Add(-SessionIdleTTL)))
	if err != nil {
		return nil, nil, err
	}
	grants, err = s.store.CountLiveOAuthGrantsByUser(ctx)
	if err != nil {
		return nil, nil, err
	}
	return sessions, grants, nil
}

func (s *Service) denied(ctx context.Context, actor *Principal, action, target string) {
	_ = s.store.InsertAudit(ctx, s.audit(actor, target, action, "user", target, "denied", "{}"))
}
