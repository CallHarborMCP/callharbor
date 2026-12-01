// Command oidcsim runs the test-only OpenID Connect simulator used by the
// local end-to-end environment. It is not a production identity provider.
//
// Configuration is taken from the environment so the secret never appears on
// a command line:
//
//	OIDCSIM_LISTEN        listen address, default 127.0.0.1:4175
//	OIDCSIM_ISSUER        exact issuer URL, for example http://127.0.0.1:4175
//	OIDCSIM_CLIENT_ID     the one client the simulator accepts
//	OIDCSIM_CLIENT_SECRET client secret, read from this variable
//	OIDCSIM_REDIRECT_URIS comma-separated exact callback URLs
//
// The secret is required and must be at least 32 bytes. The process refuses to
// listen on anything but a loopback address, because it is test tooling and
// accepts any subject typed into its sign-in form.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/oidcsim"
)

const (
	defaultListen = "127.0.0.1:4175"
	minSecretLen  = 32
	shutdownAfter = 5 * time.Second
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "oidcsim:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, listen, err := configFromEnv(os.Getenv)
	if err != nil {
		return err
	}
	sim, err := oidcsim.New(cfg)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	srv := &http.Server{
		Handler:           sim.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	logger.Info("oidc simulator listening", "issuer", cfg.Issuer, "addr", ln.Addr().String())

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	select {
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-stop:
	}
	ctx, cancel := context.WithTimeout(context.Background(), shutdownAfter)
	defer cancel()
	return srv.Shutdown(ctx)
}

// configFromEnv validates the environment and returns the simulator config and
// the listen address. Errors name the variable and never print the secret.
func configFromEnv(getenv func(string) string) (oidcsim.Config, string, error) {
	listen := strings.TrimSpace(getenv("OIDCSIM_LISTEN"))
	if listen == "" {
		listen = defaultListen
	}
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return oidcsim.Config{}, "", errors.New("OIDCSIM_LISTEN must be host:port")
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return oidcsim.Config{}, "", errors.New("OIDCSIM_LISTEN must be a loopback address")
	}

	issuer := strings.TrimSpace(getenv("OIDCSIM_ISSUER"))
	u, err := url.Parse(issuer)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return oidcsim.Config{}, "", errors.New("OIDCSIM_ISSUER must be an absolute http(s) URL")
	}
	// A bare trailing slash is the origin itself and is trimmed below.
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return oidcsim.Config{}, "", errors.New("OIDCSIM_ISSUER must be an origin with no path, query, fragment or userinfo")
	}

	clientID := strings.TrimSpace(getenv("OIDCSIM_CLIENT_ID"))
	if clientID == "" {
		return oidcsim.Config{}, "", errors.New("OIDCSIM_CLIENT_ID is required")
	}
	secret := getenv("OIDCSIM_CLIENT_SECRET")
	if len(secret) < minSecretLen {
		return oidcsim.Config{}, "", fmt.Errorf("OIDCSIM_CLIENT_SECRET must be at least %d bytes", minSecretLen)
	}

	var redirects []string
	for _, r := range strings.Split(getenv("OIDCSIM_REDIRECT_URIS"), ",") {
		if r = strings.TrimSpace(r); r != "" {
			redirects = append(redirects, r)
		}
	}
	if len(redirects) == 0 {
		return oidcsim.Config{}, "", errors.New("OIDCSIM_REDIRECT_URIS is required")
	}

	return oidcsim.Config{
		Issuer:       strings.TrimRight(issuer, "/"),
		ClientID:     clientID,
		ClientSecret: secret,
		RedirectURIs: redirects,
	}, listen, nil
}
