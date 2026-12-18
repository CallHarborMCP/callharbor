// Package aivalidate checks whether an AI voice profile can start a provider
// session. It runs one read-only probe: resolve the profile, dial it with the
// production realtime adapter for its stored protocol, and close the session.
// No audio is sent and no response is requested, so a probe never starts model
// generation.
//
// A GPT-Live session is closed with the documented session.close and
// session.closed exchange, bounded by closeTimeout. A missing acknowledgement
// does not change the verified status, because the handshake and capability
// checks passed. It is reported as Result.CloseUnconfirmed so the caller can
// log it. A Realtime session has no close acknowledgement and is closed with a
// plain socket close.
//
// The package depends only on the realtime interfaces. It never infers a
// protocol and never falls back to another one. A result is a fixed reason
// code, so provider text, endpoints and credentials cannot reach a caller.
package aivalidate

import (
	"context"
	"errors"
	"net"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/audio"
	"github.com/CallHarborMCP/callharbor/internal/realtime"
)

// Status values. They match the stored AI connectivity values.
const (
	StatusVerified = "verified"
	StatusFailed   = "failed"
)

// Fixed reason codes. They are the only values a validation result carries.
const (
	ReasonNoAPIKey           = "no_api_key"
	ReasonSecretsUnavailable = "secrets_unavailable"
	ReasonEndpointBlocked    = "endpoint_blocked"
	// ReasonUnreachable covers a dial that could not reach the provider. It
	// also covers a ChatGPT token refresh that fails transiently
	// (ErrChatGPTUnavailable). The saved ChatGPT sign-in is kept, so a retry can
	// succeed without the owner signing in again.
	ReasonUnreachable        = "unreachable"
	ReasonTimeout            = "timeout"
	ReasonAuthRejected       = "auth_rejected"
	ReasonNotWebSocket       = "not_websocket"
	ReasonProtocolMismatch   = "protocol_mismatch"
	ReasonCapabilityMismatch = "capability_mismatch"
	ReasonProviderRejected   = "provider_rejected"
	// ReasonChatGPTNotConnected means the owner has no usable ChatGPT sign-in.
	ReasonChatGPTNotConnected = "chatgpt_not_connected"
	// ReasonChatGPTReauthRequired means the saved ChatGPT credentials were
	// refused for good and the owner must sign in again.
	ReasonChatGPTReauthRequired = "chatgpt_reauth_required"
)

// ErrNotFound reports a profile the owner does not have. The resolver maps its
// own not-found error to this value so the package stays free of storage.
var ErrNotFound = errors.New("aivalidate: profile not found")

// ErrNoAPIKey and ErrSecretsUnavailable are the resolver's failure classes. The
// app maps its concrete errors onto them.
var (
	ErrNoAPIKey           = errors.New("aivalidate: profile has no api key")
	ErrSecretsUnavailable = errors.New("aivalidate: secrets unavailable")
	// ErrChatGPTNotConnected and ErrChatGPTReauthRequired are the ChatGPT
	// resolver failure classes. ErrChatGPTUnavailable is a transient token
	// refresh failure, reported as unreachable.
	ErrChatGPTNotConnected   = errors.New("aivalidate: chatgpt is not connected")
	ErrChatGPTReauthRequired = errors.New("aivalidate: chatgpt sign-in must be repeated")
	ErrChatGPTUnavailable    = errors.New("aivalidate: chatgpt is unavailable")
)

// Requirements are the capabilities a call needs. A validation uses the same
// values a call does, so a passing probe means a call would be accepted.
var Requirements = realtime.Requirements{
	Format:             audio.Format{Encoding: audio.PCMU, SampleRate: 8000},
	TwoPartyTranscript: true,
}

// ProfileResolver turns an owner's profile into the provider profile to dial.
// The app supplies it. It maps its own failures to ErrNotFound, ErrNoAPIKey or
// ErrSecretsUnavailable.
type ProfileResolver interface {
	Resolve(ctx context.Context, ownerUserID, profileID string) (realtime.Profile, error)
}

// Result is the outcome of one probe. CloseUnconfirmed is internal: it is set
// only when a GPT-Live session did not acknowledge its close. It is never sent
// to the caller or stored, and it does not change Status.
type Result struct {
	Status           string
	Reason           string
	CloseUnconfirmed bool
}

