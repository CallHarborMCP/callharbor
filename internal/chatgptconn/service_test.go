package chatgptconn

import (
	"context"
	"errors"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/chatgpt"
	"github.com/CallHarborMCP/callharbor/internal/chatgptsim"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
	"github.com/CallHarborMCP/callharbor/internal/storage"
	"github.com/CallHarborMCP/callharbor/internal/storage/storagetest"
	"github.com/CallHarborMCP/callharbor/internal/voicecall"
)

// fixture is one service over real SQLite, the real secrets service and a
// loopback chatgptsim. The clock is a variable the test moves.
type fixture struct {
	t     *testing.T
	ctx   context.Context
	store *storage.Store
	sec   *secrets.Service
	sim   *chatgptsim.Sim
	svc   *Service
	owner string
	clock time.Time
}

func (f *fixture) now() time.Time { return f.clock }

// setFault selects a simulator fault and fails the test if the simulator
// rejects the name. A silently ignored fault would turn a negative test into a
// happy-path test.
func (f *fixture) setFault(fault chatgptsim.Fault) {
	f.t.Helper()
	if err := f.sim.SetFault(fault); err != nil {
		f.t.Fatalf("set fault %q: %v", fault, err)
	}
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := newBareFixture(t)
	if err := f.store.CreateUser(f.ctx, storage.User{
		ID: "usr_owner", Username: "owner", Role: "user", PasswordHash: "x", Active: true,
		CreatedAt: f.stamp(), UpdatedAt: f.stamp(),
	}, storage.AuditEvent{OccurredAt: f.stamp(), ActorRole: "system", Action: "user.create", ResourceType: "user", ResourceID: "usr_owner", Outcome: "success", DetailJSON: "{}"}); err != nil {
		t.Fatal(err)
	}
	f.owner = "usr_owner"
	return f
}

