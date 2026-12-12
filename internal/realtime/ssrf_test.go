package realtime

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestEndpointPolicyClassifiesAddresses(t *testing.T) {
	def := EndpointPolicy{}
	allowPriv := EndpointPolicy{AllowPrivate: true}

	blocked := []string{
		"127.0.0.1", "127.8.8.8",
		"10.1.2.3", "172.16.0.1", "172.31.255.255", "192.168.1.1",
		"169.254.169.254",
		"100.64.0.1",
		"240.0.0.1",
		"::1", "fc00::1", "fd12::1", "fe80::1",
		"::ffff:10.0.0.1", "::ffff:169.254.169.254", "::ffff:127.0.0.1",
		// Deprecated IPv4-compatible ::/96 (loopback and metadata as ::7f00:1
		// and ::a9fe:a9fe), discard-only 100::/64, deprecated site-local
		// fec0::/10 and documentation 3fff::/20 (RFC 9637).
		"::7f00:1", "::a9fe:a9fe", "100::1", "fec0::1", "3fff::1",
		// SIIT IPv4-translated ::ffff:0:0:0/96 (RFC 2765, RFC 6145): the
		// IPv4 address sits in the low 32 bits and is not unmapped.
		"::ffff:0:a00:1", "::ffff:0:7f00:1",
	}
	for _, s := range blocked {
		ip := netip.MustParseAddr(s)
		if def.Allowed(ip) {
			t.Errorf("default policy must block %s", s)
		}
		if !allowPriv.Allowed(ip) {
			t.Errorf("AllowPrivate must permit %s", s)
		}
	}

	// NAT64, 6to4 and Teredo addresses can embed a private IPv4 address. They are
	// refused under every policy, including AllowPrivate.
	translated := []string{
		"64:ff9b::a9fe:a9fe", "64:ff9b::7f00:1", "64:ff9b:1::1",
		"2002:0a00:0001::1", "2002:7f00:0001::1",
		"2001:0:4136:e378:8000:63bf:f5ff:fffe",
	}
	for _, s := range translated {
		ip := netip.MustParseAddr(s)
		if def.Allowed(ip) || allowPriv.Allowed(ip) {
			t.Errorf("translation address %s must be refused under every policy", s)
		}
	}

	public := []string{"1.1.1.1", "8.8.8.8", "13.107.42.14", "2606:4700:4700::1111", "::ffff:8.8.8.8"}
	for _, s := range public {
		if !def.Allowed(netip.MustParseAddr(s)) {
			t.Errorf("default policy must allow public %s", s)
		}
	}

	if def.Allowed(netip.Addr{}) {
		t.Error("invalid address must be refused")
	}
}

// TestEndpointPolicyAlwaysRefusesUnspecifiedAndMulticast: the unspecified
// addresses (0.0.0.0, ::) and multicast destinations are never a valid provider
// endpoint. They stay refused even under AllowPrivate or an allowlist that names
// them, so no operator setting can make them dialable.
func TestEndpointPolicyAlwaysRefusesUnspecifiedAndMulticast(t *testing.T) {
	always := []string{
		"0.0.0.0", "::", "::ffff:0.0.0.0",
		"224.0.0.1", "239.255.255.250", "::ffff:224.0.0.1",
		"ff02::1", "ff00::1",
	}
	everything := netip.MustParsePrefix("0.0.0.0/0")
	everythingV6 := netip.MustParsePrefix("::/0")
	policies := map[string]EndpointPolicy{
		"default":      {},
		"allowPrivate": {AllowPrivate: true},
		"allowlisted":  {AllowPrefixes: []netip.Prefix{everything, everythingV6}},
	}
	for name, pol := range policies {
		for _, s := range always {
			if pol.Allowed(netip.MustParseAddr(s)) {
				t.Errorf("%s policy allowed %s", name, s)
			}
		}
	}
}

// TestEndpointPolicyAllowPrefixesIsNarrow proves the operator allowlist
// permits exactly the listed private prefixes. Other private, link-local and
// cloud-metadata addresses stay refused, and IPv4-mapped IPv6 addresses are
// judged by their IPv4 value.
func TestEndpointPolicyAllowPrefixesIsNarrow(t *testing.T) {
	pol := EndpointPolicy{AllowPrefixes: []netip.Prefix{netip.MustParsePrefix("10.20.0.0/16")}}
	allowed := []string{"10.20.0.5", "10.20.255.255", "::ffff:10.20.1.1"}
	for _, s := range allowed {
		if !pol.Allowed(netip.MustParseAddr(s)) {
			t.Errorf("allowlisted %s refused", s)
		}
	}
	refused := []string{
		"10.21.0.1", "10.0.0.1", "192.168.1.1", "127.0.0.1",
		"169.254.169.254", "::ffff:169.254.169.254", "fe80::1", "::1",
	}
	for _, s := range refused {
		if pol.Allowed(netip.MustParseAddr(s)) {
			t.Errorf("non-allowlisted %s allowed", s)
		}
	}
	if !(EndpointPolicy{}).Allowed(netip.MustParseAddr("8.8.8.8")) {
		t.Error("public address refused by default policy")
	}
}

// TestEndpointPolicyMetadataRequiresExplicitListing: 169.254.169.254 is refused
// unless an operator lists it, and a listing of its /32 admits only that host.
func TestEndpointPolicyMetadataRequiresExplicitListing(t *testing.T) {
	meta := netip.MustParseAddr("169.254.169.254")
	if (EndpointPolicy{}).Allowed(meta) {
		t.Fatal("metadata address allowed by default")
	}
	listed := EndpointPolicy{AllowPrefixes: []netip.Prefix{netip.MustParsePrefix("169.254.169.254/32")}}
	if !listed.Allowed(meta) {
		t.Fatal("explicitly listed metadata address refused")
	}
	if listed.Allowed(netip.MustParseAddr("169.254.169.253")) {
		t.Fatal("neighbouring link-local address allowed by a /32 listing")
	}
}

