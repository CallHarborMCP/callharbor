package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/config"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// envOf returns a getenv over a fixed map, so tests never read the real
// environment.
func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestRunRejectsInvalidConfig(t *testing.T) {
	var stderr bytes.Buffer
	code := run(nil, envOf(map[string]string{config.EnvDataDir: "relative/path"}), &bytes.Buffer{}, &stderr)
	if code != exitFail {
		t.Fatalf("exit = %d, want %d", code, exitFail)
	}
}

func TestRunReportsListenFailure(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var stderr bytes.Buffer
	code := run(nil, envOf(map[string]string{
		config.EnvListenAddr: ln.Addr().String(),
		config.EnvDataDir:    filepath.Join(t.TempDir()),
	}), &bytes.Buffer{}, &stderr)
	if code != exitFail {
		t.Fatalf("exit = %d, want %d on a busy address", code, exitFail)
	}
}

func TestUnknownCommandIsUsageError(t *testing.T) {
	var stderr bytes.Buffer
	if code := run([]string{"frobnicate"}, envOf(nil), &bytes.Buffer{}, &stderr); code != exitUsage {
		t.Fatalf("exit = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr.String(), "usage") {
		t.Fatalf("stderr lacks usage: %q", stderr.String())
	}
}

func TestServeRejectsExtraArguments(t *testing.T) {
	var stderr bytes.Buffer
	if code := run([]string{"serve", "extra"}, envOf(nil), &bytes.Buffer{}, &stderr); code != exitUsage {
		t.Fatalf("exit = %d, want %d", code, exitUsage)
	}
}

func TestBackupRequiresOut(t *testing.T) {
	var stderr bytes.Buffer
	if code := run([]string{"backup"}, envOf(nil), &bytes.Buffer{}, &stderr); code != exitUsage {
		t.Fatalf("exit = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr.String(), "--out") {
		t.Fatalf("stderr = %q, want a --out message", stderr.String())
	}
}

func TestBackupRejectsPositionalArguments(t *testing.T) {
	var stderr bytes.Buffer
	code := run([]string{"backup", "--out", t.TempDir(), "stray"}, envOf(nil), &bytes.Buffer{}, &stderr)
	if code != exitUsage {
		t.Fatalf("exit = %d, want %d", code, exitUsage)
	}
}

func TestRestoreRequiresFrom(t *testing.T) {
	var stderr bytes.Buffer
	if code := run([]string{"restore"}, envOf(nil), &bytes.Buffer{}, &stderr); code != exitUsage {
		t.Fatalf("exit = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr.String(), "--from") {
		t.Fatalf("stderr = %q, want a --from message", stderr.String())
	}
}

func TestBackupFailsWithoutDatabase(t *testing.T) {
	dataDir := t.TempDir()
	var stdout, stderr bytes.Buffer
	code := run([]string{"backup", "--out", filepath.Join(t.TempDir(), "out")},
		envOf(map[string]string{config.EnvDataDir: dataDir}), &stdout, &stderr)
	if code != exitFail {
		t.Fatalf("exit = %d, want %d", code, exitFail)
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want no summary on failure", stdout.String())
	}
	if _, err := os.Stat(filepath.Join(dataDir, "callharbor.db")); err == nil {
		t.Fatal("backup created a database in the data directory")
	}
}

// A backup run that holds no secrets or recordings is valid without a key, so
// these tests can drive the real CLI path: they seed a migrated, empty data
// directory and a finished backup of a known age.
func newEmptyDataDir(t *testing.T) string {
	t.Helper()
	dataDir := t.TempDir()
	st, err := storage.Open(context.Background(), filepath.Join(dataDir, "callharbor.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	return dataDir
}

// seedOldBackup writes a finished backup directory whose manifest is ageDays
// old, so prune can judge it.
func seedOldBackup(t *testing.T, out string, ageDays int) string {
	t.Helper()
	created := time.Now().UTC().Add(-time.Duration(ageDays) * 24 * time.Hour)
	name := "callharbor-backup-" + created.Format("20060102T150405Z")
	dir := filepath.Join(out, name)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	m := map[string]any{"format": "callharbor-backup", "format_version": 1, "created_at": created.Format(time.RFC3339),
		"schema_version": 1, "files": []any{}}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestBackupRetentionFlagRejectsOutOfRange(t *testing.T) {
	for _, v := range []string{"0", "-1", "3651", "x"} {
		var stderr bytes.Buffer
		code := run([]string{"backup", "--out", t.TempDir(), "--retention-days", v}, envOf(nil), &bytes.Buffer{}, &stderr)
		if code != exitUsage {
			t.Fatalf("--retention-days %s: exit = %d, want %d", v, code, exitUsage)
		}
	}
}

func TestBackupRetentionFlagOverridesEnvironment(t *testing.T) {
	dataDir := newEmptyDataDir(t)
	env := map[string]string{config.EnvDataDir: dataDir, config.EnvBackupRetentionDays: "1"}

	// With the env at 1 day, a 10-day-old backup is pruned unless the flag
	// raises retention to 30 days, which keeps it.
	out := filepath.Join(t.TempDir(), "out")
	if err := os.MkdirAll(out, 0o700); err != nil {
		t.Fatal(err)
	}
	kept := seedOldBackup(t, out, 10)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"backup", "--out", out, "--retention-days", "30"}, envOf(env), &stdout, &stderr); code != exitOK {
		t.Fatalf("exit = %d, stderr = %q", code, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(out, kept)); err != nil {
		t.Fatalf("flag 30 should keep the 10-day-old backup: %v", err)
	}
}

func TestBackupEnvironmentRetentionAppliesWithoutFlag(t *testing.T) {
	dataDir := newEmptyDataDir(t)
	env := map[string]string{config.EnvDataDir: dataDir, config.EnvBackupRetentionDays: "1"}

	out := filepath.Join(t.TempDir(), "out")
	if err := os.MkdirAll(out, 0o700); err != nil {
		t.Fatal(err)
	}
	old := seedOldBackup(t, out, 10)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"backup", "--out", out}, envOf(env), &stdout, &stderr); code != exitOK {
		t.Fatalf("exit = %d, stderr = %q", code, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(out, old)); !os.IsNotExist(err) {
		t.Fatalf("env retention 1 should prune the 10-day-old backup, stat err = %v", err)
	}
}

func TestBackupRejectsInvalidRetentionEnvironment(t *testing.T) {
	var stderr bytes.Buffer
	env := map[string]string{config.EnvBackupRetentionDays: "0"}
	code := run([]string{"backup", "--out", t.TempDir()}, envOf(env), &bytes.Buffer{}, &stderr)
	if code != exitFail {
		t.Fatalf("exit = %d, want %d for an invalid env retention", code, exitFail)
	}
	if !strings.Contains(stderr.String(), config.EnvBackupRetentionDays) {
		t.Fatalf("stderr = %q, want the variable named", stderr.String())
	}
}

func TestRotateKeyRequiresNewKeyFile(t *testing.T) {
	var stderr bytes.Buffer
	if code := run([]string{"rotate-key"}, envOf(nil), &bytes.Buffer{}, &stderr); code != exitUsage {
		t.Fatalf("exit = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr.String(), "--new-key-file") {
		t.Fatalf("stderr = %q, want a --new-key-file message", stderr.String())
	}
}

func TestRotateKeyRejectsPositionalArguments(t *testing.T) {
	var stderr bytes.Buffer
	code := run([]string{"rotate-key", "--new-key-file", "k", "stray"}, envOf(nil), &bytes.Buffer{}, &stderr)
	if code != exitUsage {
		t.Fatalf("exit = %d, want %d", code, exitUsage)
	}
}

// A missing or malformed new key stops the rotation before the data directory
// is opened, so the directory is never touched by a bad key file.
func TestRotateKeyFailsOnUnreadableNewKeyWithoutTouchingData(t *testing.T) {
	dataDir := t.TempDir()
	var stderr bytes.Buffer
	env := map[string]string{
		config.EnvDataDir: dataDir,
		secrets.EnvKey:    base64.StdEncoding.EncodeToString(make([]byte, secrets.KeySize)),
	}
	code := run([]string{"rotate-key", "--new-key-file", filepath.Join(dataDir, "absent.key")}, envOf(env), &bytes.Buffer{}, &stderr)
	if code != exitFail {
		t.Fatalf("exit = %d, want %d", code, exitFail)
	}
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("data directory changed by a bad key file: %d entries", len(entries))
	}
}
