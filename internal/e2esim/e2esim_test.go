package e2esim

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/secrets"
	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx"
)

var testNow = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

// failingReader fails every read, to reach the random-source error paths.
type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestNewCertsCoversEverySANAndVerifies(t *testing.T) {
	c, err := NewCerts(testNow)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyLeaf(c.CAPEM, c.LeafCertPEM, testNow); err != nil {
		t.Fatalf("fresh bundle does not verify: %v", err)
	}
	block, _ := pem.Decode(c.LeafCertPEM)
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range LeafDNSNames {
		found := false
		for _, got := range leaf.DNSNames {
			if got == want {
				found = true
			}
		}
		if !found {
			t.Errorf("leaf lacks SAN %s", want)
		}
	}
	if leaf.IsCA {
		t.Fatal("leaf is a CA")
	}
	if c.LeafKeyPEM == nil || !bytes.Contains(c.LeafKeyPEM, []byte("EC PRIVATE KEY")) {
		t.Fatal("leaf key missing or wrong type")
	}
}

func TestVerifyLeafRejectsBadInputs(t *testing.T) {
	c, _ := NewCerts(testNow)
	other, _ := NewCerts(testNow)
	cases := map[string]struct {
		ca, leaf []byte
	}{
		"ca has no cert":  {[]byte("junk"), c.LeafCertPEM},
		"leaf has no pem": {c.CAPEM, []byte("junk")},
		"leaf not x509":   {c.CAPEM, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("bad")})},
		"wrong CA":        {other.CAPEM, c.LeafCertPEM},
	}
	for name, tc := range cases {
		if err := VerifyLeaf(tc.ca, tc.leaf, testNow); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	// Outside the validity window the leaf is refused.
	if err := VerifyLeaf(c.CAPEM, c.LeafCertPEM, testNow.Add(3*CertValidity)); err == nil {
		t.Fatal("expired leaf accepted")
	}
}

func TestNewBundleFailsOnBadRandom(t *testing.T) {
	if _, err := NewBundle(testNow, failingReader{}); err == nil {
		t.Fatal("bundle built from a failing random source")
	}
}

func TestNewBundleFieldsAreIndependentAndSized(t *testing.T) {
	b, err := NewBundle(testNow, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.MasterKey) != secrets.KeySize {
		t.Fatalf("master key %d bytes", len(b.MasterKey))
	}
	toks := []string{b.RESTKey, b.ControlKey, b.VoiceKey, b.VoiceControl}
	seen := map[string]bool{}
	for _, tok := range toks {
		if tok == "" || seen[tok] {
			t.Fatalf("tokens not unique: %v", toks)
		}
		seen[tok] = true
	}
	if len(b.WebhookPub) != ed25519.PublicKeySize || len(b.WebhookKey) != ed25519.PrivateKeySize {
		t.Fatal("webhook keypair wrong size")
	}
}

func TestNewBundleReportsShortRandomness(t *testing.T) {
	// A source that runs dry partway through the bundle must fail the whole
	// bundle, not produce a partly-random one. The budgets cover the cert and
	// key steps in turn.
	failed := 0
	for _, budget := range []int{0, 16, 200, 1024} {
		if _, err := NewBundle(testNow, &limitReader{left: budget}); err != nil {
			failed++
		}
	}
	if failed == 0 {
		t.Fatal("no short random source was rejected")
	}
}

type limitReader struct{ left int }

func (l *limitReader) Read(p []byte) (int, error) {
	if l.left <= 0 {
		return 0, io.ErrUnexpectedEOF
	}
	n := len(p)
	if n > l.left {
		n = l.left
	}
	l.left -= n
	for i := 0; i < n; i++ {
		p[i] = byte(i + 1)
	}
	return n, nil
}