// newBareFixture builds the service, secrets and simulator over an empty
// store. The HTTP tests use it so the identity setup can create the first
// administrator and the owner from real login.
func newBareFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := t.Context()
	store := storagetest.OpenMigrated(t, filepath.Join(t.TempDir(), "chatgptconn.db"))
	// The protocol client stamps token expiry from wall time, so the fixture
	// clock must start at wall time too. A fixed date would put the stored
	// expiry in the real future and hide every refresh.
	f := &fixture{t: t, ctx: ctx, store: store, clock: time.Now().UTC().Truncate(time.Second)}

	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	ring, err := secrets.NewKeyring(1, map[int][]byte{1: key})
	if err != nil {
		t.Fatal(err)
	}
	box, err := secrets.NewBox(ring)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	f.sec, err = secrets.NewService(box, store, f.now, func() string { n++; return "sec_" + string(rune('a'+n)) })
	if err != nil {
		t.Fatal(err)
	}

	f.sim, err = chatgptsim.New()
	if err != nil {
		t.Fatal(err)
	}
	base := f.sim.Start()
	t.Cleanup(f.sim.Close)
	// Six minutes is fresh at sign-in and inside the refresh window after the
	// clock moves two minutes. See forceRefresh.
	f.sim.SetAccessTTL(6 * time.Minute)
	client, err := chatgpt.New(chatgpt.Config{
		Issuer: base, APIBaseURL: base + "/v1", RedirectURI: "http://127.0.0.1:1455/auth/callback",
	})
	if err != nil {
		t.Fatal(err)
	}
	f.svc, err = New(Config{
		Store: store, Secrets: f.sec, Provider: client,
		RedirectURI: "http://127.0.0.1:1455/auth/callback", Now: f.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// forceRefresh makes the stored access token stale and the next call refresh it.
// The token is six minutes old-lived; moving the clock two minutes leaves four,
// inside the five-minute refresh skew. The refreshed token gets a one-hour
// lifetime, so a second caller after the refresh reuses it and does not refresh
// again. The protocol client stamps expiry from wall time, so the clock moves
// only a little from wall time.
func (f *fixture) forceRefresh() {
	f.t.Helper()
	f.sim.SetAccessTTL(time.Hour)
	f.sim.ExpireAccessTokens()
	f.clock = f.clock.Add(2 * time.Minute)
}

func (f *fixture) stamp() string { return f.clock.UTC().Format(storage.TimeLayout) }

// signIn runs the full paste-back sign-in and returns the connection.
func (f *fixture) signIn() Connection {
	f.t.Helper()
	auth, err := f.svc.Authorize(f.ctx, f.owner, "user")
	if err != nil {
		f.t.Fatalf("authorize: %v", err)
	}
	cb := f.browse(auth.URL)
	c, err := f.svc.Callback(f.ctx, f.owner, "user", cb)
	if err != nil {
		f.t.Fatalf("callback: %v", err)
	}
	return c
}

// browse follows the authorization URL the way a browser would through the
// sim's auto-approving authorize endpoint, and returns the callback URL that
// the redirect would carry. It does not reach the redirect target.
func (f *fixture) browse(authURL string) string {
	f.t.Helper()
	u, err := url.Parse(authURL)
	if err != nil {
		f.t.Fatal(err)
	}
	client := newNoRedirectClient()
	resp, err := client.Get(u.String())
	if err != nil {
		f.t.Fatalf("authorize request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	loc, err := resp.Location()
	if err != nil {
		f.t.Fatalf("no redirect from authorize: %v", err)
	}
	return loc.String()
}

func (f *fixture) connection() storage.ChatGPTConnection {
	f.t.Helper()
	c, err := f.store.GetChatGPTConnection(f.ctx, f.owner)
	if err != nil {
		f.t.Fatalf("get connection: %v", err)
	}
	return c
}

func (f *fixture) secretCount() int {
	f.t.Helper()
	n, err := f.store.CountSecrets(f.ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	return n
}

func TestStatusNotConnectedBeforeSignIn(t *testing.T) {
	f := newFixture(t)
	c, err := f.svc.Status(f.ctx, f.owner)
	if err != nil {
		t.Fatal(err)
	}
	if c.Status != StatusNotConnected {
		t.Fatalf("status = %q, want not_connected", c.Status)
	}
}

func TestSignInConnectsAndStoresOneCredential(t *testing.T) {
	f := newFixture(t)
	c := f.signIn()
	if c.Status != storage.ChatGPTStatusConnected || !c.PlanUsageEnabled {
		t.Fatalf("connection = %+v, want connected with plan usage", c)
	}
	row := f.connection()
	if row.ClientID == "" || row.CredentialsSecretID == "" || row.Subject == "" {
		t.Fatalf("row missing registration or credential: %+v", row)
	}
	if !strings.Contains(row.Scopes, chatgpt.PlanUsageScope) {
		t.Fatalf("scopes %q lack plan usage", row.Scopes)
	}
	if got := f.secretCount(); got != 1 {
		t.Fatalf("secrets = %d, want one credential", got)
	}
	if tok, err := f.svc.AccessToken(f.ctx, f.owner); err != nil || !f.sim.ValidAccessToken(tok) {
		t.Fatalf("access token not valid at the sim: %v", err)
	}
}

func TestStateReplayIsRefused(t *testing.T) {
	f := newFixture(t)
	auth, err := f.svc.Authorize(f.ctx, f.owner, "user")
	if err != nil {
		t.Fatal(err)
	}
	cb := f.browse(auth.URL)
	if _, err := f.svc.Callback(f.ctx, f.owner, "user", cb); err != nil {
		t.Fatalf("first callback: %v", err)
	}
	if _, err := f.svc.Callback(f.ctx, f.owner, "user", cb); !errors.Is(err, ErrInvalidCallback) {
		t.Fatalf("replay = %v, want ErrInvalidCallback", err)
	}
}

func TestExpiredAttemptIsRefused(t *testing.T) {
	f := newFixture(t)
	auth, err := f.svc.Authorize(f.ctx, f.owner, "user")
	if err != nil {
		t.Fatal(err)
	}
	cb := f.browse(auth.URL)
	f.clock = f.clock.Add(attemptTTL + time.Second)
	if _, err := f.svc.Callback(f.ctx, f.owner, "user", cb); !errors.Is(err, ErrInvalidCallback) {
		t.Fatalf("expired = %v, want ErrInvalidCallback", err)
	}
}

func TestOtherUsersStateIsRefused(t *testing.T) {
	f := newFixture(t)
	auth, err := f.svc.Authorize(f.ctx, f.owner, "user")
	if err != nil {
		t.Fatal(err)
	}
	cb := f.browse(auth.URL)
	if _, err := f.svc.Callback(f.ctx, "usr_other", "user", cb); !errors.Is(err, ErrInvalidCallback) {
		t.Fatalf("other user = %v, want ErrInvalidCallback", err)
	}
}

func TestAccessDeniedIsRefusedAndSpendsTheAttempt(t *testing.T) {
	f := newFixture(t)
	auth, err := f.svc.Authorize(f.ctx, f.owner, "user")
	if err != nil {
		t.Fatal(err)
	}
	f.setFault(chatgptsim.FaultAccessDenied)
	denied := f.browse(auth.URL)
	f.setFault(chatgptsim.FaultNone)
	if _, err := f.svc.Callback(f.ctx, f.owner, "user", denied); !errors.Is(err, ErrInvalidCallback) {
		t.Fatalf("denied = %v, want ErrInvalidCallback", err)
	}
}

func TestPendingAttemptLimitIsRateLimited(t *testing.T) {
	f := newFixture(t)
	for i := 0; i < maxPendingAttempts; i++ {
		if _, err := f.svc.Authorize(f.ctx, f.owner, "user"); err != nil {
			t.Fatalf("authorize %d: %v", i, err)
		}
	}
	if _, err := f.svc.Authorize(f.ctx, f.owner, "user"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("over limit = %v, want ErrRateLimited", err)
	}
}

func TestModelsListsTheCatalog(t *testing.T) {
	f := newFixture(t)
	f.signIn()
	list, err := f.svc.Models(f.ctx, f.owner)
	if err != nil {
		t.Fatalf("models: %v", err)
	}
	if len(list.Models) == 0 {
		t.Fatal("models empty")
	}
	if list.FetchedAt == "" {
		t.Fatal("fetched_at missing")
	}
}

func TestModelsNotConnected(t *testing.T) {
	f := newFixture(t)
	if _, err := f.svc.Models(f.ctx, f.owner); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("models before sign-in = %v, want ErrNotConnected", err)
	}
}

func TestAccessTokenNotConnectedMapsToVoicecallSentinel(t *testing.T) {
	f := newFixture(t)
	if _, err := f.svc.AccessToken(f.ctx, f.owner); !errors.Is(err, voicecall.ErrChatGPTNotConnected) {
		t.Fatalf("token before sign-in = %v, want voicecall.ErrChatGPTNotConnected", err)
	}
}

func TestRefreshRotatesAndStoresInPlace(t *testing.T) {
	f := newFixture(t)
	f.signIn()
	before := f.connection()
	f.forceRefresh()
	tok, err := f.svc.AccessToken(f.ctx, f.owner)
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if !f.sim.ValidAccessToken(tok) {
		t.Fatal("refreshed token not valid at the sim")
	}
	after := f.connection()
	if after.CredentialsSecretID != before.CredentialsSecretID {
		t.Fatal("refresh changed the secret id; it must rotate in place")
	}
	if f.secretCount() != 1 {
		t.Fatalf("secrets = %d after refresh, want 1", f.secretCount())
	}
}

func TestConcurrentRefreshIsSerialized(t *testing.T) {
	f := newFixture(t)
	f.signIn()
	f.forceRefresh()
	before := f.sim.Counts().RefreshGrants

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := f.svc.AccessToken(f.ctx, f.owner); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent token: %v", err)
	}
	if got := f.sim.Counts().RefreshGrants - before; got != 1 {
		t.Fatalf("refresh grants = %d, want exactly one", got)
	}
}

func TestRefreshReuseMarksReauthRequired(t *testing.T) {
	f := newFixture(t)
	f.signIn()
	f.setFault(chatgptsim.FaultRefreshInvalidGrant)
	f.forceRefresh()
	if _, err := f.svc.AccessToken(f.ctx, f.owner); !errors.Is(err, voicecall.ErrChatGPTReauthRequired) {
		t.Fatalf("terminal refresh = %v, want ErrChatGPTReauthRequired", err)
	}
	row := f.connection()
	if row.Status != storage.ChatGPTStatusReauthRequired || row.CredentialsSecretID != "" {
		t.Fatalf("row = %+v, want reauth_required with no credential", row)
	}
	if f.secretCount() != 0 {
		t.Fatalf("secrets = %d after terminal refresh, want 0", f.secretCount())
	}
}

func TestReconnectReusesIssuedClientID(t *testing.T) {
	f := newFixture(t)
	first := f.signIn()
	_ = first
	issued := f.connection().ClientID
	regsBefore := f.sim.Counts().Registrations

	f.setFault(chatgptsim.FaultRefreshInvalidGrant)
	f.forceRefresh()
	_, _ = f.svc.AccessToken(f.ctx, f.owner)
	f.setFault(chatgptsim.FaultNone)

	f.signIn()
	if got := f.connection().ClientID; got != issued {
		t.Fatalf("client id %q, want reused %q", got, issued)
	}
	if got := f.sim.Counts().Registrations - regsBefore; got != 0 {
		t.Fatalf("reconnect registered %d new clients, want 0", got)
	}
}

func TestWrongAccountOnReauthIsConflict(t *testing.T) {
	f := newFixture(t)
	f.signIn()
	f.sim.SetSubject("sim-user-2", "other@example.test")
	auth, err := f.svc.Authorize(f.ctx, f.owner, "user")
	if err != nil {
		t.Fatal(err)
	}
	cb := f.browse(auth.URL)
	if _, err := f.svc.Callback(f.ctx, f.owner, "user", cb); !errors.Is(err, ErrConflict) {
		t.Fatalf("wrong account = %v, want ErrConflict", err)
	}
	if row := f.connection(); row.Status != storage.ChatGPTStatusConnected {
		t.Fatalf("saved connection changed to %q on conflict", row.Status)
	}
}

func TestDisconnectRevokesAndClearsLocally(t *testing.T) {
	f := newFixture(t)
	f.signIn()
	revBefore := f.sim.Counts().Revocations
	c, remote, err := f.svc.Disconnect(f.ctx, f.owner, "user")
	if err != nil {
		t.Fatalf("disconnect: %v", err)
	}
	if remote != RevocationConfirmed {
		t.Fatalf("remote = %q, want confirmed", remote)
	}
	if got := f.sim.Counts().Revocations - revBefore; got != 1 {
		t.Fatalf("revocations = %d, want 1", got)
	}
	if c.Status != storage.ChatGPTStatusDisconnected {
		t.Fatalf("status = %q, want disconnected", c.Status)
	}
	if f.secretCount() != 0 {
		t.Fatalf("secrets = %d after disconnect, want 0", f.secretCount())
	}
	if _, err := f.svc.AccessToken(f.ctx, f.owner); !errors.Is(err, voicecall.ErrChatGPTNotConnected) {
		t.Fatalf("token after disconnect = %v, want ErrChatGPTNotConnected", err)
	}
}

// A local secrets fault (no master key) is transient. The status stays
// connected, the saved credential is kept, and the resolver sees unavailable.
func TestSecretsFaultIsTransientAndKeepsStatus(t *testing.T) {
	f := newFixture(t)
	f.signIn()
	before := f.connection()
	// Expire the token so the next use must read the credential, then break the
	// key. The row and the secret are untouched; only the key is unavailable.
	f.forceRefresh()
	f.svc.sec = secrets.NewUnkeyedService(f.store, f.now, func() string { return "x" })

	_, err := f.svc.AccessToken(f.ctx, f.owner)
	if !errors.Is(err, voicecall.ErrChatGPTUnavailable) {
		t.Fatalf("token with no master key = %v, want ErrChatGPTUnavailable", err)
	}
	after := f.connection()
	if after.Status != storage.ChatGPTStatusConnected {
		t.Fatalf("status = %s after a local key fault, want connected", after.Status)
	}
	if after.CredentialsSecretID != before.CredentialsSecretID {
		t.Fatalf("credential reference changed on a transient fault")
	}
	if f.secretCount() == 0 {
		t.Fatalf("credential deleted on a transient fault")
	}
}

// A stored credential that cannot be decoded is unusable, so the row moves to
// reauth_required, consistent with GET. The schema forbids a connected row with
// no credential, so the damage is made inside the secret: its plaintext is
// replaced with something that is not a credential document.
func TestUndecodableCredentialMovesToReauth(t *testing.T) {
	f := newFixture(t)
	f.signIn()
	c := f.connection()
	if err := f.sec.Replace(f.ctx, f.owner, c.CredentialsSecretID, secrets.PurposeChatGPTCredentials, []byte("not json")); err != nil {
		t.Fatal(err)
	}
	f.forceRefresh()

	_, err := f.svc.AccessToken(f.ctx, f.owner)
	if !errors.Is(err, voicecall.ErrChatGPTReauthRequired) {
		t.Fatalf("token with undecodable credential = %v, want ErrChatGPTReauthRequired", err)
	}
	row := f.connection()
	if row.Status != storage.ChatGPTStatusReauthRequired || row.CredentialsSecretID != "" {
		t.Fatalf("row = %+v, want reauth_required with no credential", row)
	}
}

// A plan_usage_disabled connection is reauth-required for inference, not
// not-connected. The resolver then reports chatgpt_reauth_required.
func TestPlanUsageDisabledIsReauthRequiredForInference(t *testing.T) {
	f := newFixture(t)
	f.setFault(chatgptsim.FaultNoPlanScope)
	f.signIn()
	if c := f.connection(); c.Status != storage.ChatGPTStatusPlanUsageDisabled {
		t.Fatalf("status = %s, want plan_usage_disabled", c.Status)
	}
	f.setFault(chatgptsim.FaultNone)

	_, err := f.svc.AccessToken(f.ctx, f.owner)
	if !errors.Is(err, voicecall.ErrChatGPTReauthRequired) {
		t.Fatalf("token with plan usage disabled = %v, want ErrChatGPTReauthRequired", err)
	}
	if errors.Is(err, voicecall.ErrChatGPTNotConnected) {
		t.Fatalf("plan usage disabled must not report not_connected")
	}
}

// A connected row whose saved scopes lack plan usage is reauth-required for
// inference, and the row is moved to reauth_required with its credential
// removed, as any unusable sign-in is.
func TestMissingPlanScopeIsReauthRequired(t *testing.T) {
	f := newFixture(t)
	f.signIn()
	c := f.connection()
	c.Scopes = "openid email profile"
	if err := f.store.UpsertChatGPTConnection(f.ctx, c, nil); err != nil {
		t.Fatal(err)
	}

	_, err := f.svc.AccessToken(f.ctx, f.owner)
	if !errors.Is(err, voicecall.ErrChatGPTReauthRequired) {
		t.Fatalf("token without plan scope = %v, want ErrChatGPTReauthRequired", err)
	}
	if errors.Is(err, voicecall.ErrChatGPTNotConnected) {
		t.Fatalf("missing plan scope must not report not_connected")
	}
	row := f.connection()
	if row.Status != storage.ChatGPTStatusReauthRequired || row.CredentialsSecretID != "" {
		t.Fatalf("row = %+v, want reauth_required with no credential", row)
	}
}

// invalidClientProvider wraps the real provider and makes Refresh fail with
// invalid_client. The simulator has no such fault, and it must not be edited,
// so the refusal is injected at this seam.
type invalidClientProvider struct {
	Provider
}

func (invalidClientProvider) Refresh(_ context.Context, _, _ string) (chatgpt.Tokens, error) {
	return chatgpt.Tokens{}, chatgpt.ErrInvalidClient
}

// An invalid_client refresh is a server fault. It keeps the credential and
// reports the transient sentinel to the resolver.
func TestInvalidClientRefreshKeepsCredential(t *testing.T) {
	f := newFixture(t)
	f.signIn()
	before := f.connection()
	f.svc.provider = invalidClientProvider{Provider: f.svc.provider}
	f.forceRefresh()

	_, err := f.svc.AccessToken(f.ctx, f.owner)
	if !errors.Is(err, voicecall.ErrChatGPTUnavailable) {
		t.Fatalf("invalid_client refresh = %v, want ErrChatGPTUnavailable", err)
	}
	after := f.connection()
	if after.Status != storage.ChatGPTStatusConnected || after.CredentialsSecretID != before.CredentialsSecretID {
		t.Fatalf("row = %+v, want connected with the credential kept", after)
	}
}

// A sign-in the provider rejects with invalid_client is misconfigured, not a
// provider outage, and maps to ErrMisconfigured.
func TestProviderErrorMapsInvalidClientToMisconfigured(t *testing.T) {
	if err := providerError(chatgpt.ErrInvalidClient); !errors.Is(err, ErrMisconfigured) {
		t.Fatalf("invalid_client = %v, want ErrMisconfigured", err)
	}
	if err := providerError(chatgpt.ErrUnavailable); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("unavailable = %v, want ErrUnavailable", err)
	}
}

// A local credential-store failure on sign-in is storage-unavailable, not a
// provider outage.
func TestStorageFailureMapsToStorageUnavailable(t *testing.T) {
	err := providerStorageError(secrets.ErrNoMasterKey)
	if !errors.Is(err, ErrStorageUnavailable) || !errors.Is(err, secrets.ErrNoMasterKey) {
		t.Fatalf("storage error = %v, want ErrStorageUnavailable wrapping ErrNoMasterKey", err)
	}
	if errors.Is(err, ErrUnavailable) {
		t.Fatalf("a local storage fault must not read as a provider outage")
	}
}

// A provider 401 on the models route moves the row to reauth_required under the
// lock, so it never stays connected with a dead token.
func TestModels401MovesConnectionToReauth(t *testing.T) {
	f := newFixture(t)
	f.signIn()
	f.setFault(chatgptsim.FaultModels401)

	_, err := f.svc.Models(f.ctx, f.owner)
	if !errors.Is(err, ErrReauthRequired) {
		t.Fatalf("models with refused token = %v, want ErrReauthRequired", err)
	}
	row := f.connection()
	if row.Status != storage.ChatGPTStatusReauthRequired || row.CredentialsSecretID != "" {
		t.Fatalf("row = %+v, want reauth_required with no credential after a 401", row)
	}
	if f.secretCount() != 0 {
		t.Fatalf("secrets = %d after a models 401, want 0", f.secretCount())
	}
	if n := len(f.auditRows(t, "chatgpt_connection.reauth_required")); n != 1 {
		t.Fatalf("reauth audit rows after models 401 = %d, want 1", n)
	}
}

// When a refresh replaces the token while a models call is in flight, the 401
// from the old token must not move the row to reauth. The call gets a transient
// error and the next call uses the fresh token.
func TestModels401AfterConcurrentRefreshDoesNotClobber(t *testing.T) {
	f := newFixture(t)
	f.signIn()
	f.forceRefresh()
	// The provider refuses the token used for the models call. Before the
	// refusal is handled, a refresh stores a new expiry, as it would in parallel.
	f.svc.provider = refreshDuring401{Provider: f.svc.provider, fixture: f}
	f.setFault(chatgptsim.FaultModels401)

	_, err := f.svc.Models(f.ctx, f.owner)
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("models after a concurrent refresh = %v, want transient ErrUnavailable", err)
	}
	if row := f.connection(); row.Status != storage.ChatGPTStatusConnected {
		t.Fatalf("row = %+v, want still connected after a concurrent refresh", row)
	}
}

// When the access token is due, the models call refreshes inside AccessToken and
// the provider then refuses the request. That 401 must not move a connection that
// is still usable to reauth_required; the call gets a transient error.
func TestModels401AfterRefreshInsideCallDoesNotClobber(t *testing.T) {
	f := newFixture(t)
	f.signIn()
	f.forceRefresh()
	f.setFault(chatgptsim.FaultModels401)

	_, err := f.svc.Models(f.ctx, f.owner)
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("models after an in-call refresh = %v, want transient ErrUnavailable", err)
	}
	if row := f.connection(); row.Status != storage.ChatGPTStatusConnected {
		t.Fatalf("row = %+v, want still connected after an in-call refresh", row)
	}
}

