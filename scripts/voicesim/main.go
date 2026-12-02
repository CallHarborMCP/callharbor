// Command voicesim runs the test-only AI voice provider simulator used by the
// local end-to-end environment. It is not a production provider.
//
// Configuration comes from the environment so the key never appears on a
// command line:
//
//	VOICESIM_LISTEN   listen address, default 127.0.0.1:4180
//	VOICESIM_API_KEY  required Bearer key, at least 16 bytes
//
// The process refuses to listen on anything but a loopback address.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/voicesim"
)

const (
	defaultListen = "127.0.0.1:4180"
	shutdownAfter = 5 * time.Second
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "voicesim:", err)
		os.Exit(1)
	}
}

func run() error {
	listen, key, err := configFromEnv(os.Getenv)
	if err != nil {
		return err
	}
	sim, err := voicesim.New(key)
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
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	logger.Info("voice simulator listening", "addr", ln.Addr().String())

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

// configFromEnv reads the listen address and key. The key is required, and the
// address must be loopback.
func configFromEnv(getenv func(string) string) (listen, key string, err error) {
	listen = getenv("VOICESIM_LISTEN")
	if listen == "" {
		listen = defaultListen
	}
	if err := requireLoopback(listen); err != nil {
		return "", "", err
	}
	key = getenv("VOICESIM_API_KEY")
	if key == "" {
		return "", "", errors.New("VOICESIM_API_KEY is required")
	}
	return listen, key, nil
}

// requireLoopback refuses any listen address that is not a loopback IP. A
// host name is refused too, so the bind cannot silently widen.
func requireLoopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("VOICESIM_LISTEN %q: %w", addr, err)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("VOICESIM_LISTEN %q must be a loopback IP address", addr)
	}
	return nil
}