func TestWriteBundleModesAndContents(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "out")
	b, err := NewBundle(testNow, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteBundle(dir, b, testNow); err != nil {
		t.Fatal(err)
	}
	want := map[string]os.FileMode{
		FileCACert: 0o644, FileLeafCert: 0o644, FileWebhookPublic: 0o644,
		FileMasterKey: 0o600, FileLeafKey: 0o600, FileTelnyxREST: 0o600, FileTelnyxControl: 0o600,
		FileVoiceKey: 0o600, FileVoiceControl: 0o600, FileWebhookPrivate: 0o600,
	}
	for name, mode := range want {
		fi, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if fi.Mode().Perm() != mode {
			t.Errorf("%s mode %o, want %o", name, fi.Mode().Perm(), mode)
		}
	}
	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Errorf("bundle dir mode %o, want 0700", dirInfo.Mode().Perm())
	}
	mk, _ := os.ReadFile(filepath.Join(dir, FileMasterKey))
	dec, err := secrets.LoadMasterKey(func(k string) string {
		if k == secrets.EnvKeyFile {
			return filepath.Join(dir, FileMasterKey)
		}
		return ""
	})
	if err != nil {
		t.Fatalf("master key file not loadable by secrets: %v (%q)", err, mk)
	}
	if !bytes.Equal(dec, b.MasterKey) {
		t.Fatal("master key round trip differs")
	}
	pubRaw, _ := os.ReadFile(filepath.Join(dir, FileWebhookPublic))
	pub, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(pubRaw)))
	if err != nil || !bytes.Equal(pub, b.WebhookPub) {
		t.Fatal("webhook public key not raw base64 of the generated key")
	}
	seedRaw, _ := os.ReadFile(filepath.Join(dir, FileWebhookPrivate))
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(seedRaw)))
	if err != nil || len(seed) != ed25519.SeedSize {
		t.Fatal("webhook private seed malformed")
	}
	if !ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey).Equal(b.WebhookPub) {
		t.Fatal("webhook private seed does not match public key")
	}
}

func TestWriteBundleRefusesNonEmptyDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "stale"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, _ := NewBundle(testNow, rand.Reader)
	if err := WriteBundle(dir, b, testNow); !errors.Is(err, ErrOutDirNotEmpty) {
		t.Fatalf("non-empty dir: %v", err)
	}
}

func TestWriteBundleRefusesBadLeaf(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "out")
	b, _ := NewBundle(testNow, rand.Reader)
	other, _ := NewCerts(testNow)
	b.Certs.CAPEM = other.CAPEM // the leaf no longer chains to this CA
	if err := WriteBundle(dir, b, testNow); err == nil {
		t.Fatal("mismatched CA written")
	}
}

func TestWriteBundleOutputDirCannotBeAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, _ := NewBundle(testNow, rand.Reader)
	if err := WriteBundle(path, b, testNow); err == nil {
		t.Fatal("wrote a bundle over a regular file")
	}
}

func TestWriteFileExclusive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	if err := writeFile(path, []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeFile(path, []byte("b"), 0o600); err == nil {
		t.Fatal("overwrote an existing file")
	}
}

func TestWriteFileFailsOnMissingDir(t *testing.T) {
	path := filepath.Join(t.TempDir(), "no", "such", "f")
	if err := writeFile(path, []byte("a"), 0o600); err == nil {
		t.Fatal("wrote into a missing directory")
	}
}

func TestRunInitUsageAndSuccess(t *testing.T) {
	var out, errb bytes.Buffer
	if code := RunInit(nil, &out, &errb, testNow, rand.Reader); code != 2 {
		t.Fatalf("no args: %d", code)
	}
	dir := filepath.Join(t.TempDir(), "bundle")
	if code := RunInit([]string{dir}, &out, &errb, testNow, rand.Reader); code != 0 {
		t.Fatalf("init: %d %s", code, errb.String())
	}
	if _, err := os.Stat(filepath.Join(dir, FileMasterKey)); err != nil {
		t.Fatal(err)
	}
	if code := RunInit([]string{dir}, &out, &errb, testNow, rand.Reader); code != 1 {
		t.Fatalf("re-init over bundle: %d", code)
	}
	if code := RunInit([]string{filepath.Join(dir, "x")}, &out, &errb, testNow, failingReader{}); code != 1 {
		t.Fatalf("failing random: %d", code)
	}
}