// refreshDuring401 writes a newer expiry into the stored row as the models call
// is refused, which is the state a parallel refresh leaves behind.
type refreshDuring401 struct {
	Provider
	fixture *fixture
}

func (p refreshDuring401) ListModels(ctx context.Context, tok string) ([]chatgpt.Model, error) {
	c, err := p.fixture.store.GetChatGPTConnection(ctx, p.fixture.owner)
	if err != nil {
		return nil, err
	}
	c.AccessExpiresAt = p.fixture.stamp()
	if err := p.fixture.store.UpsertChatGPTConnection(ctx, c, nil); err != nil {
		return nil, err
	}
	return p.Provider.ListModels(ctx, tok)
}

// The unlocked first pass must not write a state transition. A connection with
// no plan scope needs reauth, but the unlocked check only defers: the row stays
// connected until the locked pass decides.
func TestUnlockedPassDefersReauthTransition(t *testing.T) {
	f := newFixture(t)
	f.signIn()
	c := f.connection()
	c.Scopes = "openid email profile"
	if err := f.store.UpsertChatGPTConnection(f.ctx, c, nil); err != nil {
		t.Fatal(err)
	}

	tok, ok, err := f.svc.usableToken(f.ctx, f.owner, f.now(), false)
	if tok != "" || ok || err != nil {
		t.Fatalf("unlocked pass = (%q, %v, %v), want deferral (\"\", false, nil)", tok, ok, err)
	}
	if row := f.connection(); row.Status != storage.ChatGPTStatusConnected || row.CredentialsSecretID == "" {
		t.Fatalf("unlocked pass changed the row: %+v", row)
	}
	if n := len(f.auditRows(t, "chatgpt_connection.reauth_required")); n != 0 {
		t.Fatalf("unlocked pass wrote %d reauth audit rows, want 0", n)
	}
}

