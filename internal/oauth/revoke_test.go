package oauth

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestRevokeRejectsConfidentialCredential(t *testing.T) {
	f := newFixture(t)
	resp, err := http.PostForm(f.http.URL+"/oauth/revoke", url.Values{
		"token": {"cho_a_x"}, "client_id": {testClientID}, "client_secret": {"s"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}
}

func TestRevokeRequiresToken(t *testing.T) {
	f := newFixture(t)
	resp, err := http.PostForm(f.http.URL+"/oauth/revoke", url.Values{"client_id": {testClientID}})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
}

func TestRevokeMalformedFormIsRejected(t *testing.T) {
	f := newFixture(t)
	resp, err := http.Post(f.http.URL+"/oauth/revoke", "application/x-www-form-urlencoded", strings.NewReader("token=%zz"))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
}

func TestRevokeHintedAccessTokenScopesLookup(t *testing.T) {
	f := newFixture(t)
	// A refresh token presented with the access_token hint must still revoke
	// through the refresh-table lookup, since the hint is advisory.
	refresh := f.refreshTokenForDefaultClient(t)
	resp, err := http.PostForm(f.http.URL+"/oauth/revoke", url.Values{
		"token": {refresh}, "client_id": {testClientID}, "token_type_hint": {"access_token"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	status, body := f.exchange(url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {testClientID},
	})
	if status != http.StatusBadRequest {
		t.Fatalf("hinted revoke did not revoke: status=%d body=%v", status, body)
	}
}

func TestRevokeHintedRefreshTokenScopesLookup(t *testing.T) {
	f := newFixture(t)
	refresh := f.refreshTokenForDefaultClient(t)
	resp, err := http.PostForm(f.http.URL+"/oauth/revoke", url.Values{
		"token": {refresh}, "client_id": {testClientID}, "token_type_hint": {"refresh_token"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	status, _ := f.exchange(url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {testClientID},
	})
	if status != http.StatusBadRequest {
		t.Fatalf("refresh-hinted revoke status = %d", status)
	}
}

// TestRevokeMismatchedHintCannotBypassOwnerCheck: a refresh token owned by one
// client, revoked by another client with a misleading access_token hint, must
// survive. The hint must not hide the owner and skip the client check.
func TestRevokeMismatchedHintCannotBypassOwnerCheck(t *testing.T) {
	f := newFixture(t)
	refresh := f.refreshTokenForDefaultClient(t)
	resp, err := http.PostForm(f.http.URL+"/oauth/revoke", url.Values{
		"token": {refresh}, "client_id": {"https://attacker.example/meta.json"}, "token_type_hint": {"access_token"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	status, body := f.exchange(url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {testClientID},
	})
	if status != http.StatusOK {
		t.Fatalf("foreign client revoked the owner's family via a hint: status=%d body=%v", status, body)
	}
}
