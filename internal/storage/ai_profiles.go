package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/CallHarborMCP/callharbor/internal/realtime"
)

// MaxInstructions bounds the per-profile system instructions.
const MaxInstructions = 8192

// Field limits, matching the 0001 CHECK constraints on ai_profiles. Lengths
// are counted in characters for the text fields, as SQLite length() does.
const (
	maxAIName     = 128
	maxAIModel    = 256
	maxAIVoice    = 128
	minAIEndpoint = 8
	maxAIEndpoint = 2048
)

// AIProtocol is the explicit AI voice protocol stored on a profile. It is
// never inferred from the model or endpoint.
type AIProtocol string

const (
	AIProtocolRealtime AIProtocol = "realtime_ws"
	AIProtocolLive     AIProtocol = "live_ws"
)

// ErrAIProfileNotFound reports a missing profile or one owned by another user.
var ErrAIProfileNotFound = errors.New("storage: ai profile not found")

// ErrInvalidAIProfile reports a profile that failed ValidateAIProfile.
var ErrInvalidAIProfile = errors.New("storage: invalid ai profile")

// ErrAIProfileChanged reports that a guarded connectivity write found the
// profile's updated_at had moved on, so the result is for an older version.
var ErrAIProfileChanged = errors.New("storage: ai profile changed")

// ErrAIProfileInUse reports a delete blocked because calls reference the profile.
var ErrAIProfileInUse = errors.New("storage: ai profile is referenced by calls")

// ErrAIProfileConflict reports a name already used by another profile of the
// same owner.
var ErrAIProfileConflict = errors.New("storage: ai profile name already exists")

// Credential sources. api_key is the bearer in api_secret_id. chatgpt is the
// profile owner's ChatGPT access token, which is never shared with a grantee.
const (
	AICredentialAPIKey  = "api_key"
	AICredentialChatGPT = "chatgpt"
)

// Model sources. manual is typed by the user. discovered was picked from the
// ChatGPT model catalog. Any model string is allowed either way.
const (
	AIModelManual     = "manual"
	AIModelDiscovered = "discovered"
)

// ErrAIProfileNotShareable reports an attempt to grant a ChatGPT profile or to
// make it the installation default. Its credential is the owner's alone.
var ErrAIProfileNotShareable = errors.New("storage: chatgpt ai profile cannot be shared")

// ErrAIProfileShared reports a switch to a ChatGPT credential while the profile
// still has grants or is the installation default.
var ErrAIProfileShared = errors.New("storage: ai profile is shared; remove grants and the installation default first")

// Connectivity values stored on an AI profile. They match the telephony set.
const (
	AIConnectivityUnknown  = "unknown"
	AIConnectivityVerified = "verified"
	AIConnectivityFailed   = "failed"
)

// AIProfile is one user-owned AI voice configuration. APISecretID references
// an owner-scoped secret; the secret value is never stored here.
type AIProfile struct {
	ID           string
	OwnerUserID  string
	Name         string
	Protocol     AIProtocol
	EndpointURL  string
	Model        string
	Voice        string
	Instructions string
	Headers      map[string]string
	APISecretID  string
	CreatedAt    string
	UpdatedAt    string
	// IsDefault marks the profile make_call uses. An owner has at most one.
	IsDefault bool
	// ConnectivityStatus, ConnectivityReason and ConnectivityCheckedAt hold the
	// last read-only validation. A profile starts unknown.
	ConnectivityStatus    string
	ConnectivityReason    string
	ConnectivityCheckedAt string
	// HandshakeTimeoutSeconds bounds the provider dial, in [2, 30].
	HandshakeTimeoutSeconds int
	// APIKeyOwned is true when APISecretID was sealed by the profile routes
	// from a plaintext api_key. Only such a secret is deleted when the profile
	// stops referencing it. A key bound through api_secret_id is never owned.
	APIKeyOwned bool
	// CredentialSource is AICredentialAPIKey or AICredentialChatGPT. Empty
	// means api_key on write.
	CredentialSource string
	// ModelSource is AIModelManual or AIModelDiscovered. Empty means manual on
	// write.
	ModelSource string
}

