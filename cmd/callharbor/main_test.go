package main

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/config"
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
