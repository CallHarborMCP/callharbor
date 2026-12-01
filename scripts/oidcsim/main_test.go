package main

import (
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func validEnv() map[string]string {
	return map[string]string{
		"OIDCSIM_LISTEN":        "127.0.0.1:4175",
		"OIDCSIM_ISSUER":        "http://127.0.0.1:4175/",
		"OIDCSIM_CLIENT_ID":     "callharbor",
		"OIDCSIM_CLIENT_SECRET": strings.Repeat("s", 40),
		"OIDCSIM_REDIRECT_URIS": "http://127.0.0.1:4173/api/oidc/sim/callback",
	}
}

func TestConfigFromEnvAcceptsValidSettingsAndTrimsIssuer(t *testing.T) {
	cfg, listen, err := configFromEnv(env(validEnv()))
	if err != nil {
		t.Fatalf("configFromEnv: %v", err)
	}
	if listen != "127.0.0.1:4175" || cfg.Issuer != "http://127.0.0.1:4175" {
		t.Fatalf("listen=%q issuer=%q", listen, cfg.Issuer)
	}
	if len(cfg.RedirectURIs) != 1 {
		t.Fatalf("redirects = %v", cfg.RedirectURIs)
	}
}

func TestConfigFromEnvRefusals(t *testing.T) {
	cases := map[string]struct {
		key, value string
		wantErr    string
	}{
		"non-loopback listen": {"OIDCSIM_LISTEN", "0.0.0.0:4175", "loopback"},
		"listen without port": {"OIDCSIM_LISTEN", "127.0.0.1", "host:port"},
		"issuer with path":    {"OIDCSIM_ISSUER", "http://127.0.0.1:4175/tenant", "origin"},
		"issuer not a URL":    {"OIDCSIM_ISSUER", "not a url", "absolute"},
		"missing client id":   {"OIDCSIM_CLIENT_ID", "", "OIDCSIM_CLIENT_ID"},
		"short secret":        {"OIDCSIM_CLIENT_SECRET", "short", "at least 32 bytes"},
		"no redirect URIs":    {"OIDCSIM_REDIRECT_URIS", " , ", "OIDCSIM_REDIRECT_URIS is required"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			m := validEnv()
			m[tc.key] = tc.value
			_, _, err := configFromEnv(env(m))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
			}
			if err != nil && strings.Contains(err.Error(), strings.Repeat("s", 40)) {
				t.Fatal("error leaked the client secret")
			}
		})
	}
}
