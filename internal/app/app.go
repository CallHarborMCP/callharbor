package app

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/aiprofile"
	"github.com/CallHarborMCP/callharbor/internal/api"
	"github.com/CallHarborMCP/callharbor/internal/audio"
	"github.com/CallHarborMCP/callharbor/internal/buildinfo"
	"github.com/CallHarborMCP/callharbor/internal/callstream"
	"github.com/CallHarborMCP/callharbor/internal/callworker"
	"github.com/CallHarborMCP/callharbor/internal/chatgpt"
	"github.com/CallHarborMCP/callharbor/internal/chatgptconn"
	"github.com/CallHarborMCP/callharbor/internal/config"
	"github.com/CallHarborMCP/callharbor/internal/datadir"
	"github.com/CallHarborMCP/callharbor/internal/identity"
	"github.com/CallHarborMCP/callharbor/internal/mcp"
	"github.com/CallHarborMCP/callharbor/internal/oauth"
	"github.com/CallHarborMCP/callharbor/internal/oidclogin"
	"github.com/CallHarborMCP/callharbor/internal/realtime"
	"github.com/CallHarborMCP/callharbor/internal/realtime/livews"
	"github.com/CallHarborMCP/callharbor/internal/realtime/realtimews"
	"github.com/CallHarborMCP/callharbor/internal/retention"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
	"github.com/CallHarborMCP/callharbor/internal/server"
	"github.com/CallHarborMCP/callharbor/internal/service"
	"github.com/CallHarborMCP/callharbor/internal/storage"
	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx"
	"github.com/CallHarborMCP/callharbor/internal/telephonyprofile"
	"github.com/CallHarborMCP/callharbor/internal/voicecall"
	"github.com/CallHarborMCP/callharbor/web"
)

const databaseFileName = datadir.DatabaseFile

const (
	readHeaderTimeout = 10 * time.Second
	readTimeout       = 30 * time.Second
	writeTimeout      = 60 * time.Second
	idleTimeout       = 120 * time.Second
)

// openSecrets builds the secret service from the master key. It fails closed:
// when no key is configured and any secret rows exist, startup refuses, so
// stored credentials are never silently left unreadable or written in clear.
// With no key and no rows, the API is available but writes return an error.
func openSecrets(ctx context.Context, store *storage.Store, getenv func(string) string, state storage.MasterKeyState) (*secrets.Service, error) {
	key, err := secrets.LoadMasterKey(getenv)
	if errors.Is(err, secrets.ErrNoMasterKey) {
		existing, cerr := store.CountSecrets(ctx)
		if cerr != nil {
			return nil, fmt.Errorf("count secrets: %w", cerr)
		}
		if existing > 0 {
			return nil, fmt.Errorf("%d stored secrets exist but no master key is configured: set %s or %s", existing, secrets.EnvKeyFile, secrets.EnvKey)
		}
		return secrets.NewUnkeyedService(store, time.Now, newSecretID), nil
	}
	if err != nil {
		return nil, err
	}
	ring, err := secrets.NewKeyring(state.Version, map[int][]byte{state.Version: key})
	if err != nil {
		return nil, err
	}
	box, err := secrets.NewBox(ring)
	if err != nil {
		return nil, err
	}
	return secrets.NewService(box, store, time.Now, newSecretID)
}

// sessionUser adapts an identity session check to the oauth package, which
// needs only the user ID. The identity handler has already written the 401 or
// 403 response when it returns false.
func sessionUser(check func(http.ResponseWriter, *http.Request) (*identity.Principal, bool)) oauth.Authenticator {
	return func(w http.ResponseWriter, r *http.Request) (string, bool) {
		p, ok := check(w, r)
		if !ok {
			return "", false
		}
		return p.User.ID, true
	}
}

// oidcCount is the number of configured OIDC providers. A nil registry, which
// is what an installation with no OIDC file has, counts as zero.
func oidcCount(p identity.OIDCProviders) int {
	if p == nil {
		return 0
	}
	return len(p.List())
}

// aiPrivateNetworkStrings renders the operator's private-network allowlist as
// text. It carries no secret, only the prefixes the operator configured.
func aiPrivateNetworkStrings(prefixes []netip.Prefix) []string {
	out := make([]string, 0, len(prefixes))
	for _, p := range prefixes {
		out = append(out, p.String())
	}
	return out
}

func newSecretID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return "sec_" + base64.RawURLEncoding.EncodeToString(b[:])
}

func newTelephonyProfileID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return "tp_" + base64.RawURLEncoding.EncodeToString(b[:])
}

