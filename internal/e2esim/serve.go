package e2esim

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx/telnyxfake"
	"github.com/CallHarborMCP/callharbor/internal/voicesim"
)

// Environment names. Nothing secret is taken from argv: keys and certificate
// paths come from files named in the environment.
const (
	EnvTLSCert        = "E2ESIM_TLS_CERT"
	EnvTLSKey         = "E2ESIM_TLS_KEY"
	EnvRESTListen     = "E2ESIM_REST_LISTEN"
	EnvControlListen  = "E2ESIM_CONTROL_LISTEN"
	EnvListen         = "E2ESIM_LISTEN"
	EnvRESTKeyFile    = "E2ESIM_REST_KEY_FILE"
	EnvControlKeyFile = "E2ESIM_CONTROL_KEY_FILE"
	EnvVoiceKeyFile   = "E2ESIM_VOICE_KEY_FILE"
	// EnvVoiceControlKeyFile names the key that guards /_sim/* on a voice sim.
	EnvVoiceControlKeyFile = "E2ESIM_VOICE_CONTROL_KEY_FILE"
	EnvConnectionID        = "E2ESIM_TELNYX_CONNECTION_ID"
	EnvCallerNumber        = "E2ESIM_TELNYX_CALLER_NUMBER"
)

const (
	serveShutdown  = 5 * time.Second
	readHeaderWait = 5 * time.Second
)

// Getenv is the environment lookup. Tests pass a map; the command passes
// os.Getenv.
type Getenv func(string) string

// readSecretFile returns the trimmed contents of a secret file. Empty files are
// refused.
func readSecretFile(path string) (string, error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- the operator names the key file through the environment; the path is configuration, not input
	if err != nil {
		return "", fmt.Errorf("e2esim: read key file: %w", sanitize(err))
	}
	v := strings.TrimSpace(string(raw))
	if v == "" {
		return "", errors.New("e2esim: key file is empty")
	}
	return v, nil
}

// sanitize keeps only the operation's error kind, so a path never reaches the
// log.
func sanitize(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return errors.New("io error")
}

// requireFixedListen accepts only an IP:port, never a hostname, so a listener
// cannot widen by DNS.
func requireFixedListen(name, addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("%s %q: %w", name, addr, err)
	}
	if net.ParseIP(host) == nil || port == "" {
		return fmt.Errorf("%s %q must be an IP:port", name, addr)
	}
	return nil
}

// loadTLS reads the certificate and key the role serves. Both paths are
// required.
func loadTLS(getenv Getenv) (*tls.Config, error) {
	certPath, keyPath := getenv(EnvTLSCert), getenv(EnvTLSKey)
	if certPath == "" || keyPath == "" {
		return nil, fmt.Errorf("%s and %s are required", EnvTLSCert, EnvTLSKey)
	}
	pair, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return nil, fmt.Errorf("e2esim: load tls pair: %w", sanitize(err))
	}
	return &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}, nil
}

// Serve runs an HTTP server on ln until ctx is done. The handler must already
// authenticate its routes.
func Serve(ctx context.Context, ln net.Listener, h http.Handler, tlsCfg *tls.Config) error {
	srv := &http.Server{Handler: h, ReadHeaderTimeout: readHeaderWait, TLSConfig: tlsCfg}
	errc := make(chan error, 1)
	go func() {
		if tlsCfg != nil {
			errc <- srv.ServeTLS(ln, "", "")
			return
		}
		errc <- srv.Serve(ln)
	}()
	select {
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), serveShutdown)
	defer cancel()
	return srv.Shutdown(shutdown)
}

