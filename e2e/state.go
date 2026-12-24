//go:build e2e

package e2e

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Phase names. The orchestrator runs main, kills and restarts callharbor, then
// runs recovery. Phase selection comes from E2E_PHASE, never a default, so a
// misconfigured run fails instead of silently running the wrong scenario.
const (
	phaseMain     = "main"
	phaseRecovery = "recovery"
	// phasePerf runs TestPerf only. It is opt-in: scripts/perf-compose.sh runs
	// it, and the main gate never does.
	phasePerf     = "perf"
	stateFileName = "journey-state.json"
	envPhase      = "E2E_PHASE"
)

// Handoff carries ids from phase main to phase recovery. It holds identifiers
// only: no secrets, tokens or recording bytes.
type Handoff struct {
	UserName      string            `json:"user_name"`
	TelephonyID   string            `json:"telephony_profile_id"`
	RealtimeAI    string            `json:"realtime_ai_profile_id"`
	LiveAI        string            `json:"live_ai_profile_id"`
	CallIDs       map[string]string `json:"call_ids"`
	ClientID      string            `json:"oauth_client_id"`
	HeldCallID    string            `json:"held_call_id"`
	HeldControlID string            `json:"held_control_id"`
	// StreamDroppedAt is set by phase prepare once the server dropped the held
	// call's media stream after SIGKILL. Empty means the drop was not seen. It
	// is UTC RFC3339Nano, on the same clock as the kill instant.
	StreamDroppedAt string `json:"stream_dropped_at"`
	// StreamDroppedKind is how the drop reached the reader: "close" for a
	// websocket close frame, "eof" for a bare end of stream. Anything else is
	// "other" and fails recovery.
	StreamDroppedKind string `json:"stream_dropped_kind"`
}

// killAtFileName holds the instant the orchestrator sent SIGKILL to callharbor,
// as UTC RFC3339Nano. The host writes it into sut-state with docker cp just
// before the kill, so the recovery phase can check the drop followed the kill.
const killAtFileName = "kill-at.txt"

// ReadKillAt returns the kill instant the orchestrator recorded in sut-state.
// A missing or unparseable file is an error: the ordering check needs it.
func ReadKillAt(dir string) (time.Time, error) {
	// #nosec G304 -- dir is the per-run sut-state directory from the e2e config,
	// and killAtFileName is a constant; no request or user input reaches this path.
	b, err := os.ReadFile(filepath.Join(dir, killAtFileName))
	if err != nil {
		return time.Time{}, fmt.Errorf("e2e: read kill time: %w", err)
	}
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(b)))
	if err != nil {
		return time.Time{}, fmt.Errorf("e2e: kill time %q: %w", strings.TrimSpace(string(b)), err)
	}
	return t, nil
}

// runUsersFileName lists the usernames the main phase created, one per line.
// TestCleanup reads it from sut-state to find every run user's calls.
const runUsersFileName = "run-users.txt"

// recordRunUsername appends one username to the sut-state run-users list. The
// main phase calls it through registerRunUser. A write failure is reported as a
// panic: cleanup would otherwise miss calls silently.
func recordRunUsername(name string) {
	dir := os.Getenv(envStateDir)
	if dir == "" {
		panic("e2e: " + envStateDir + " is required to record run users")
	}
	// #nosec G304 G703 -- dir is the per-run sut-state directory from the e2e config,
	// and runUsersFileName is a constant; no request or user input reaches this path.
	f, err := os.OpenFile(filepath.Join(dir, runUsersFileName), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		panic("e2e: record run user: " + err.Error())
	}
	defer func() { _ = f.Close() }()
	if _, err := f.WriteString(name + "\n"); err != nil {
		panic("e2e: record run user: " + err.Error())
	}
}

// readRunUsernames returns every username recorded in sut-state, in order.
func readRunUsernames(dir string) ([]string, error) {
	// #nosec G304 -- dir is the per-run sut-state directory from the e2e config,
	// and runUsersFileName is a constant; no request or user input reaches this path.
	b, err := os.ReadFile(filepath.Join(dir, runUsersFileName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if line != "" {
			out = append(out, line)
		}
	}
	return out, nil
}

// Phase reads E2E_PHASE and rejects anything but the three known phases.
func Phase(getenv func(string) string) (string, error) {
	p := getenv(envPhase)
	switch p {
	case phaseMain, phaseRecovery, phasePerf:
		return p, nil
	case "":
		return "", fmt.Errorf("e2e: %s is required (main, recovery or perf)", envPhase)
	default:
		return "", fmt.Errorf("e2e: %s = %q, want main, recovery or perf", envPhase, p)
	}
}

// WriteHandoff stores h in the state directory with mode 0600. The directory
// is the per-run sut-state volume.
func WriteHandoff(dir string, h Handoff) error {
	b, err := json.MarshalIndent(h, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, stateFileName), b, 0o600)
}

// ReadHandoff loads the ids phase main wrote. A missing file is an error: the
// recovery phase cannot run without phase main.
func ReadHandoff(dir string) (Handoff, error) {
	// #nosec G304 -- dir is the per-run sut-state directory from the e2e config,
	// and stateFileName is a constant; no request or user input reaches this path.
	b, err := os.ReadFile(filepath.Join(dir, stateFileName))
	if errors.Is(err, fs.ErrNotExist) {
		return Handoff{}, fmt.Errorf("e2e: no handoff in %s; run phase main first", dir)
	}
	if err != nil {
		return Handoff{}, err
	}
	var h Handoff
	if err := json.Unmarshal(b, &h); err != nil {
		return Handoff{}, fmt.Errorf("e2e: handoff decode: %w", err)
	}
	return h, nil
}