// recordingRing builds the keyring recordings derive their keys from. It uses the
// same master key as the stream tokens and is nil when no key is configured, so
// a missing key disables recording while the rest of the app runs. The keyring
// holds the persisted key version, so files written under it authenticate.
func recordingRing(getenv func(string) string, state storage.MasterKeyState) *secrets.Keyring {
	key, err := secrets.LoadMasterKey(getenv)
	if err != nil {
		return nil
	}
	ring, err := secrets.NewKeyring(state.Version, map[int][]byte{state.Version: key})
	if err != nil {
		return nil
	}
	return ring
}

// callStreamTokens derives the per-call stream tokens from the master key. Calls
// need it, so without a key calls stay off and the caller sees why.
func callStreamTokens(getenv func(string) string) (*callstream.Tokens, error) {
	key, err := secrets.LoadMasterKey(getenv)
	if err != nil {
		return nil, fmt.Errorf("calls need the secrets master key: %w", err)
	}
	tokens, err := callstream.NewTokens(key)
	if err != nil {
		return nil, fmt.Errorf("call stream tokens: %w", err)
	}
	return tokens, nil
}

// mediaFormat is the provider wire format for every AI session: G.711 mu-law at
// 8 kHz, which both supported protocols carry.
var mediaFormat = audio.Format{Encoding: audio.PCMU, SampleRate: 8000}

// errNoWebhookKey reports a call whose telephony profile has no webhook key.
// Its webhooks and media are refused, so no call is served without a key.
var errNoWebhookKey = errors.New("calls: telephony profile has no webhook public key")

// chatGPTAPIBase returns the ChatGPT API base: the test override, or the
// protocol package's production default.
func chatGPTAPIBase(o chatgptOptions) string {
	if o.APIBaseURL != "" {
		return o.APIBaseURL
	}
	return chatgpt.DefaultAPIBaseURL
}

// newChatGPTService builds the sign-in service over the protocol client. The
// service parses the pasted callback against the same redirect the client
// sends, so the two always agree.
func newChatGPTService(store *storage.Store, sec *secrets.Service, o chatgptOptions, logger *slog.Logger, now func() time.Time) (*chatgptconn.Service, error) {
	redirect := o.RedirectURI
	if redirect == "" {
		redirect = chatgpt.DefaultRedirectURI
	}
	client, err := chatgpt.New(chatgpt.Config{
		Issuer: o.Issuer, APIBaseURL: chatGPTAPIBase(o), RedirectURI: redirect, HTTPClient: o.HTTPClient,
	})
	if err != nil {
		return nil, err
	}
	return chatgptconn.New(chatgptconn.Config{
		Store: store, Secrets: sec, Provider: client, RedirectURI: redirect, Now: now, Logger: logger,
	})
}