// ValidateAIProfile fails closed on an unknown protocol or an endpoint that
// is not a WebSocket URL. The protocol is always explicit.
func ValidateAIProfile(p AIProfile) error {
	if err := validateAIProfile(p); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidAIProfile, err)
	}
	return nil
}

func validateAIProfile(p AIProfile) error {
	switch p.Protocol {
	case AIProtocolRealtime, AIProtocolLive:
	default:
		return fmt.Errorf("unsupported ai protocol %q", p.Protocol)
	}
	u, err := url.Parse(p.EndpointURL)
	if err != nil || u.Host == "" {
		return errors.New("invalid endpoint url")
	}
	switch u.Scheme {
	case "wss":
	case "ws":
		if !isLoopbackHost(u.Hostname()) {
			return errors.New("ws endpoints must be loopback; use wss")
		}
	default:
		return errors.New("endpoint must use wss")
	}
	if strings.TrimSpace(p.Name) == "" {
		return errors.New("name is required")
	}
	if utf8.RuneCountInString(p.Name) > maxAIName {
		return fmt.Errorf("name must be at most %d characters", maxAIName)
	}
	if strings.TrimSpace(p.Model) == "" || strings.TrimSpace(p.Voice) == "" {
		return errors.New("model and voice are required")
	}
	// These limits match the 0001 CHECK constraints. Checking here returns a
	// client error. Left to the database, the same values would be a 500.
	if utf8.RuneCountInString(p.Model) > maxAIModel {
		return fmt.Errorf("model must be at most %d characters", maxAIModel)
	}
	if utf8.RuneCountInString(p.Voice) > maxAIVoice {
		return fmt.Errorf("voice must be at most %d characters", maxAIVoice)
	}
	if n := utf8.RuneCountInString(p.EndpointURL); n < minAIEndpoint || n > maxAIEndpoint {
		return fmt.Errorf("endpoint url must be between %d and %d characters", minAIEndpoint, maxAIEndpoint)
	}
	if len(p.Instructions) > MaxInstructions {
		return fmt.Errorf("instructions exceed %d bytes", MaxInstructions)
	}
	if _, err := realtime.ValidateHeaders(p.Headers); err != nil {
		return err
	}
	switch p.ModelSource {
	case "", AIModelManual, AIModelDiscovered:
	default:
		return fmt.Errorf("unsupported model source %q", p.ModelSource)
	}
	switch p.CredentialSource {
	case "", AICredentialAPIKey:
	case AICredentialChatGPT:
		// The ChatGPT token is sent only on the documented Live WebSocket
		// protocol, and only with the owner's own key slot left empty.
		if p.Protocol != AIProtocolLive {
			return errors.New("chatgpt credentials require the live_ws protocol")
		}
		if p.APISecretID != "" {
			return errors.New("chatgpt credentials cannot be combined with an api key")
		}
	default:
		return fmt.Errorf("unsupported credential source %q", p.CredentialSource)
	}
	return nil
}

// checkAISecret requires a referenced secret to belong to the owner and to be
// an ai_api_key. Missing, foreign and wrong-purpose secrets get the same
// ErrInvalidAIProfile so the response does not reveal which ids exist.
func (s *Store) checkAISecret(ctx context.Context, ownerUserID, secretID string) error {
	if secretID == "" {
		return nil
	}
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM secrets
		WHERE id = ? AND owner_user_id = ? AND purpose = 'ai_api_key'`, secretID, ownerUserID).Scan(&n)
	if err != nil {
		return fmt.Errorf("storage: check ai secret: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("%w: api secret is not an ai key owned by this user", ErrInvalidAIProfile)
	}
	return nil
}

func encodeHeaders(h map[string]string) (string, error) {
	if len(h) == 0 {
		return "{}", nil
	}
	b, err := json.Marshal(h)
	if err != nil {
		return "", fmt.Errorf("storage: encode headers: %w", err)
	}
	return string(b), nil
}

func isLoopbackHost(h string) bool {
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

func nullableString(s string) any {
	if s == "" {
		return nil
	}
	return s
}
