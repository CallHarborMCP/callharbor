package chatgptconn

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/chatgpt"
	"github.com/CallHarborMCP/callharbor/internal/chatgptsim"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
	"github.com/CallHarborMCP/callharbor/internal/storage"
	"github.com/CallHarborMCP/callharbor/internal/voicecall"
)

// Item 1: a local secrets fault (no master key) is transient. The status stays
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

// Item 1: a stored credential that cannot be decoded is unusable, so the row
// moves to reauth_required, consistent with GET. The schema forbids a connected
// row with no credential, so the damage is made inside the secret: its plaintext
// is replaced with something that is not a credential document.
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

// Item 2: the reauth transition is audited with the fixed detail and the owner
// as the resource, and no token text appears in the audit row.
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

// Item 3: a provider 401 on the models route moves the row to reauth_required
// under the lock, so it never stays connected with a dead token.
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

// Item 4: a plan_usage_disabled connection is reauth-required for inference,
// not not-connected. The resolver then reports chatgpt_reauth_required.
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

// invalidClientProvider wraps the real provider and makes Refresh fail with
// invalid_client. The simulator has no such fault, and it must not be edited,
// so the refusal is injected at this seam.
type invalidClientProvider struct {
	Provider
}

func (invalidClientProvider) Refresh(_ context.Context, _, _ string) (chatgpt.Tokens, error) {
	return chatgpt.Tokens{}, chatgpt.ErrInvalidClient
}

// Item 5: an invalid_client refresh is a server fault. It keeps the credential
// and reports the transient sentinel to the resolver.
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

// Item 5: a sign-in the provider rejects with invalid_client is misconfigured,
// not a provider outage, and maps to ErrMisconfigured.
func TestProviderErrorMapsInvalidClientToMisconfigured(t *testing.T) {
	if err := providerError(chatgpt.ErrInvalidClient); !errors.Is(err, ErrMisconfigured) {
		t.Fatalf("invalid_client = %v, want ErrMisconfigured", err)
	}
	if err := providerError(chatgpt.ErrUnavailable); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("unavailable = %v, want ErrUnavailable", err)
	}
}

// Item 5: a local credential-store failure on sign-in is storage-unavailable,
// not a provider outage.
func TestStorageFailureMapsToStorageUnavailable(t *testing.T) {
	err := providerStorageError(secrets.ErrNoMasterKey)
	if !errors.Is(err, ErrStorageUnavailable) || !errors.Is(err, secrets.ErrNoMasterKey) {
		t.Fatalf("storage error = %v, want ErrStorageUnavailable wrapping ErrNoMasterKey", err)
	}
	if errors.Is(err, ErrUnavailable) {
		t.Fatalf("a local storage fault must not read as a provider outage")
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

// Item 4, scope branch: a connected row whose saved scopes lack plan usage is
// reauth-required for inference, and the row is moved to reauth_required with
// its credential removed, as any unusable sign-in is.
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

// Item 3, race guard: when a refresh replaces the token while a models call is
// in flight, the 401 from the old token must not move the row to reauth. The
// call gets a transient error and the next call uses the fresh token.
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

// exchangeInvalidClient makes the token exchange fail with invalid_client, the
// provider's answer when this installation's client is misconfigured. The
// simulator has no such fault and must not be edited, so it is injected here.
type exchangeInvalidClient struct {
	Provider
}

func (exchangeInvalidClient) Exchange(_ context.Context, _ chatgpt.Attempt, _, _ string) (chatgpt.Tokens, chatgpt.Identity, error) {
	return chatgpt.Tokens{}, chatgpt.Identity{}, chatgpt.ErrInvalidClient
}

// callbackMessage runs one paste-back callback over HTTP and returns the status,
// the envelope code and the fixed message.
func callbackMessage(t *testing.T, c *connHTTP) (int, string, string) {
	t.Helper()
	rec := c.write(http.MethodPost, RouteAuthorize, "{}")
	var a struct {
		AuthorizationURL string `json:"authorization_url"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
		t.Fatal(err)
	}
	cb := c.f.browse(a.AuthorizationURL)
	rec = c.write(http.MethodPost, RouteCallback, mustJSON(t, map[string]string{"callback_url": cb}))
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("callback body %q: %v", rec.Body.String(), err)
	}
	return rec.Code, env.Error.Code, env.Error.Message
}

// Item 5, HTTP: a sign-in with no master key says the server's key setup is at
// fault, and does not say ChatGPT could not be reached.
func TestCallbackWithoutMasterKeyNamesServerNotProvider(t *testing.T) {
	c := newConnHTTP(t)
	c.f.svc.sec = secrets.NewUnkeyedService(c.f.store, c.f.now, func() string { return "x" })

	status, code, msg := callbackMessage(t, c)
	if status != http.StatusServiceUnavailable || code != "unavailable" {
		t.Fatalf("callback without master key = %d %s, want 503 unavailable", status, code)
	}
	if msg != msgStorage {
		t.Fatalf("message = %q, want %q", msg, msgStorage)
	}
	if strings.Contains(msg, "ChatGPT could not be reached") {
		t.Fatalf("local storage fault must not blame ChatGPT: %q", msg)
	}
}

// Item 5, HTTP: invalid_client on sign-in is a fixed server-configuration
// message, still 503 unavailable, and does not claim a provider outage.
func TestCallbackInvalidClientNamesMisconfiguration(t *testing.T) {
	c := newConnHTTP(t)
	c.f.svc.provider = exchangeInvalidClient{Provider: c.f.svc.provider}

	status, code, msg := callbackMessage(t, c)
	if status != http.StatusServiceUnavailable || code != "unavailable" {
		t.Fatalf("callback with invalid_client = %d %s, want 503 unavailable", status, code)
	}
	if msg != msgMisconfigured {
		t.Fatalf("message = %q, want %q", msg, msgMisconfigured)
	}
	if strings.Contains(msg, "could not be reached") {
		t.Fatalf("misconfiguration must not read as an outage: %q", msg)
	}
}

// Item 3, race guard across AccessToken: a refresh that happens inside the
// models call, before the provider refuses the token, must still be detected.
// The row is read before AccessToken, so the stored expiry that the refresh
// moved is seen as changed and the fresh token is not clobbered.
func TestModels401AfterRefreshInsideCallDoesNotClobber(t *testing.T) {
	f := newFixture(t)
	f.signIn()
	f.forceRefresh()
	// The expiry is due, so AccessToken refreshes inside the call; then the
	// simulator refuses the models request.
	f.setFault(chatgptsim.FaultModels401)

	_, err := f.svc.Models(f.ctx, f.owner)
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("models after an in-call refresh = %v, want transient ErrUnavailable", err)
	}
	if row := f.connection(); row.Status != storage.ChatGPTStatusConnected {
		t.Fatalf("row = %+v, want still connected after an in-call refresh", row)
	}
}

// A request waiting for the owner lock must return when its own context ends,
// not when the holder finishes. The holder here stands in for a provider call
// that is still running. The waiter is cancelled, and it must return at once
// with the transient error and without changing the connection.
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