// newCallIngress builds the per-call webhook and media routes. Each webhook is
// verified with the owning telephony profile's key, read per request. Each media
// stream is authenticated by its path token and the Telnyx handshake.
func newCallIngress(store *storage.Store, sec *secrets.Service, chatGPT *chatgptconn.Service, tokens *callstream.Tokens, ring *secrets.Keyring, legs callworker.LegResolver, cfg config.Config, opts runOptions, logger *slog.Logger) ([]func(*http.ServeMux), *callstream.Media, error) {
	// The public origin must map to a WebSocket origin. Checking it here means
	// StreamURL cannot fail later for the configured origin.
	if _, err := callworker.StreamURL(cfg.PublicURL, "probe", "probe"); err != nil {
		return nil, nil, fmt.Errorf("call stream url: %w", err)
	}
	// The same leg hangup the media path and shutdown use, so a retry is one leg.
	legHangup := func(ctx context.Context, leg storage.LiveCallLeg) error {
		return callworker.HangupLegRecorded(ctx, legs, store, leg, opts.Now())
	}
	webhooks, err := callstream.NewWebhooks(store, opts.Now, legHangup, logger)
	if err != nil {
		return nil, nil, fmt.Errorf("call webhooks: %w", err)
	}
	keys := func(ctx context.Context, ownerUserID, secretID string) (string, error) {
		if secretID == "" {
			return "", errNoWebhookKey
		}
		b, err := sec.Resolve(ctx, ownerUserID, secretID, secrets.PurposeTelnyxWebhookKey)
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
	lookup := func(ctx context.Context, callID string) (string, error) {
		c, err := store.LoadCallForMedia(ctx, callID)
		if err != nil {
			return "", err
		}
		return keys(ctx, c.TelephonyOwnerUserID, c.WebhookKeySecretID)
	}
	resolver, err := voicecall.NewResolver(store, sec, mediaFormat, opts.EndpointPolicy)
	if err != nil {
		return nil, nil, fmt.Errorf("call ai resolver: %w", err)
	}
	resolver.WithPrivateEndpointStore(store).WithChatGPT(chatGPT)
	dialers := opts.AIDialers
	if dialers == nil {
		dialers = realtime.Dialers{
			realtime.ProtocolRealtime: realtimews.Dialer,
			realtime.ProtocolLive:     livews.Dialer,
		}
	}
	media := &callstream.Media{
		Store:    store,
		Tokens:   tokens,
		Resolver: resolver,
		Dialers:  dialers,
		Format:   mediaFormat,
		MaxBytes: cfg.MaxCallBriefBytes,
		Now:      opts.Now,
		Logger:   logger,
		Keys:     keys,
		LegGone:  callworker.LegGoneFunc(legs),
		Webhooks: webhooks,
		Verifier: webhooks.Verifier,
		// Every call's transcript and event timeline go to the same store.
		Transcripts: store,
		// Recording uses the same master key as the stream tokens: calls only
		// run with one configured, so recording is available whenever calls are.
		Recording: &callstream.Recording{
			Store:   store,
			Ring:    ring,
			DataDir: cfg.DataDir,
			Now:     opts.Now,
			MaxDays: cfg.Retention.RecordingMaxDays,
		},
		// The URL was validated above, so the only error here is one the
		// startup check already ruled out.
		StreamURL: func(callID, token string) string {
			u, _ := callworker.StreamURL(cfg.PublicURL, callID, token)
			return u
		},
		// The same resolver and command id as shutdown, so a retry is one leg.
		Hangup: func(ctx context.Context, leg storage.LiveCallLeg) error {
			return callworker.HangupLegRecorded(ctx, legs, store, leg, opts.Now())
		},
		Grace: opts.StreamLossGrace,
	}
	// A committed streaming.stopped or streaming.failed schedules the same
	// grace check as a stream the provider closed.
	webhooks.MediaEnded = media.OnStreamEnded
	return []func(*http.ServeMux){func(mux *http.ServeMux) {
		mux.Handle("POST /telnyx/calls/{call_id}/webhook", webhooks.Handler(lookup))
		mux.Handle("GET /telnyx/calls/{call_id}/media/{token}", media.Handler())
	}}, media, nil
}

// newCallWorker builds the dial worker. It is enabled whenever calls are
// (PublicURL set and the master key present), so queued calls are dialed. The
// per-call ingress is mounted in the same branch.
func newCallWorker(store *storage.Store, resolver callworker.ProfileResolver, cfg config.Config, logger *slog.Logger, opts runOptions, tokens *callstream.Tokens) (*callworker.Worker, callworker.ProductionPlanner, error) {
	planner := callworker.ProductionPlanner{
		Profiles: resolver,
		Dialers:  callworker.TelnyxDialerFactory(opts.TelnyxBaseURL),
		Routes: callworker.PublicRoutes{
			PublicURL:   cfg.PublicURL,
			StreamToken: tokens.Token,
		},
		Policy:             storedCallPolicy{store: store, install: cfg.CallPolicy},
		Codec:              mediaFormat,
		RingTimeoutSeconds: cfg.CallPolicy.RingTimeoutSeconds,
	}
	w, err := callworker.New(store, planner, callworker.Options{
		Enabled: true,
		Now:     opts.Now,
		Logger:  logger,
		// A hangup requested during a dial is sent through the same resolver.
		Legs: planner,
		// The reconciliation deadlines use the same ring timeout the dial sends.
		RingTimeoutSeconds: cfg.CallPolicy.RingTimeoutSeconds,
		PollInterval:       opts.WorkerPoll,
		OutcomeGrace:       opts.OutcomeGrace,
	})
	if err != nil {
		return nil, callworker.ProductionPlanner{}, fmt.Errorf("call worker: %w", err)
	}
	return w, planner, nil
}

// telnyxProvider builds the read-only Telnyx client for one plaintext key at
// baseURL. Production passes telnyx.DefaultBaseURL. Validation issues GET
// requests only.
func telnyxProvider(baseURL string) telephonyprofile.ProviderFactory {
	return func(apiKey string) (telephonyprofile.Provider, error) {
		c, err := telnyx.NewClient(baseURL, apiKey, nil)
		if err != nil {
			return nil, err
		}
		return c, nil
	}
}

// runOptions are test seams. Production Run passes the zero value, which keeps
// the production Telnyx root, the default endpoint policy and the real clock.
// Tests use them to reach a loopback fake Telnyx and loopback AI endpoints.
type runOptions struct {
	// TelnyxBaseURL overrides telnyx.DefaultBaseURL for dials.
	TelnyxBaseURL string
	// EndpointPolicy overrides the default SSRF policy for AI endpoints.
	EndpointPolicy realtime.EndpointPolicy
	// AIDialers replaces the AI protocol adapters. Tests use it to refuse a
	// session with realtime.ErrCapability, which the shipped matrices cannot
	// produce for the fixed media format. nil keeps the real adapters.
	AIDialers realtime.Dialers
	// Now overrides the clock. nil means time.Now.
	Now func() time.Time
	// WorkerPoll overrides the dial worker's poll interval. Zero keeps the
	// production default. Tests use it so outcome evaluation runs promptly.
	WorkerPoll time.Duration
	// OutcomeGrace overrides the outcome grace period. Zero keeps the production
	// value (callworker.OutcomeGrace). Tests shorten it.
	OutcomeGrace time.Duration
	// StreamLossGrace overrides callstream.StreamLossGrace. Zero keeps the
	// production value. Tests shorten it.
	StreamLossGrace time.Duration
	// ChatGPT overrides the sign-in provider endpoints. Zero fields keep the
	// production values. Tests point it at a loopback chatgptsim.
	ChatGPT chatgptOptions
}

// chatgptOptions are the ChatGPT provider endpoints. The redirect is always the
// production value unless a test overrides it; the API base is what a chatgpt
// profile endpoint must name.
type chatgptOptions struct {
	Issuer      string
	APIBaseURL  string
	RedirectURI string
	// HTTPClient is the protocol client's transport. nil keeps the default.
	HTTPClient *http.Client
}

// Run serves the application until ctx is cancelled.
func Run(ctx context.Context, cfg config.Config, logger *slog.Logger, ln net.Listener) error {
	return run(ctx, cfg, logger, ln, runOptions{})
}

// loadOIDCProviders reads the optional provider file. With no file it returns
// nil, which keeps OIDC off and local sign-in unchanged. Discovery is lazy, so
// an unreachable provider does not stop the server from starting.
func loadOIDCProviders(cfg config.Config) (identity.OIDCProviders, error) {
	if cfg.OIDCConfigFile == "" {
		return nil, nil
	}
	providers, err := oidclogin.LoadFile(cfg.OIDCConfigFile, cfg.PublicURL)
	if err != nil {
		return nil, err
	}
	return oidclogin.NewRegistry(providers, nil), nil
}

func run(ctx context.Context, cfg config.Config, logger *slog.Logger, ln net.Listener, opts runOptions) error {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	// The process start time the diagnostics view reports uptime from.
	startedAt := opts.Now()
	// Production AI endpoints get the operator's private-network allowlist.
	// Without it, every private, loopback and link-local address is refused.
	if opts.EndpointPolicy.AllowPrefixes == nil && !opts.EndpointPolicy.AllowPrivate {
		opts.EndpointPolicy.AllowPrefixes = cfg.AIPrivateNetworks
	}
	// An unset retention policy takes the defaults. A zero window would expire
	// every terminal call at startup.
	cfg.Retention = cfg.Retention.Resolved()
	if opts.TelnyxBaseURL == "" {
		opts.TelnyxBaseURL = telnyx.DefaultBaseURL
	}
	info, err := os.Stat(cfg.DataDir)
	if err != nil {
		return fmt.Errorf("data directory unavailable: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("data directory %s is not a directory", cfg.DataDir)
	}
	probe, err := os.CreateTemp(cfg.DataDir, ".write-probe-*")
	if err != nil {
		return fmt.Errorf("data directory %s is not writable: %w", cfg.DataDir, err)
	}
	_ = probe.Close()
	if err := os.Remove(probe.Name()); err != nil {
		return fmt.Errorf("data directory %s cleanup: %w", cfg.DataDir, err)
	}
	// A restore that was interrupted between its renames leaves this marker
	// with no database. Serving would open a fresh database beside a partial
	// recordings tree, so the server refuses to start until the restore is run
	// again. The check uses Lstat, so a symlink counts as present.
	_, markerErr := os.Lstat(filepath.Join(cfg.DataDir, datadir.RestoreMarker))
	switch {
	case markerErr == nil:
		return fmt.Errorf("an interrupted restore is present in %s (%s exists); re-run `callharbor restore --from <backup>` into this data directory to finish it, then start the server", cfg.DataDir, datadir.RestoreMarker)
	case !errors.Is(markerErr, os.ErrNotExist):
		return fmt.Errorf("data directory %s: check restore marker: %w", cfg.DataDir, markerErr)
	}

	assets, err := web.Assets()
	if err != nil {
		return fmt.Errorf("embedded assets: %w", err)
	}

	// The data directory lock keeps offline maintenance (rotate-key) out for the
	// server's lifetime. It is taken before the database is opened.
	lock, err := datadir.AcquireLock(cfg.DataDir)
	if errors.Is(err, datadir.ErrLocked) {
		return fmt.Errorf("data directory %s is in use by another process (offline maintenance such as rotate-key holds it); stop it first", cfg.DataDir)
	}
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if err := refuseRotationMarker(cfg.DataDir); err != nil {
		return err
	}

	store, err := storage.Open(ctx, filepath.Join(cfg.DataDir, databaseFileName))
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer func() { _ = store.Close() }()
	if err := store.Migrate(ctx); err != nil {
		return fmt.Errorf("migrate database: %w", err)
	}
	// The persisted key version is read once, after migration, and every keyring
	// the server builds uses it. A configured key that is not the rotated one
	// stops startup here, before any secret or recording is read.
	keyState, err := checkKeyState(ctx, store, os.Getenv)
	if err != nil {
		return err
	}
	ring := recordingRing(os.Getenv, keyState)
	// Settle recordings a previous process left in 'recording'. This runs after
	// migration and before any listener, so no live recorder can race it.
	if settled, err := callstream.RecoverInterruptedWithMax(ctx, store, ring, cfg.DataDir, time.Now, logger, cfg.Retention.RecordingMaxDays); err != nil {
		return fmt.Errorf("recover interrupted recordings: %w", err)
	} else if settled > 0 {
		logger.Info("recovered interrupted recordings", "count", settled)
	}
	// The first retention pass runs before any listener, so expired data is not
	// served after a restart. A failure is logged and startup continues: the
	// periodic sweep retries it, and the endpoint reports the last result.
	sweeper, err := retention.New(store, cfg.DataDir, cfg.Retention, opts.Now, logger, retention.DefaultBatch)
	if err != nil {
		return fmt.Errorf("retention sweeper: %w", err)
	}
	if _, err := sweeper.RunOnce(ctx); err != nil {
		logger.Error("startup retention pass had errors", "error", err.Error())
	}
	identitySvc, err := identity.NewService(store, time.Now)
	if err != nil {
		return fmt.Errorf("identity service: %w", err)
	}
	identitySvc.WithRetentionDefaults(cfg.Retention.RecordingDefaultDays, cfg.Retention.TranscriptDefaultDays).
		WithRetentionLimits(cfg.Retention.RecordingMaxDays, cfg.Retention.TranscriptMaxDays, cfg.Retention.AuditDays).
		WithTrustedProxies(cfg.TrustedProxies)

	secretSvc, err := openSecrets(ctx, store, os.Getenv, keyState)
	if err != nil {
		return err
	}
	// Sign in with ChatGPT. The service is the only ChatGPT token source, so every
	// chatgpt profile resolves through it, on the call path and the probe alike.
	chatGPTSvc, err := newChatGPTService(store, secretSvc, opts.ChatGPT, logger, opts.Now)
	if err != nil {
		return fmt.Errorf("chatgpt connection: %w", err)
	}

	identityHandler := identity.NewHandler(identitySvc)
	oidcProviders, err := loadOIDCProviders(cfg)
	if err != nil {
		return fmt.Errorf("OIDC configuration: %w", err)
	}
	oidcRoutes := identity.NewOIDCRoutes(identityHandler, identity.NewOIDC(identitySvc, oidcProviders, logger))
	// The connectivity probe reuses the call path's resolver and production
	// dialers. It needs no public origin, so validation works before calls are
	// enabled.
	aiResolver, err := voicecall.NewResolver(store, secretSvc, mediaFormat, opts.EndpointPolicy)
	if err != nil {
		return fmt.Errorf("ai profile resolver: %w", err)
	}
	aiResolver.WithPrivateEndpointStore(store).WithChatGPT(chatGPTSvc)
	aiDialers := opts.AIDialers
	if aiDialers == nil {
		aiDialers = realtime.Dialers{
			realtime.ProtocolRealtime: realtimews.Dialer,
			realtime.ProtocolLive:     livews.Dialer,
		}
	}
	profiles := aiprofile.NewHandler(identityHandler, store, secretSvc, aiprofile.ProbeFor(aiResolver, aiDialers), time.Now).
		WithLogger(logger).WithAllowedNetworks(aiPrivateNetworkStrings(cfg.AIPrivateNetworks))
	// A chatgpt profile endpoint must name the ChatGPT API host, so the owner's
	// token is never sent elsewhere. The base is the protocol client's.
	profiles, err = profiles.WithChatGPTAPIBase(chatGPTAPIBase(opts.ChatGPT))
	if err != nil {
		return fmt.Errorf("chatgpt api base: %w", err)
	}
	chatGPTHandler := chatgptconn.NewHandler(identityHandler, chatGPTSvc, logger)
	secretsAPI := secrets.NewHandler(identityHandler, secretSvc, store)
	telSvc, err := telephonyprofile.New(store, secretSvc, telnyxProvider(opts.TelnyxBaseURL), time.Now, newTelephonyProfileID, logger)
	if err != nil {
		return fmt.Errorf("telephony profile service: %w", err)
	}
	// Calls need a public origin for the provider's webhook and media URLs.
	// Without one, MakeCall fails closed instead of queuing a call that can
	// never be dialed.
	// Recording reads need the same master key as the recorder. Without it the
	// audio path is unavailable, and metadata still answers from the row.
	svc := service.New(store).WithTranscripts(store).WithCallDetails(store).WithCallPolicy(store, cfg.CallPolicy).
		WithRecordings(store, ring, cfg.DataDir).WithUserSessions(store).WithAuditEvents(store).
		WithAdminContent(store).WithDiagnostics(store)
	var worker *callworker.Worker
	var legResolver callworker.LegResolver
	var callRoutes []func(*http.ServeMux)
	var mediaSvc *callstream.Media
	tokens, tokenErr := callStreamTokens(os.Getenv)
	if cfg.PublicURL != "" && tokenErr != nil {
		// Calls need the master key for stream tokens. OAuth and MCP do not,
		// so the rest of the app still starts; MakeCall fails closed.
		logger.Warn("calls are disabled: they need the secrets master key", "reason", tokenErr.Error())
	}
	if cfg.PublicURL != "" && tokenErr == nil {
		var planner callworker.ProductionPlanner
		worker, planner, err = newCallWorker(store, telSvc, cfg, logger, opts, tokens)
		if err != nil {
			return err
		}
		legResolver = planner
		callOp, err := service.NewCallOperator(store, service.CallDeps{
			Resolver:      telSvc,
			MaxBriefBytes: cfg.MaxCallBriefBytes,
			Policy:        cfg.CallPolicy,
			Now:           time.Now,
			NewCallID:     service.NewCallID,
			Notify:        worker.Wake,
			Logger:        logger,
			// The same leg resolver and command id as the worker and media
			// paths, so a hangup is one leg. The resolver is set above and read
			// only when a hangup is requested.
			Hangup: func(ctx context.Context, leg storage.LiveCallLeg) error {
				if legResolver == nil {
					return errors.New("no telephony leg resolver")
				}
				return callworker.HangupLegRecorded(ctx, legResolver, store, leg, time.Now())
			},
			StopMedia: func(callID string) {
				if mediaSvc != nil {
					mediaSvc.StopCall(callID)
				}
			},
		})
		if err != nil {
			return fmt.Errorf("call service: %w", err)
		}
		svc.WithCalls(callOp)
		callRoutes, mediaSvc, err = newCallIngress(store, secretSvc, chatGPTSvc, tokens, ring, legResolver, cfg, opts, logger)
		if err != nil {
			return err
		}
	} else if cfg.PublicURL == "" {
		logger.Info("calls are disabled until CALLHARBOR_PUBLIC_URL is set")
	}
	storageDeps := api.StorageDeps{
		DatabasePath: filepath.Join(cfg.DataDir, databaseFileName),
		DataDir:      cfg.DataDir,
		Counts:       store,
		Policy:       cfg.Retention,
		LastSweep:    sweeper.LastSummary,
	}
	restV1 := api.NewHandler(identityHandler, svc, telSvc, logger).WithAIProfiles(profiles.V1Handlers()).
		WithChatGPT(chatGPTHandler.V1Handlers()).WithStorage(storageDeps).
		WithDiagnostics(api.DiagnosticsDeps{
			Version:           buildinfo.Version(),
			StartedAt:         startedAt,
			Now:               opts.Now,
			SchemaVersion:     store.ReadSchemaVersion,
			CallsEnabled:      worker != nil,
			MasterKeyLoaded:   tokenErr == nil,
			OIDCProviderCount: oidcCount(oidcProviders),
			AIPrivateNetworks: aiPrivateNetworkStrings(cfg.AIPrivateNetworks),
			Sizes:             &storageDeps,
			LastSweep:         sweeper.LastSummary,
		})
	routes := []func(*http.ServeMux){identityHandler.Register, oidcRoutes.Register, profiles.Register, secretsAPI.Register, restV1.Register}
	routes = append(routes, callRoutes...)
	if cfg.PublicURL != "" {
		authz := oauth.NewServer(oauth.Config{PublicURL: cfg.PublicURL, TrustedProxies: cfg.TrustedProxies}, store,
			oauth.NewClientResolver(store, time.Now), time.Now, logger)
		mcpHandler := mcp.New(svc, buildinfo.Version(), logger)
		routes = append(routes, authz.Register, func(mux *http.ServeMux) {
			authz.RegisterConsentAPI(mux, sessionUser(identityHandler.Authenticate), sessionUser(identityHandler.AuthenticateMutating))
			authz.RegisterMCP(mux, mcpHandler.Wrap)
		})
	} else {
		logger.Info("OAuth and MCP are disabled until CALLHARBOR_PUBLIC_URL is set")
	}
	srv := server.New(logger, assets, routes...)
	unused := newUnusedConns()
	httpServer := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
		ConnState:         unused.hook,
	}

	// The worker is detached from ctx cancellation: ctx ending starts shutdown,
	// but an in-flight dial must still finish (or be aborted and recorded as
	// dial_unconfirmed) within the shutdown deadline. Stop and Abort end it.
	workerDone := make(chan error, 1)
	if worker != nil {
		workerCtx := context.WithoutCancel(ctx)
		go func() {
			workerDone <- worker.Run(workerCtx)
		}()
	} else {
		close(workerDone)
	}

	// The periodic retention sweep stops with the worker's shutdown and is
	// waited for, so it never touches the store after close.
	retentionDone := make(chan struct{})
	go func() {
		defer close(retentionDone)
		if err := sweeper.Run(ctx); err != nil {
			logger.Error("retention sweep stopped with error", "error", err.Error())
		}
	}()

	srv.SetReady(true)
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- httpServer.Serve(ln)
	}()
	logger.Info("server listening", "addr", ln.Addr().String(), "data_dir", cfg.DataDir)

	// Every exit from here goes through stop, so the store never closes under
	// a live media session or a running dial. serveFailure is set when the
	// server stopped on its own, which the caller reports as an error.
	var serveFailure error
	select {
	case err := <-serveErr:
		serveFailure = fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
	}
	runErr := shutdown(shutdownParts{
		cfg:           cfg,
		logger:        logger,
		srv:           srv,
		httpServer:    httpServer,
		unused:        unused,
		serveErr:      serveErr,
		serveDead:     serveFailure != nil,
		worker:        worker,
		workerDone:    workerDone,
		legs:          legResolver,
		media:         mediaSvc,
		retention:     sweeper,
		retentionDone: retentionDone,
	})
	if serveFailure != nil {
		return errors.Join(serveFailure, runErr)
	}
	return runErr
}