// A request waiting for the owner lock must return when its own context ends,
// not when the holder finishes. The holder stands in for a provider call that is
// still running. The waiter is cancelled, and it must return at once with the
// transient error and without changing the connection.
func TestLockWaiterReturnsWhenItsContextEnds(t *testing.T) {
	f := newFixture(t)
	f.signIn()
	before := f.connection()

	unlock, ok := f.svc.locks.lock(f.ctx, f.owner)
	if !ok {
		t.Fatal("could not take the owner lock")
	}
	defer unlock()

	ctx, cancel := context.WithCancel(f.ctx)
	done := make(chan error, 1)
	go func() {
		_, _, err := f.svc.Disconnect(ctx, f.owner, "owner")
		done <- err
	}()
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("cancelled waiter = %v, want ErrUnavailable", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled waiter stayed blocked behind the lock holder")
	}
	if after := f.connection(); after.Status != before.Status || after.CredentialsSecretID != before.CredentialsSecretID {
		t.Fatalf("cancelled waiter changed the connection: %+v -> %+v", before, after)
	}
}

// auditRows returns the audit rows for one action, for the fixture owner.
func (f *fixture) auditRows(t *testing.T, action string) []storage.AuditRow {
	t.Helper()
	rows, err := f.store.ListAuditEvents(f.ctx, storage.AuditFilter{Action: action}, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestDisconnectWithoutCredentialIsNotNeeded(t *testing.T) {
	f := newFixture(t)
	_, remote, err := f.svc.Disconnect(f.ctx, f.owner, "user")
	if err != nil {
		t.Fatal(err)
	}
	if remote != RevocationNotNeeded {
		t.Fatalf("remote = %q, want not_needed", remote)
	}
}

func TestMissingScopeDisablesPlanUsageAndKeepsNoCredential(t *testing.T) {
	f := newFixture(t)
	f.setFault(chatgptsim.FaultNoPlanScope)
	auth, err := f.svc.Authorize(f.ctx, f.owner, "user")
	if err != nil {
		t.Fatal(err)
	}
	cb := f.browse(auth.URL)
	f.setFault(chatgptsim.FaultNone)
	c, err := f.svc.Callback(f.ctx, f.owner, "user", cb)
	if err != nil {
		t.Fatalf("callback: %v", err)
	}
	if c.Status != storage.ChatGPTStatusPlanUsageDisabled || c.PlanUsageEnabled {
		t.Fatalf("connection = %+v, want plan_usage_disabled", c)
	}
	if f.secretCount() != 0 {
		t.Fatalf("secrets = %d for a plan-disabled account, want 0", f.secretCount())
	}
}

// of times. The failure is deterministic: no timing, no load.
type flakyReplaces struct {
	Secrets
	failures int
}

func (s *flakyReplaces) Replace(ctx context.Context, owner, id, purpose string, plaintext []byte) error {
	if s.failures > 0 {
		s.failures--
		return errors.New("injected replace failure")
	}
	return s.Secrets.Replace(ctx, owner, id, purpose, plaintext)
}

// withFlakyReplace installs a Replace wrapper that fails n times.
func (f *fixture) withFlakyReplace(n int) *flakyReplaces {
	w := &flakyReplaces{Secrets: f.svc.sec, failures: n}
	f.svc.sec = w
	return w
}

// A refresh whose rotated tokens cannot be stored once is retried, and the retry
// stores them. The owner stays connected, and the caller gets a token.
func TestRefreshPersistRetrySucceeds(t *testing.T) {
	f := newFixture(t)
	f.signIn()
	f.forceRefresh()
	w := f.withFlakyReplace(1)

	tok, err := f.svc.AccessToken(f.ctx, f.owner)
	if err != nil {
		t.Fatalf("token after one failed write = %v, want success on retry", err)
	}
	if tok == "" {
		t.Fatal("empty token")
	}
	if w.failures != 0 {
		t.Fatalf("injected failure not consumed: %d left", w.failures)
	}
	if c := f.connection(); c.Status != storage.ChatGPTStatusConnected {
		t.Fatalf("status = %q after a retried write, want connected", c.Status)
	}
}

// When the rotated tokens cannot be stored even after the retry, the connection
// moves honestly to reauth_required: the credential reference is
// cleared, the secret is deleted, the transition is audited, and the caller gets
// ErrChatGPTReauthRequired rather than unavailable.
func TestRefreshPersistFailureMovesToReauth(t *testing.T) {
	f := newFixture(t)
	f.signIn()
	oldSecret := f.connection().CredentialsSecretID
	f.forceRefresh()
	f.withFlakyReplace(2)

	_, err := f.svc.AccessToken(f.ctx, f.owner)
	if !errors.Is(err, voicecall.ErrChatGPTReauthRequired) {
		t.Fatalf("token after two failed writes = %v, want ErrChatGPTReauthRequired", err)
	}
	c := f.connection()
	if c.Status != storage.ChatGPTStatusReauthRequired {
		t.Fatalf("status = %q, want reauth_required", c.Status)
	}
	if c.CredentialsSecretID != "" {
		t.Fatal("credential reference kept after the transition")
	}
	if c.CredentialsSecretID == oldSecret && oldSecret != "" {
		t.Fatal("credential reference still names the old secret")
	}
	if n := f.auditCount("chatgpt_connection.reauth_required"); n == 0 {
		t.Fatal("reauth_required transition not audited")
	}
}

// A refresh whose ID token cannot be verified because the JWKS is down still
// keeps the rotated tokens. The token endpoint has already rotated the refresh
// token, so dropping it would strand the owner. The new access token is
// returned, the rotated refresh token is persisted, and the next refresh uses
// it. The fresh provider client has not loaded the key set, so the outage
// reaches the refresh.
func TestRefreshWithJWKSOutageKeepsRotatedTokens(t *testing.T) {
	f := newFixture(t)
	f.signIn()
	saved := f.connection()
	oldCred, err := f.svc.readCredentials(f.ctx, f.owner, saved.CredentialsSecretID)
	if err != nil {
		t.Fatal(err)
	}
	f.sim.SetRefreshIDToken(true, false)
	f.forceRefresh()
	f.setFault(chatgptsim.FaultJWKS5xx)
	fresh, err := chatgpt.New(chatgpt.Config{
		Issuer: f.sim.Base(), APIBaseURL: f.sim.Base() + "/v1", RedirectURI: "http://127.0.0.1:1455/auth/callback",
	})
	if err != nil {
		t.Fatal(err)
	}
	f.svc.provider = fresh

	tok, err := f.svc.AccessToken(f.ctx, f.owner)
	if err != nil {
		t.Fatalf("token with JWKS outage during refresh = %v, want the refreshed access token", err)
	}
	if tok == "" {
		t.Fatal("empty access token")
	}
	c := f.connection()
	if c.Status != storage.ChatGPTStatusConnected {
		t.Fatalf("status = %q, want connected", c.Status)
	}
	if c.CredentialsSecretID != saved.CredentialsSecretID {
		t.Fatal("credential secret id changed, want the same secret rewritten in place")
	}
	newCred, err := f.svc.readCredentials(f.ctx, f.owner, c.CredentialsSecretID)
	if err != nil {
		t.Fatal(err)
	}
	if newCred.RefreshToken == "" || newCred.RefreshToken == oldCred.RefreshToken {
		t.Fatal("rotated refresh token was not persisted")
	}

	// The next refresh must spend the rotated token. The simulator accepts only
	// the newest refresh token, so the old one would be refused as reuse.
	f.sim.SetRefreshIDToken(false, false)
	f.setFault(chatgptsim.FaultNone)
	f.forceRefresh()
	if _, err := f.svc.AccessToken(f.ctx, f.owner); err != nil {
		t.Fatalf("second refresh with the persisted token = %v, want success", err)
	}
}

// A refresh that no longer grants plan usage moves the connection to
// plan_usage_disabled, and the change is audited. Inference then needs a new
// sign-in, so the call resolves to reauth required, not a usable token.
func TestRefreshScopeDropMovesToPlanUsageDisabled(t *testing.T) {
	f := newFixture(t)
	f.signIn()
	f.setFault(chatgptsim.FaultNoPlanScope)
	f.forceRefresh()

	_, err := f.svc.AccessToken(f.ctx, f.owner)
	if !errors.Is(err, voicecall.ErrChatGPTReauthRequired) {
		t.Fatalf("token after scope drop = %v, want ErrChatGPTReauthRequired", err)
	}
	c := f.connection()
	if c.Status != storage.ChatGPTStatusPlanUsageDisabled {
		t.Fatalf("status = %q after scope drop, want plan_usage_disabled", c.Status)
	}
	if n := f.auditCount("chatgpt_connection.plan_usage_disabled"); n == 0 {
		t.Fatal("scope drop not audited")
	}
}

// Refresh-time subject: a refresh whose ID token names a different account is
// not this owner's sign-in, so the tokens are not kept and the owner must sign
// in again. The provider wrapper stands in for a refresh that names another
// subject, since the simulator refreshes only for the signed-in account.
func TestRefreshSubjectMismatchMovesToReauth(t *testing.T) {
	f := newFixture(t)
	f.signIn()
	f.forceRefresh()
	f.svc.provider = subjectSwapProvider{Provider: f.svc.provider, subject: "someone-else"}

	_, err := f.svc.AccessToken(f.ctx, f.owner)
	if !errors.Is(err, voicecall.ErrChatGPTReauthRequired) {
		t.Fatalf("token after subject mismatch = %v, want ErrChatGPTReauthRequired", err)
	}
	if c := f.connection(); c.Status != storage.ChatGPTStatusReauthRequired {
		t.Fatalf("status = %q, want reauth_required", c.Status)
	}
}

// subjectSwapProvider reports a different verified subject on refresh.
type subjectSwapProvider struct {
	Provider
	subject string
}

func (p subjectSwapProvider) Refresh(ctx context.Context, clientID, refresh string) (chatgpt.Tokens, error) {
	toks, err := p.Provider.Refresh(ctx, clientID, refresh)
	if err != nil {
		return toks, err
	}
	toks.Subject = p.subject
	return toks, nil
}

// An explicit disconnect ends the account binding. The next sign-in starts a
// fresh registration and may complete with a different account, which replaces
// the client id, subject and email.
func TestDisconnectThenDifferentAccountSignIn(t *testing.T) {
	f := newFixture(t)
	f.signIn()
	if _, _, err := f.svc.Disconnect(f.ctx, f.owner, "user"); err != nil {
		t.Fatalf("disconnect: %v", err)
	}
	if c := f.connection(); c.ClientID != "" || c.Subject != "" {
		t.Fatalf("disconnect kept the account binding: client=%q subject=%q", c.ClientID, c.Subject)
	}

	f.sim.SetSubject("sim-user-2", "other@example.test")
	regsBefore := f.sim.Counts().Registrations
	auth, err := f.svc.Authorize(f.ctx, f.owner, "user")
	if err != nil {
		t.Fatalf("authorize after disconnect: %v", err)
	}
	// The simulator counts a registration when the browser reaches /authorize
	// with the dynamic client, so the count is read after the browse step.
	cb := f.browse(auth.URL)
	if got := f.sim.Counts().Registrations - regsBefore; got != 1 {
		t.Fatalf("registrations after disconnect = %d, want a fresh registration", got)
	}
	if _, err := f.svc.Callback(f.ctx, f.owner, "user", cb); err != nil {
		t.Fatalf("sign-in with a different account after disconnect = %v, want success", err)
	}
	c := f.connection()
	if c.Status != storage.ChatGPTStatusConnected || c.Email != "other@example.test" {
		t.Fatalf("connection after switch = status %q email %q", c.Status, c.Email)
	}
}

// A reauthorization from reauth_required keeps the saved account binding. A
// different account is still refused with ErrConflict.
func TestReauthFromReauthRequiredRefusesDifferentAccount(t *testing.T) {
	f := newFixture(t)
	f.signIn()
	f.forceRefresh()
	f.setFault(chatgptsim.FaultRefreshInvalidGrant)
	_, err := f.svc.AccessToken(f.ctx, f.owner)
	if !errors.Is(err, voicecall.ErrChatGPTReauthRequired) {
		t.Fatalf("refresh with invalid grant = %v, want reauth", err)
	}
	if c := f.connection(); c.Status != storage.ChatGPTStatusReauthRequired {
		t.Fatalf("status = %q, want reauth_required", c.Status)
	}

	f.setFault(chatgptsim.FaultNone)
	f.sim.SetSubject("sim-user-2", "other@example.test")
	auth, err := f.svc.Authorize(f.ctx, f.owner, "user")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Callback(f.ctx, f.owner, "user", f.browse(auth.URL)); !errors.Is(err, ErrConflict) {
		t.Fatalf("different account from reauth_required = %v, want ErrConflict", err)
	}
	if c := f.connection(); c.Status != storage.ChatGPTStatusReauthRequired {
		t.Fatalf("status = %q after refused reauth, want reauth_required", c.Status)
	}
}

// The reauth transition is audited with the fixed detail and the owner as the
// resource, and no token text appears in the audit row.
func TestReauthTransitionIsAudited(t *testing.T) {
	f := newFixture(t)
	f.signIn()
	f.setFault(chatgptsim.FaultRefreshInvalidGrant)
	f.forceRefresh()
	if _, err := f.svc.AccessToken(f.ctx, f.owner); !errors.Is(err, voicecall.ErrChatGPTReauthRequired) {
		t.Fatalf("terminal refresh = %v, want ErrChatGPTReauthRequired", err)
	}

	rows := f.auditRows(t, "chatgpt_connection.reauth_required")
	if len(rows) != 1 {
		t.Fatalf("reauth audit rows = %d, want exactly 1", len(rows))
	}
	r := rows[0]
	if r.Outcome != "success" || r.ResourceType != "chatgpt_connection" || r.ResourceID != f.owner {
		t.Fatalf("reauth audit = %+v, want success on chatgpt_connection/%s", r, f.owner)
	}
	if r.DetailJSON != "{}" {
		t.Fatalf("reauth audit detail = %q, want fixed {}", r.DetailJSON)
	}
}

// auditCount counts successful audit rows for one action.
func (f *fixture) auditCount(action string) int {
	f.t.Helper()
	n, err := f.store.CountAuditEvents(f.ctx, action, "success")
	if err != nil {
		f.t.Fatalf("count audit %s: %v", action, err)
	}
	return n
}
