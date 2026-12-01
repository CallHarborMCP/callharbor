package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadOIDCConfigFileIsOptional(t *testing.T) {
	cfg, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.OIDCConfigFile != "" {
		t.Fatalf("OIDCConfigFile = %q, want empty when unset", cfg.OIDCConfigFile)
	}
}

func TestLoadOIDCConfigFileRequiresPublicURL(t *testing.T) {
	_, err := Load(env(map[string]string{EnvOIDCConfigFile: filepath.Join(t.TempDir(), "oidc.json")}))
	if err == nil || !strings.Contains(err.Error(), EnvOIDCConfigFile) || !strings.Contains(err.Error(), EnvPublicURL) {
		t.Fatalf("err = %v, want OIDC file to require public URL", err)
	}
}

func TestLoadOIDCConfigFileMustBeAbsolute(t *testing.T) {
	_, err := Load(env(map[string]string{
		EnvPublicURL:      "https://callharbor.example.com",
		EnvOIDCConfigFile: "relative/oidc.json",
	}))
	if err == nil || !strings.Contains(err.Error(), "must be an absolute path") {
		t.Fatalf("err = %v, want absolute path error", err)
	}
}

func TestLoadOIDCConfigFileAcceptedWithPublicURL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "oidc.json")
	cfg, err := Load(env(map[string]string{
		EnvPublicURL:      "https://callharbor.example.com",
		EnvOIDCConfigFile: path,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.OIDCConfigFile != path {
		t.Fatalf("OIDCConfigFile = %q, want %q", cfg.OIDCConfigFile, path)
	}
}
