package app

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/datadir"
	"github.com/CallHarborMCP/callharbor/internal/observability"
)

// An interrupted restore leaves the marker with no database. The server must
// refuse to start before it opens the database, name the restore to re-run, and
// leave the data directory untouched.
func TestRunRefusesInterruptedRestoreMarker(t *testing.T) {
	cfg := testConfig(t)
	marker := filepath.Join(cfg.DataDir, datadir.RestoreMarker)
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	logger := observability.NewLogger(io.Discard, slog.LevelError)
	err := run(context.Background(), cfg, logger, listen(t), runOptions{})
	if err == nil {
		t.Fatal("server started with an interrupted restore marker present")
	}
	if !strings.Contains(err.Error(), "interrupted restore") || !strings.Contains(err.Error(), "callharbor restore --from") {
		t.Fatalf("error %q does not say how to finish the restore", err)
	}
	if _, statErr := os.Stat(marker); statErr != nil {
		t.Fatalf("marker removed by a refused start: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(cfg.DataDir, databaseFileName)); !os.IsNotExist(statErr) {
		t.Fatalf("database created before the refusal: %v", statErr)
	}
}