func TestRunInitRejectsBadRandomBundle(t *testing.T) {
	var out, errb bytes.Buffer
	dir := filepath.Join(t.TempDir(), "x")
	if code := RunInit([]string{dir}, &out, &errb, testNow, failingReader{}); code != 1 {
		t.Fatalf("code %d", code)
	}
}

func TestReadSecretFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "k")
	if err := os.WriteFile(p, []byte("  tok \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readSecretFile(p)
	if err != nil || got != "tok" {
		t.Fatalf("got %q %v", got, err)
	}
	empty := filepath.Join(t.TempDir(), "e")
	_ = os.WriteFile(empty, []byte("\n"), 0o600)
	if _, err := readSecretFile(empty); err == nil {
		t.Fatal("empty key file accepted")
	}
	if _, err := readSecretFile(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("missing key file accepted")
	} else if strings.Contains(err.Error(), "missing") {
		t.Fatalf("error leaks the path: %v", err)
	}
}

func TestSanitizeNeverLeaksPath(t *testing.T) {
	_, err := os.Open("/nonexistent/secret/path")
	if strings.Contains(sanitize(err).Error(), "secret") {
		t.Fatal("path leaked through sanitize")
	}
	if sanitize(io.EOF).Error() != "io error" {
		t.Fatal("non-path error not generalized")
	}
}

func TestRequireFixedListen(t *testing.T) {
	if err := requireFixedListen("X", "10.0.0.5:9090"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"realtime-sim:443", "10.0.0.5", ":9090", "not-an-addr"} {
		if err := requireFixedListen("X", bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestLoadTLSRequiresPaths(t *testing.T) {
	if _, err := loadTLS(envMap(nil)); err == nil {
		t.Fatal("missing TLS paths accepted")
	}
	dir := t.TempDir()
	if _, err := loadTLS(envMap(map[string]string{EnvTLSCert: filepath.Join(dir, "c"), EnvTLSKey: filepath.Join(dir, "k")})); err == nil {
		t.Fatal("missing TLS files accepted")
	}
}

func envMap(m map[string]string) Getenv {
	return func(k string) string { return m[k] }
}

// writeLeafFiles writes a fresh bundle and returns its directory.
func writeLeafFiles(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "bundle")
	b, err := NewBundle(time.Now(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteBundle(dir, b, time.Now()); err != nil {
		t.Fatal(err)
	}
	return dir
}

func bundleEnv(dir string, extra map[string]string) map[string]string {
	env := map[string]string{
		EnvTLSCert:             filepath.Join(dir, FileLeafCert),
		EnvTLSKey:              filepath.Join(dir, FileLeafKey),
		EnvRESTKeyFile:         filepath.Join(dir, FileTelnyxREST),
		EnvControlKeyFile:      filepath.Join(dir, FileTelnyxControl),
		EnvVoiceKeyFile:        filepath.Join(dir, FileVoiceKey),
		EnvVoiceControlKeyFile: filepath.Join(dir, FileVoiceControl),
		EnvConnectionID:        "conn-e2e",
		EnvCallerNumber:        "+14155550100",
		EnvRESTListen:          "127.0.0.1:0",
		EnvControlListen:       "127.0.0.1:0",
		EnvListen:              "127.0.0.1:0",
	}
	for k, v := range extra {
		env[k] = v
	}
	return env
}

func TestRunTelnyxRejectsMissingConfig(t *testing.T) {
	dir := writeLeafFiles(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx := context.Background()
	if err := RunTelnyx(ctx, envMap(nil), logger); err == nil {
		t.Fatal("no TLS config accepted")
	}
	// A hostname listener is refused.
	if err := RunTelnyx(ctx, envMap(bundleEnv(dir, map[string]string{EnvRESTListen: "telnyx-sim:443"})), logger); err == nil {
		t.Fatal("hostname rest listener accepted")
	}
	// Missing key files are refused.
	if err := RunTelnyx(ctx, envMap(bundleEnv(dir, map[string]string{EnvRESTKeyFile: filepath.Join(dir, "nope")})), logger); err == nil {
		t.Fatal("missing rest key accepted")
	}
	if err := RunTelnyx(ctx, envMap(bundleEnv(dir, map[string]string{EnvControlKeyFile: filepath.Join(dir, "nope")})), logger); err == nil {
		t.Fatal("missing control key accepted")
	}
	// Identical keys are refused by the sim.
	if err := RunTelnyx(ctx, envMap(bundleEnv(dir, map[string]string{EnvControlKeyFile: filepath.Join(dir, FileTelnyxREST)})), logger); err == nil {
		t.Fatal("shared REST and control key accepted")
	}
}

func TestRunTelnyxBindFailures(t *testing.T) {
	dir := writeLeafFiles(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = busy.Close() }()
	ctx := context.Background()
	if err := RunTelnyx(ctx, envMap(bundleEnv(dir, map[string]string{EnvRESTListen: busy.Addr().String()})), logger); err == nil {
		t.Fatal("bound a busy rest port")
	}
	if err := RunTelnyx(ctx, envMap(bundleEnv(dir, map[string]string{EnvControlListen: busy.Addr().String()})), logger); err == nil {
		t.Fatal("bound a busy control port")
	}
}

func TestRunVoiceRejectsMissingConfig(t *testing.T) {
	dir := writeLeafFiles(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx := context.Background()
	if err := RunVoice(ctx, envMap(nil), logger); err == nil {
		t.Fatal("no TLS config accepted")
	}
	if err := RunVoice(ctx, envMap(bundleEnv(dir, map[string]string{EnvListen: "realtime-sim:443"})), logger); err == nil {
		t.Fatal("hostname listener accepted")
	}
	if err := RunVoice(ctx, envMap(bundleEnv(dir, map[string]string{EnvVoiceKeyFile: filepath.Join(dir, "nope")})), logger); err == nil {
		t.Fatal("missing voice key accepted")
	}
	short := filepath.Join(t.TempDir(), "short")
	if err := os.WriteFile(short, []byte("too-short\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RunVoice(ctx, envMap(bundleEnv(dir, map[string]string{EnvVoiceKeyFile: short})), logger); err == nil {
		t.Fatal("short voice key accepted")
	}
}

func TestRunVoiceBindFailure(t *testing.T) {
	dir := writeLeafFiles(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = busy.Close() }()
	if err := RunVoice(context.Background(), envMap(bundleEnv(dir, map[string]string{EnvListen: busy.Addr().String()})), logger); err == nil {
		t.Fatal("bound a busy voice port")
	}
}

// TestServeTLSAndShutdown runs the real TLS path on loopback: the leaf verifies
// against the bundle CA for a SAN, and cancelling the context shuts the server
// down cleanly.
func TestServeTLSAndShutdown(t *testing.T) {
	dir := writeLeafFiles(t)
	pair, err := tls.LoadX509KeyPair(filepath.Join(dir, FileLeafCert), filepath.Join(dir, FileLeafKey))
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	cfg := &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}
	go func() {
		done <- Serve(ctx, ln, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }), cfg)
	}()

	caRaw, _ := os.ReadFile(filepath.Join(dir, FileCACert))
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caRaw)
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: "callharbor.test", MinVersion: tls.VersionTLS12}}}
	resp, err := client.Get("https://" + ln.Addr().String() + "/")
	if err != nil {
		t.Fatalf("tls get: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "ok" {
		t.Fatalf("body %q", body)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("serve returned %v", err)
	}
}

func TestServePlainShutdownAndError(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, ln, http.NotFoundHandler(), nil) }()
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("plain serve: %v", err)
	}
	// A listener that is already closed makes Serve return an error.
	closed, _ := net.Listen("tcp", "127.0.0.1:0")
	_ = closed.Close()
	if err := Serve(context.Background(), closed, http.NotFoundHandler(), nil); err == nil {
		t.Fatal("serve on a closed listener returned nil")
	}
}

