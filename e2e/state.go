//go:build e2e

package e2e

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Phase names. The orchestrator runs main, kills and restarts callharbor, then
// runs recovery. Phase selection comes from E2E_PHASE, never a default, so a
// misconfigured run fails instead of silently running the wrong scenario.
const (
	phaseMain     = "main"
	phaseRecovery = "recovery"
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
}

// Phase reads E2E_PHASE and rejects anything but the two known phases.
func Phase(getenv func(string) string) (string, error) {
	p := getenv(envPhase)
	switch p {
	case phaseMain, phaseRecovery:
		return p, nil
	case "":
		return "", fmt.Errorf("e2e: %s is required (main or recovery)", envPhase)
	default:
		return "", fmt.Errorf("e2e: %s = %q, want main or recovery", envPhase, p)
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
