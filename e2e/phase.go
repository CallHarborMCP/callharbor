//go:build e2e

package e2e

import (
	"os"
	"testing"
)

// requirePhase fails when E2E_PHASE is not the phase the test belongs to. It
// never skips, so a run in the wrong phase is a failure. Phase main and phase
// recovery are separate processes; the ids between them travel in the handoff
// file on the sut-state volume.
func requirePhase(t *testing.T, want string) {
	t.Helper()
	got, err := Phase(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("test belongs to phase %s, but %s is %s", want, envPhase, got)
	}
}