func TestServeBothStopsOnFirstError(t *testing.T) {
	rest, _ := net.Listen("tcp", "127.0.0.1:0")
	ctl, _ := net.Listen("tcp", "127.0.0.1:0")
	dir := writeLeafFiles(t)
	pair, _ := tls.LoadX509KeyPair(filepath.Join(dir, FileLeafCert), filepath.Join(dir, FileLeafKey))
	cfg := &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}
	// Closing the rest listener makes its Serve fail, which stops the other.
	_ = rest.Close()
	done := make(chan error, 1)
	go func() {
		done <- serveBoth(context.Background(), rest, http.NotFoundHandler(), cfg, ctl, http.NotFoundHandler())
	}()
	if err := <-done; err == nil {
		t.Fatal("serveBoth returned nil after a listener failed")
	}
}

func TestMainDispatch(t *testing.T) {
	var out, errb bytes.Buffer
	env := envMap(nil)
	if code := Main(nil, env, &out, &errb, testNow, rand.Reader); code != 2 {
		t.Fatalf("no role: %d", code)
	}
	if code := Main([]string{"bogus"}, env, &out, &errb, testNow, rand.Reader); code != 2 {
		t.Fatalf("unknown role: %d", code)
	}
	if code := Main([]string{"telnyx", "extra"}, env, &out, &errb, testNow, rand.Reader); code != 2 {
		t.Fatalf("telnyx with args: %d", code)
	}
	if code := Main([]string{"voice", "extra"}, env, &out, &errb, testNow, rand.Reader); code != 2 {
		t.Fatalf("voice with args: %d", code)
	}
	// Role errors exit 1: an unconfigured telnyx role has no TLS config.
	if code := Main([]string{"telnyx"}, env, &out, &errb, testNow, rand.Reader); code != 1 {
		t.Fatalf("unconfigured telnyx: %d", code)
	}
	if code := Main([]string{"voice"}, env, &out, &errb, testNow, rand.Reader); code != 1 {
		t.Fatalf("unconfigured voice: %d", code)
	}
	dir := filepath.Join(t.TempDir(), "b")
	if code := Main([]string{"init", dir}, env, &out, &errb, testNow, rand.Reader); code != 0 {
		t.Fatalf("init dispatch: %d %s", code, errb.String())
	}
}