// TestEndpointPolicyAllowPrefixesDialTime checks the allowlist at connect time,
// on the dialed address, and not on the hostname. A non-allowlisted loopback
// server must still be refused under an allowlist that does not cover it.
func TestEndpointPolicyAllowPrefixesDialTime(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pol := EndpointPolicy{AllowPrefixes: []netip.Prefix{netip.MustParsePrefix("10.20.0.0/16")}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := pol.HTTPClient().Do(req)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("loopback dialed under an allowlist that does not cover it")
	}
	if !errors.Is(err, ErrSSRFBlocked) || hits != 0 {
		t.Fatalf("want ErrSSRFBlocked with no hit, got %v (hits %d)", err, hits)
	}
}

// TestEndpointPolicyDNSRebindingRefused: a hostname whose answer moves to a
// private address is refused at connect time. The Control hook checks the
// address actually dialed, so a name that resolves to loopback cannot reach it.
func TestEndpointPolicyDNSRebindingRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost:"+strconv.Itoa(port)+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (EndpointPolicy{}).HTTPClient().Do(req); !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("rebinding-style hostname: want ErrSSRFBlocked, got %v", err)
	}
}

// TestEndpointPolicyClientHonoursHandshakeTimeout: a per-profile timeout bounds
// the client, and zero falls back to the shared default.
func TestEndpointPolicyClientHonoursHandshakeTimeout(t *testing.T) {
	if got := (EndpointPolicy{}).HTTPClientWithTimeout(5 * time.Second).Timeout; got != 5*time.Second {
		t.Fatalf("client timeout = %v, want 5s", got)
	}
	if got := (EndpointPolicy{}).HTTPClientWithTimeout(0).Timeout; got != HandshakeTimeout {
		t.Fatalf("zero timeout = %v, want default %v", got, HandshakeTimeout)
	}
}

// TestEndpointPolicyRefusesZonedAddresses: a scoped IPv6 address never matches
// the blocked prefixes (its zone breaks Contains), so it must be refused by
// an explicit zone check under both policies, and at dial time.
func TestEndpointPolicyRefusesZonedAddresses(t *testing.T) {
	zoned := []string{"::1%lo", "fe80::1%eth0", "fd00:ec2::254%eth0", "::%eth0", "2606:4700:4700::1111%eth0"}
	for _, s := range zoned {
		ip := netip.MustParseAddr(s)
		if (EndpointPolicy{}).Allowed(ip) {
			t.Errorf("default policy must refuse zoned %s", s)
		}
		if (EndpointPolicy{AllowPrivate: true}).Allowed(ip) {
			t.Errorf("AllowPrivate must refuse zoned %s", s)
		}
		for _, p := range []EndpointPolicy{{}, {AllowPrivate: true}} {
			err := p.control("tcp", "["+s+"]:443", nil)
			if !errors.Is(err, ErrSSRFBlocked) {
				t.Errorf("dial to [%s]:443 under %+v: want ErrSSRFBlocked, got %v", s, p, err)
			}
		}
	}
}

// TestSSRFPolicyBlocksPrivateDialAtConnectTime proves the check runs on the
// address actually dialed. A loopback server stands in for an internal host.
// The default policy must refuse it before any request reaches the server.
func TestSSRFPolicyBlocksPrivateDialAtConnectTime(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client := EndpointPolicy{}.HTTPClient()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("default policy dialed a loopback address")
	}
	if !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("want ErrSSRFBlocked, got %v", err)
	}
	if hits != 0 {
		t.Fatalf("blocked dial still reached the server %d times", hits)
	}
}

// TestSSRFPolicyAllowsPrivateOnlyWhenApproved is the positive control: the
// same loopback server is reachable once an admin-approved policy allows it.
func TestSSRFPolicyAllowsPrivateOnlyWhenApproved(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client := EndpointPolicy{AllowPrivate: true}.HTTPClient()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("approved policy must dial loopback: %v", err)
	}
	_ = resp.Body.Close()
}

// TestSSRFPolicyRefusesRedirects checks that a redirect cannot move the dial to
// an address the policy would not have allowed as the first hop.
func TestSSRFPolicyRefusesRedirects(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(target.Close)
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	t.Cleanup(redirector.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client := EndpointPolicy{AllowPrivate: true}.HTTPClient()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, redirector.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("redirect was followed")
	}
	if !strings.Contains(err.Error(), "redirects are not followed") {
		t.Fatalf("want redirect refusal, got %v", err)
	}
}

// TestSSRFErrorDoesNotLeakAddress checks that a blocked dial does not expose
// the resolved address it refused. The caller's own URL is echoed by net/http,
// so the host is a name that resolves to loopback; the resolved IP must not
// appear in the error.
func TestSSRFErrorDoesNotLeakAddress(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client := EndpointPolicy{}.HTTPClient()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost:"+strconv.Itoa(port)+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Do(req)
	if err == nil {
		t.Fatal("loopback was reachable under the default policy")
	}
	if !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("want ErrSSRFBlocked, got %v", err)
	}
	if strings.Contains(err.Error(), "127.0.0.1") || strings.Contains(err.Error(), "::1") {
		t.Fatalf("error leaks the resolved address: %v", err)
	}
}