// RunTelnyx is the telnyx role. It serves the Call Control REST surface over
// TLS on E2ESIM_REST_LISTEN and the sim's own control API on plain
// E2ESIM_CONTROL_LISTEN. The control listener must be on the internal network
// only; the suite's sut reaches it there.
func RunTelnyx(ctx context.Context, getenv Getenv, logger *slog.Logger) error {
	tlsCfg, err := loadTLS(getenv)
	if err != nil {
		return err
	}
	restAddr, controlAddr := getenv(EnvRESTListen), getenv(EnvControlListen)
	for name, addr := range map[string]string{EnvRESTListen: restAddr, EnvControlListen: controlAddr} {
		if err := requireFixedListen(name, addr); err != nil {
			return err
		}
	}
	restKey, err := readSecretFile(getenv(EnvRESTKeyFile))
	if err != nil {
		return err
	}
	controlKey, err := readSecretFile(getenv(EnvControlKeyFile))
	if err != nil {
		return err
	}
	connID, callerNum := getenv(EnvConnectionID), getenv(EnvCallerNumber)
	cc, err := telnyxfake.NewCallControl(telnyxfake.Account{
		APIKey: restKey, ControlAPIKey: controlKey, ConnectionID: connID, CallerNumber: callerNum, AppActive: true,
	})
	if err != nil {
		return err
	}
	restLn, err := net.Listen("tcp", restAddr)
	if err != nil {
		return fmt.Errorf("e2esim: listen rest: %w", sanitize(err))
	}
	ctlLn, err := net.Listen("tcp", controlAddr)
	if err != nil {
		_ = restLn.Close()
		return fmt.Errorf("e2esim: listen control: %w", sanitize(err))
	}
	logger.Info("telnyx simulator listening", "rest", restLn.Addr().String(), "control", ctlLn.Addr().String())
	return serveBoth(ctx, restLn, cc.REST(), tlsCfg, ctlLn, cc.Control())
}

// serveBoth runs the REST listener and the control listener under one context.
// The first error stops both.
func serveBoth(ctx context.Context, restLn net.Listener, rest http.Handler, tlsCfg *tls.Config, ctlLn net.Listener, ctl http.Handler) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errc := make(chan error, 2)
	go func() { errc <- Serve(ctx, restLn, rest, tlsCfg) }()
	go func() { errc <- Serve(ctx, ctlLn, ctl, nil) }()
	first := <-errc
	cancel()
	second := <-errc
	if first != nil {
		return first
	}
	return second
}

// RunVoice is the voice role. It serves the voicesim scripted handler over
// TLS on E2ESIM_LISTEN, with the simulator key from a file.
func RunVoice(ctx context.Context, getenv Getenv, logger *slog.Logger) error {
	tlsCfg, err := loadTLS(getenv)
	if err != nil {
		return err
	}
	listen := getenv(EnvListen)
	if err := requireFixedListen(EnvListen, listen); err != nil {
		return err
	}
	key, err := readSecretFile(getenv(EnvVoiceKeyFile))
	if err != nil {
		return err
	}
	controlKey, err := readSecretFile(getenv(EnvVoiceControlKeyFile))
	if err != nil {
		return err
	}
	sim, err := voicesim.NewScriptedWithControl(key, controlKey)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return fmt.Errorf("e2esim: listen: %w", sanitize(err))
	}
	logger.Info("voice simulator listening", "addr", ln.Addr().String())
	return Serve(ctx, ln, sim.Handler(), tlsCfg)
}

// Main dispatches the role named by args[0]. It returns the process exit code.
// stdout and stderr receive the role output; nothing is printed on argv or env.
func Main(args []string, getenv Getenv, stdout, stderr io.Writer, now time.Time, random io.Reader) int {
	logger := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stderr, "usage: e2esim init <output-dir> | e2esim telnyx | e2esim voice")
		return 2
	}
	switch args[0] {
	case "init":
		return RunInit(args[1:], stdout, stderr, now, random)
	case "telnyx", "voice":
		if len(args) != 1 {
			_, _ = fmt.Fprintln(stderr, "e2esim:", args[0], "takes no arguments; configure it through the environment")
			return 2
		}
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		var err error
		if args[0] == "telnyx" {
			err = RunTelnyx(ctx, getenv, logger)
		} else {
			err = RunVoice(ctx, getenv, logger)
		}
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "e2esim:", err)
			return 1
		}
		return 0
	default:
		_, _ = fmt.Fprintln(stderr, "e2esim: unknown role", args[0])
		return 2
	}
}