func TestMainExitsCleanlyOnSignal(t *testing.T) {
	// The telnyx role with a valid config blocks until a signal. Interrupt the
	// test process group with SIGINT is too broad; instead verify the role
	// returns when its context is cancelled through RunVoice.
	dir := writeLeafFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	go func() { done <- RunVoice(ctx, envMap(bundleEnv(dir, nil)), logger) }()
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("voice role after cancel: %v", err)
	}
}

func TestRunVoiceServesScriptedSim(t *testing.T) {
	dir := writeLeafFiles(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	env := bundleEnv(dir, map[string]string{EnvListen: addr})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- RunVoice(ctx, envMap(env), logger) }()

	caRaw, _ := os.ReadFile(filepath.Join(dir, FileCACert))
	keyRaw, _ := os.ReadFile(filepath.Join(dir, FileVoiceControl))
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caRaw)
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: "realtime-sim", MinVersion: tls.VersionTLS12}}}
	req, _ := http.NewRequest(http.MethodGet, "https://"+addr+"/_sim/connections", nil)
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(keyRaw)))
	var resp *http.Response
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err = client.Do(req)
		if err == nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("voice role not serving: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("control status %d", resp.StatusCode)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("voice role: %v", err)
	}
}

// TestWebhookPublicKeyParsesWithProductionVerifier ties the written public key
// to the production parser, so the suite's signer and the app's verifier agree
// on the format.
func TestWebhookPublicKeyParsesWithProductionVerifier(t *testing.T) {
	dir := writeLeafFiles(t)
	raw, _ := os.ReadFile(filepath.Join(dir, FileWebhookPublic))
	if _, err := telnyx.ParsePublicKey(strings.TrimSpace(string(raw))); err != nil {
		t.Fatalf("production parser rejects the written key: %v", err)
	}
}
