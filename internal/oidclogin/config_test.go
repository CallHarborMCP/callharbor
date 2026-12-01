package oidclogin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const pub = "https://callharbor.example.com"

func entry(overrides string) string {
	base := `{"id":"corp","display_name":"Corp SSO","issuer":"https://idp.example.com","client_id":"callharbor","client_secret":"s3cret-value"`
	if overrides == "" {
		return base + `}`
	}
	return base + "," + overrides + `}`
}

func doc(entries ...string) []byte {
	return []byte(`{"providers":[` + strings.Join(entries, ",") + `]}`)
}

func TestParseValidProviderGetsDefaultsAndRedirect(t *testing.T) {
	ps, err := Parse(doc(entry("")), pub)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(ps) != 1 {
		t.Fatalf("providers = %d, want 1", len(ps))
	}
	p := ps[0]
	if p.RedirectURI != pub+"/api/oidc/corp/callback" {
		t.Fatalf("redirect = %q", p.RedirectURI)
	}
	if strings.Join(p.Scopes, " ") != "openid profile email" {
		t.Fatalf("default scopes = %v", p.Scopes)
	}
	if p.AllowSignup {
		t.Fatal("allow_signup defaults to true, want false")
	}
}

func TestParseEmptyProviderListIsValid(t *testing.T) {
	ps, err := Parse([]byte(`{"providers":[]}`), "")
	if err != nil || len(ps) != 0 {
		t.Fatalf("empty list = %v err=%v", ps, err)
	}
}

func TestParseValidationTable(t *testing.T) {
	cases := map[string]struct {
		doc     []byte
		public  string
		wantErr string
	}{
		"unknown field":         {doc(entry(`"mystery":true`)), pub, "not valid JSON for this format"},
		"bad id":                {doc(entry(`"id":"Bad_ID"`)), pub, "providers[0].id"},
		"duplicate id":          {doc(entry(""), entry(`"issuer":"https://other.example.com"`)), pub, `"corp" is already used`},
		"empty display name":    {doc(entry(`"display_name":""`)), pub, "providers[0].display_name"},
		"http non-loopback":     {doc(entry(`"issuer":"http://idp.example.com"`)), pub, "providers[0].issuer"},
		"issuer with query":     {doc(entry(`"issuer":"https://idp.example.com/?x=1"`)), pub, "providers[0].issuer"},
		"issuer with userinfo":  {doc(entry(`"issuer":"https://u:p@idp.example.com"`)), pub, "providers[0].issuer"},
		"issuer collision":      {doc(entry(""), entry(`"id":"second","issuer":"https://IDP.example.com/"`)), pub, "issuer collision"},
		"both secrets":          {doc(entry(`"client_secret_file":"/tmp/x"`)), pub, "exactly one"},
		"no secret":             {doc(`{"id":"corp","display_name":"C","issuer":"https://idp.example.com","client_id":"c"}`), pub, "client_secret"},
		"scopes without openid": {doc(entry(`"scopes":["profile"]`)), pub, "must include openid"},
		"scope with space":      {doc(entry(`"scopes":["openid","bad scope"]`)), pub, "not a valid token"},
		"too many providers": {
			doc(providerList(MaxProviders + 1)...), pub, "at most 16",
		},
		"oidc without public url": {doc(entry("")), "", "CALLHARBOR_PUBLIC_URL"},
		"trailing content":        {[]byte(`{"providers":[]} {}`), pub, "after the JSON object"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Parse(tc.doc, tc.public)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("accepted, want error containing %q", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error %q does not mention %q", err, tc.wantErr)
			}
			if strings.Contains(err.Error(), "s3cret-value") {
				t.Fatalf("error leaks the client secret: %v", err)
			}
		})
	}
}

func providerList(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = entry(`"id":"p` + string(rune('a'+i%26)) + string(rune('a'+i/26)) + `","issuer":"https://idp` + string(rune('a'+i%26)) + string(rune('a'+i/26)) + `.example.com"`)
	}
	return out
}

func TestParseRefusesUnknownField(t *testing.T) {
	_, err := Parse([]byte(`{"providers":[],"extra":1}`), "")
	if err == nil {
		t.Fatal("unknown top-level field accepted")
	}
	_, err = Parse(doc(entry(`"mystery":true`)), pub)
	if err == nil {
		t.Fatal("unknown provider field accepted")
	}
}

func TestParseIssuerNormalization(t *testing.T) {
	ps, err := Parse(doc(entry(`"issuer":"HTTPS://IdP.Example.COM:443/tenant/"`)), pub)
	if err != nil {
		t.Fatal(err)
	}
	if ps[0].Issuer != "https://idp.example.com/tenant" {
		t.Fatalf("normalized issuer = %q", ps[0].Issuer)
	}
	ps, err = Parse(doc(entry(`"issuer":"http://127.0.0.1:9000"`)), pub)
	if err != nil {
		t.Fatalf("loopback http rejected: %v", err)
	}
	if ps[0].Issuer != "http://127.0.0.1:9000" {
		t.Fatalf("loopback issuer = %q", ps[0].Issuer)
	}
}

func TestLoadFileReadsSecretFileAndTrimsNewline(t *testing.T) {
	dir := t.TempDir()
	secretPath := filepath.Join(dir, "secret")
	if err := os.WriteFile(secretPath, []byte("from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "oidc.json")
	body := `{"providers":[{"id":"corp","display_name":"Corp","issuer":"https://idp.example.com","client_id":"c","client_secret_file":"` + secretPath + `"}]}`
	if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	ps, err := LoadFile(cfgPath, pub)
	if err != nil {
		t.Fatal(err)
	}
	if ps[0].ClientSecret != "from-file" {
		t.Fatalf("secret = %q, want from-file", ps[0].ClientSecret)
	}
}

func TestLoadFileMissingSecretFileNamesFieldOnly(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "oidc.json")
	body := `{"providers":[{"id":"corp","display_name":"Corp","issuer":"https://idp.example.com","client_id":"c","client_secret_file":"/nonexistent/secret-path"}]}`
	if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := LoadFile(cfgPath, pub)
	if err == nil || !strings.Contains(err.Error(), "providers[0].client_secret_file") {
		t.Fatalf("err = %v, want field name", err)
	}
	if strings.Contains(err.Error(), "/nonexistent") {
		t.Fatalf("error echoes the secret path: %v", err)
	}
}

func TestLoadFileMissingFileFails(t *testing.T) {
	if _, err := LoadFile(filepath.Join(t.TempDir(), "absent.json"), pub); err == nil {
		t.Fatal("missing file accepted")
	}
}