// closeTimeout bounds the GPT-Live close exchange. It equals the call path's
// voice.GracefulCloseTimeout, so both wait the same time for an acknowledgement.
// The value is repeated here because aivalidate does not import voice.
const closeTimeout = 5 * time.Second

// gracefulCloser is implemented by a session whose protocol has a documented
// close acknowledgement (GPT-Live). It is the same method the call engine uses.
type gracefulCloser interface {
	CloseGracefully(ctx context.Context) (realtime.Event, error)
}

// Probe runs read-only validations.
type Probe struct {
	resolver ProfileResolver
	dialers  realtime.Dialers
}

// NewProbe builds a probe over the production dialers.
func NewProbe(resolver ProfileResolver, dialers realtime.Dialers) *Probe {
	return &Probe{resolver: resolver, dialers: dialers}
}

// Check resolves the profile and classifies one dial. A missing profile returns
// ErrNotFound. Every other failure is a failed Result with a fixed reason.
func (p *Probe) Check(ctx context.Context, owner, profileID string) (Result, error) {
	prof, err := p.resolver.Resolve(ctx, owner, profileID)
	switch {
	case errors.Is(err, ErrNotFound):
		return Result{}, ErrNotFound
	case errors.Is(err, ErrNoAPIKey):
		return failed(ReasonNoAPIKey), nil
	case errors.Is(err, ErrChatGPTNotConnected):
		return failed(ReasonChatGPTNotConnected), nil
	case errors.Is(err, ErrChatGPTReauthRequired):
		return failed(ReasonChatGPTReauthRequired), nil
	case errors.Is(err, ErrChatGPTUnavailable):
		return failed(ReasonUnreachable), nil
	case err != nil:
		return failed(ReasonSecretsUnavailable), nil //nolint:nilerr // documented contract: every failure other than not-found is a failed Result with a fixed reason
	}
	return p.dial(ctx, prof), nil
}

// dial runs the production adapter for the profile's stored protocol with the
// call requirements. The session is closed before it returns, on every path.
func (p *Probe) dial(ctx context.Context, prof realtime.Profile) Result {
	sess, err := p.dialers.Dial(ctx, prof, Requirements)
	if err != nil {
		return failed(classifyDial(err))
	}
	// The probe ends here. No audio is sent and no response is requested.
	// The close is not bound to ctx: a cancelled request must still release the
	// socket, and closeTimeout bounds the wait.
	if gc, ok := sess.(gracefulCloser); ok {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
		defer cancel()
		_, err := gc.CloseGracefully(cctx)
		return Result{Status: StatusVerified, CloseUnconfirmed: err != nil}
	}
	_ = sess.Close()
	return Result{Status: StatusVerified}
}

func failed(reason string) Result {
	return Result{Status: StatusFailed, Reason: reason}
}

// classifyDial maps a dial error to a fixed reason. The most specific causes are
// checked first. A plain connection failure is unreachable.
func classifyDial(err error) string {
	var hs *realtime.HandshakeError
	switch {
	case errors.Is(err, realtime.ErrSSRFBlocked):
		return ReasonEndpointBlocked
	case errors.Is(err, realtime.ErrCapability):
		return ReasonCapabilityMismatch
	case errors.Is(err, realtime.ErrNoAdapter):
		return ReasonProtocolMismatch
	case errors.Is(err, realtime.ErrProviderRejected):
		return ReasonProviderRejected
	case errors.Is(err, realtime.ErrProtocol):
		return ReasonProtocolMismatch
	case errors.As(err, &hs):
		return classifyStatus(hs.Status)
	case isTimeout(err):
		return ReasonTimeout
	}
	return ReasonUnreachable
}

// classifyStatus maps the status of a refused upgrade. A rejected credential is
// distinct from a server that answers over plain HTTP and is not a WebSocket.
func classifyStatus(code int) string {
	switch code {
	case 401, 403:
		return ReasonAuthRejected
	}
	return ReasonNotWebSocket
}

// isTimeout reports a handshake that ran out of time. It is not a connection
// that could not be made.
func isTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}
