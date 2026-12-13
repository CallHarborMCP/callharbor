package realtime

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"
)

// ErrSSRFBlocked reports a dial refused by the endpoint policy. It never
// includes the resolved address, so it cannot be used to probe internal hosts.
var ErrSSRFBlocked = errors.New("realtime: endpoint address is not allowed")

// EndpointPolicy controls which resolved addresses a provider dial may reach.
// The zero value allows only public addresses, which is the default for every
// user-supplied endpoint.
type EndpointPolicy struct {
	// AllowPrivate permits loopback, RFC 1918, link-local and other non-public
	// addresses. It is set only by an explicit, admin-approved deployment
	// policy for self-hosted gateways and tests.
	AllowPrivate bool
	// AllowPrefixes permits the listed non-public prefixes only. It is the
	// operator's CALLHARBOR_AI_PRIVATE_NETWORKS list. Every other blocked
	// address stays refused, and an entry never widens to the whole range.
	AllowPrefixes []netip.Prefix
}

// blockedPrefixes are the non-public ranges refused unless AllowPrivate is set.
// Link-local covers the cloud metadata address 169.254.169.254.
var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("::/128"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fec0::/10"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("ff00::/8"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("3fff::/20"),
	// Translation and tunnel prefixes embed an IPv4 address that may be
	// private, so a public-looking IPv6 address can reach an internal host.
	// NAT64 (RFC 6052, RFC 8215), 6to4 (RFC 3056), Teredo (RFC 4380).
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("2001::/32"),
}

// translationPrefixes are the ranges whose addresses embed an IPv4 address: NAT64
// (RFC 6052, RFC 8215), 6to4 (RFC 3056), Teredo (RFC 4380), the deprecated
// IPv4-compatible ::/96 (RFC 4291 section 2.5.5.1) and SIIT ::ffff:0:0:0/96
// (RFC 2765, RFC 6145). Unmap does not convert the last two, so the low 32 bits
// reach a private or loopback host. Each is refused under every policy, and
// operators cannot allowlist them. The IPv6 loopback address ::1 lies inside
// ::/96 but embeds no target; Allowed exempts it (see there).
var translationPrefixes = []netip.Prefix{
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("2001::/32"),
	netip.MustParsePrefix("::/96"),
	netip.MustParsePrefix("::ffff:0:0:0/96"),
}

// Allowed reports whether ip may be dialed under the policy. A scoped IPv6
// address (for example fe80::1%eth0) is refused under every policy: its zone
// makes it unequal to the prefixes below, so it would otherwise bypass them.
// Zone must be checked before Unmap, which discards it.
func (p EndpointPolicy) Allowed(ip netip.Addr) bool {
	if !ip.IsValid() || ip.Zone() != "" {
		return false
	}
	ip = ip.Unmap()
	if !ip.IsValid() {
		return false
	}
	// Unspecified and multicast destinations are never a provider endpoint, so
	// no policy, including AllowPrivate and the operator allowlist, can dial them.
	if ip.IsUnspecified() || ip.IsMulticast() {
		return false
	}
	// Addresses in translationPrefixes embed an IPv4 address that can point at a
	// private or metadata host. No policy dials them, not even an allowlist that
	// names the prefix, so the rule is always refused. The config loader refuses
	// such allowlist entries at startup as well. ::1 is exempt: it lies inside
	// ::/96 but is the IPv6 loopback, governed by ::1/128 in blockedPrefixes, so
	// AllowPrivate continues to admit it as it did before.
	if ip != netip.IPv6Loopback() {
		for _, pre := range translationPrefixes {
			if pre.Contains(ip) {
				return false
			}
		}
	}
	if p.AllowPrivate {
		return true
	}
	for _, pre := range p.AllowPrefixes {
		if pre.Contains(ip) {
			return true
		}
	}
	for _, pre := range blockedPrefixes {
		if pre.Contains(ip) {
			return false
		}
	}
	return true
}

// control runs on every connection attempt with the address that is actually
// being connected, after DNS resolution. Checking here, not on the hostname,
// defeats DNS rebinding and multi-record answers that include a private address.
func (p EndpointPolicy) control(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return ErrSSRFBlocked
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return ErrSSRFBlocked
	}
	if !p.Allowed(ip) {
		return ErrSSRFBlocked
	}
	return nil
}

// HTTPClient returns a client for provider WebSocket upgrades bounded by the
// shared HandshakeTimeout.
func (p EndpointPolicy) HTTPClient() *http.Client {
	return p.HTTPClientWithTimeout(HandshakeTimeout)
}

// HTTPClientWithTimeout returns a client for provider WebSocket upgrades. Every
// connection is checked against the policy, redirects are refused, and every
// stage of the handshake is bounded by timeout. A profile's handshake timeout
// must match the context bound the adapter sets, so the client is built with
// the same value.
func (p EndpointPolicy) HTTPClientWithTimeout(timeout time.Duration) *http.Client {
	timeout = EffectiveHandshakeTimeout(timeout)
	d := &net.Dialer{Timeout: timeout, Control: p.control}
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := d.DialContext(ctx, network, addr)
		if errors.Is(err, ErrSSRFBlocked) {
			return nil, ErrSSRFBlocked
		}
		return conn, err
	}
	// Proxy is left nil on purpose: an environment proxy would dial the proxy
	// address instead of the endpoint and bypass the Control check above.
	tr := &http.Transport{
		DialContext:           dial,
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
	}
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return fmt.Errorf("%w: redirects are not followed", ErrSSRFBlocked)
		},
	}
}
