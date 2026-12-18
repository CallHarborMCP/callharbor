package chatgptconn

import (
	"context"
	"errors"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/chatgpt"
	"github.com/CallHarborMCP/callharbor/internal/chatgptsim"
	"github.com/CallHarborMCP/callharbor/internal/storage"
	"github.com/CallHarborMCP/callharbor/internal/voicecall"
)

// flakyReplaces wraps the real secrets service and fails Replace a fixed number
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

// M1: a refresh whose rotated tokens cannot be stored once is retried, and the
// retry stores them. The owner stays connected, and the caller gets a token.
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

// M1: when the rotated tokens cannot be stored even after the retry, the
// connection moves honestly to reauth_required: the credential reference is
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

// M1: a refresh that no longer grants plan usage moves the connection to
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

// M2: an explicit disconnect ends the account binding. The next sign-in starts a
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

// M2: a reauthorization from reauth_required keeps the saved account binding. A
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

// auditCount counts successful audit rows for one action.
func (f *fixture) auditCount(action string) int {
	f.t.Helper()
	n, err := f.store.CountAuditEvents(f.ctx, action, "success")
	if err != nil {
		f.t.Fatalf("count audit %s: %v", action, err)
	}
	return n
}
