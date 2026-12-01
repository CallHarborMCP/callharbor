// Package clientip picks the address a request is attributed to, for rate
// limits and throttles, and normalizes it into a bounded bucket key.
//
// It is shared by the OAuth limiters and the OIDC pending-flow and re-auth
// throttles, so both trust the same proxies and key clients the same way.
//
// The peer is the host of RemoteAddr. X-Forwarded-For is read only when the
// peer is in the trusted list (CALLHARBOR_TRUSTED_PROXIES). Then the chain is
// walked from the right, and the first entry that is not itself trusted is the
// client. A peer outside the trusted list, a missing header, a malformed or
// zoned entry, or a chain made only of trusted hops all fall back to the peer.
// X-Real-IP and Forwarded are never read.
package clientip

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// MaxKeyLength bounds every key Key returns. Storage columns that hold a key
// must allow at least this many bytes. The longest result is an IPv6 /64
// prefix in its shortest form, which is well under this bound.
const MaxKeyLength = 64

// Key returns the bucket key for the client that sent r. trusted lists the
// proxy peers whose X-Forwarded-For is believed. An IPv6 client keys on its
// /64, since one host usually controls a whole /64; an IPv4 client, including
// an IPv4-mapped one, keys on its full address. The result is never longer
// than MaxKeyLength.
func Key(r *http.Request, trusted []netip.Prefix) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return bounded(host)
	}
	peer = peer.Unmap()
	if InTrusted(peer, trusted) {
		if client, ok := forwardedClient(r.Header.Values("X-Forwarded-For"), trusted); ok {
			return LimiterKey(client)
		}
	}
	return LimiterKey(peer)
}

// forwardedClient returns the rightmost forwarded entry that is not a trusted
// proxy. Entries are comma-split across all header values, in order. It
// reports false when the chain has no such entry or any entry it reaches is
// empty, zoned, or not an IP address. Those entries are refused rather than
// skipped: a broken chain from a trusted proxy is a configuration fault, and
// the peer is the conservative key.
func forwardedClient(values []string, trusted []netip.Prefix) (netip.Addr, bool) {
	var hops []string
	for _, v := range values {
		hops = append(hops, strings.Split(v, ",")...)
	}
	for i := len(hops) - 1; i >= 0; i-- {
		hop := strings.TrimSpace(hops[i])
		if hop == "" || strings.Contains(hop, "%") {
			return netip.Addr{}, false
		}
		addr, err := netip.ParseAddr(hop)
		if err != nil {
			return netip.Addr{}, false
		}
		addr = addr.Unmap()
		if !InTrusted(addr, trusted) {
			return addr, true
		}
	}
	return netip.Addr{}, false
}

// InTrusted reports whether addr is inside one of the trusted prefixes.
func InTrusted(addr netip.Addr, trusted []netip.Prefix) bool {
	for _, p := range trusted {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// LimiterKey is the bucket for a client address: the full address for IPv4, and
// the /64 for IPv6. An IPv6 address that cannot be prefixed keys on itself.
func LimiterKey(addr netip.Addr) string {
	if addr.Is4() {
		return addr.String()
	}
	prefix, err := addr.Prefix(64)
	if err != nil {
		return bounded(addr.String())
	}
	return prefix.String()
}

// bounded caps a key that did not come from a parsed address. Only the
// unparseable-peer path reaches it, so the value is never a trusted address.
func bounded(s string) string {
	if len(s) > MaxKeyLength {
		return s[:MaxKeyLength]
	}
	return s
}