// shutdownParts is what shutdown needs from run. serveDead is true when the
// HTTP server already stopped, so shutdown must not wait on serveErr again.
type shutdownParts struct {
	cfg        config.Config
	logger     *slog.Logger
	srv        *server.Server
	httpServer *http.Server
	// unused closes accepted connections that have sent no request, so an idle
	// client cannot hold the drain open for the whole deadline.
	unused     *unusedConns
	serveErr   chan error
	serveDead  bool
	worker     *callworker.Worker
	workerDone chan error
	legs       callworker.LegResolver
	media      *callstream.Media
	// retention is the periodic sweep. retentionDone closes when its Run returns.
	retention     *retention.Sweeper
	retentionDone chan struct{}
}

// shutdown runs on every exit from run: a clean stop, a failed Shutdown and a
// failed server. Its budgets are separate, so a slow drain cannot leave the
// hangup pass with no time:
//
//  1. Stop new work: the worker takes no new dials and media refuses new streams.
//  2. Drain HTTP under the shutdown deadline.
//  3. Let in-flight dials finish under the same deadline, then abort them. An
//     aborted dial is recorded as dial_unconfirmed and never redialed.
//  4. Cancel and wait for media sessions, so none touches the store after close.
//  5. Hang up every live leg under a reserved budget of its own. The budget
//     is a share of the shutdown timeout with a floor, so it runs even when the
//     drain used the whole deadline.
//
// The store is closed by run after shutdown returns, and only when every
// media session and dial has released.
func shutdown(p shutdownParts) error {
	p.srv.SetReady(false)
	p.logger.Info("shutdown started", "timeout", p.cfg.ShutdownTimeout.String())

	var drainErr error
	drainCtx, cancelDrain := context.WithTimeout(context.Background(), p.cfg.ShutdownTimeout)
	defer cancelDrain()

	if p.worker != nil {
		p.worker.Stop()
	}
	if p.retention != nil {
		// Ends the periodic sweep. A pass already running finishes its current row
		// and returns, and the wait below is bounded by the drain deadline.
		p.retention.Stop()
		select {
		case <-p.retentionDone:
		case <-drainCtx.Done():
			p.logger.Warn("retention sweep did not stop before the shutdown timeout")
		}
	}
	if p.media != nil {
		// Refuse new streams and cancel running ones now. Their local ends are
		// suppressed; HangupLive below ends every live leg.
		p.media.StopMedia()
	}
	if !p.serveDead {
		// Close connections that have not sent a request first, so Shutdown
		// waits only for requests that are actually in progress.
		p.unused.closeUnused()
		if err := p.httpServer.Shutdown(drainCtx); err != nil {
			drainErr = fmt.Errorf("shutdown: %w", err)
		}
		if err := <-p.serveErr; err != nil && !errors.Is(err, http.ErrServerClosed) && drainErr == nil {
			drainErr = fmt.Errorf("serve: %w", err)
		}
	}

	if p.worker != nil {
		select {
		case err := <-p.workerDone:
			if err != nil {
				p.logger.Error("call worker stopped with error", "error", err.Error())
			}
		case <-drainCtx.Done():
			// Past the deadline: abort the dial, which records it as
			// dial_unconfirmed. Then wait for the worker to return, bounded, so
			// it does not write to the store after the store closes.
			p.logger.Warn("call worker did not drain before the shutdown timeout")
			p.worker.Abort()
			select {
			case err := <-p.workerDone:
				if err != nil {
					p.logger.Error("call worker stopped with error", "error", err.Error())
				}
			case <-time.After(hangupFloor):
				p.logger.Warn("call worker did not stop before the store closed")
			}
		}
	}

	if p.media != nil && !p.media.WaitMedia(mediaWaitBound(p.cfg.ShutdownTimeout)) {
		p.logger.Warn("media sessions did not finish before the store closed")
	}
	// Orphan hangups are refused only after the HTTP drain, so a webhook that
	// commits while draining still hangs up its orphaned leg: HangupLive does
	// not cover terminal calls. Only a handler running past the drain deadline
	// is refused. Wait for any already running, so none touches the store
	// after close.
	if p.media != nil {
		p.media.RefuseOrphanHangups()
		orphanCtx, cancelOrphan := context.WithTimeout(context.Background(), mediaWaitBound(p.cfg.ShutdownTimeout))
		if err := p.media.WaitOrphanHangups(orphanCtx); err != nil {
			p.logger.Warn("orphan hangups did not finish before the store closed")
		}
		cancelOrphan()
	}

	// Best-effort: end live legs so callers are not left on a dead stream. The
	// budget is reserved, not the leftover of the drain: a drain that used the
	// whole deadline must not skip the hangups.
	if p.worker != nil && p.legs != nil {
		hangupCtx, cancelHangup := context.WithTimeout(context.Background(), hangupBudget(p.cfg.ShutdownTimeout))
		if err := p.worker.HangupLive(hangupCtx, p.legs); err != nil {
			p.logger.Warn("hangup at shutdown incomplete", "error", err.Error())
		}
		cancelHangup()
	}

	if drainErr != nil {
		return drainErr
	}
	p.logger.Info("shutdown complete")
	return nil
}

// hangupFloor is the least time reserved for the shutdown hangup pass, so a
// short shutdown timeout still gives every live leg one attempt.
const hangupFloor = 5 * time.Second

// hangupBudget reserves a share of the shutdown timeout for the hangup pass.
func hangupBudget(timeout time.Duration) time.Duration {
	if b := timeout / 3; b > hangupFloor {
		return b
	}
	return hangupFloor
}

// mediaWaitBound bounds how long a media session may take to finish after
// cancellation before the store closes anyway.
func mediaWaitBound(timeout time.Duration) time.Duration {
	return hangupBudget(timeout)
}
