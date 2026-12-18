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
