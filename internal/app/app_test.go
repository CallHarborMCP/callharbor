package app

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/config"
	"github.com/CallHarborMCP/callharbor/internal/observability"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// migratedTemplate is a database that already has every migration applied and
// no users. It is built once per test binary. Each boot copies it into its own
// data directory, so the boot skips the migration cost, which is the largest
// fixed cost of a test app. run still opens and migrates the copy, and the
// migration finds the schema current. Migration 0016 depends only on whether
// users exist, and the template has none, so a copy matches a fresh boot.
var migratedTemplate struct {
	once sync.Once
	dir  string
	path string
	err  error
}

// TestMain owns the template directory and removes it after the package's
// tests finish.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "callharbor-app-template-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "create template dir:", err)
		os.Exit(1)
	}
	migratedTemplate.dir = dir
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// templateDatabase returns the path of the migrated template, building it on
// first use inside the directory TestMain owns.
func templateDatabase(t *testing.T) string {
	t.Helper()
	migratedTemplate.once.Do(func() {
		path := filepath.Join(migratedTemplate.dir, databaseFileName)
		ctx := context.Background()
		store, err := storage.Open(ctx, path)
		if err != nil {
			migratedTemplate.err = err
			return
		}
		if err := store.Migrate(ctx); err != nil {
			_ = store.Close()
			migratedTemplate.err = err
			return
		}
		if err := store.Close(); err != nil {
			migratedTemplate.err = err
			return
		}
		migratedTemplate.path = path
	})
	if migratedTemplate.err != nil {
		t.Fatalf("build migrated template: %v", migratedTemplate.err)
	}
	return migratedTemplate.path
}

// copyTemplateInto gives a test's data directory a copy of the migrated template
// under the given file name. A boot uses databaseFileName, so it is the default.
func copyTemplateInto(t *testing.T, dataDir string) {
	t.Helper()
	copyTemplateAs(t, filepath.Join(dataDir, databaseFileName))
}

// copyTemplateAs writes a copy of the migrated template to dst.
func copyTemplateAs(t *testing.T, dst string) {
	t.Helper()
	src, err := os.ReadFile(templateDatabase(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, src, 0o600); err != nil {
		t.Fatal(err)
	}
}

func testConfig(t *testing.T) config.Config {
	t.Helper()
	return config.Config{
		ListenAddr:        "127.0.0.1:0",
		DataDir:           t.TempDir(),
		LogLevel:          slog.LevelError,
		ShutdownTimeout:   5 * time.Second,
		MaxCallBriefBytes: config.DefaultMaxCallBriefBytes,
	}
}

func listen(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return ln
}

func TestRunServesThenShutsDownCleanly(t *testing.T) {
	cfg := testConfig(t)
	logger := observability.NewLogger(io.Discard, slog.LevelError)
	ln := listen(t)
	base := fmt.Sprintf("http://%s", ln.Addr().String())

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cfg, logger, ln) }()

	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{}}
	t.Cleanup(client.CloseIdleConnections)
	waitForStatus(t, client, base+"/readyz", http.StatusOK)

	resp, err := client.Get(base + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/healthz status = %d", resp.StatusCode)
	}
	client.CloseIdleConnections()

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run() error = %v, want nil after graceful shutdown", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run() did not return after context cancellation")
	}

	if _, err := http.Get(base + "/healthz"); err == nil {
		t.Fatal("server still accepting connections after shutdown")
	}
}

func TestRunRejectsMissingDataDirectory(t *testing.T) {
	cfg := testConfig(t)
	cfg.DataDir = filepath.Join(t.TempDir(), "missing")
	logger := observability.NewLogger(io.Discard, slog.LevelError)

	err := Run(context.Background(), cfg, logger, listen(t))
	if err == nil {
		t.Fatal("Run() error = nil, want data directory error")
	}
}

func TestRunRejectsDataPathThatIsAFile(t *testing.T) {
	cfg := testConfig(t)
	file := filepath.Join(cfg.DataDir, "not-a-dir")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.DataDir = file
	logger := observability.NewLogger(io.Discard, slog.LevelError)

	if err := Run(context.Background(), cfg, logger, listen(t)); err == nil {
		t.Fatal("Run() error = nil, want not-a-directory error")
	}
}

func TestRunRejectsUnwritableDataDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory permissions")
	}
	cfg := testConfig(t)
	cfg.DataDir = filepath.Join(t.TempDir(), "readonly")
	if err := os.Mkdir(cfg.DataDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(cfg.DataDir, 0o700) })
	logger := observability.NewLogger(io.Discard, slog.LevelError)

	if err := Run(context.Background(), cfg, logger, listen(t)); err == nil {
		t.Fatal("Run() error = nil, want not-writable error")
	}
}

func waitForStatus(t *testing.T, client *http.Client, url string, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := client.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == want {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not return %d before deadline (last err: %v)", url, want, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
