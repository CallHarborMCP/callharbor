package clientip

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

// proxyTrusted stands for one reverse proxy's network.
var proxyTrusted = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/24")}

func req(peer string, xff ...string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r.RemoteAddr = peer
	for _, v := range xff {
		r.Header.Add("X-Forwarded-For", v)
	}
	return r
}

func TestKeyWithoutTrustedProxyUsesPeer(t *testing.T) {
	if got := Key(req("203.0.113.9:4000", "192.0.2.99"), nil); got != "203.0.113.9" {
		t.Fatalf("key = %q, want the peer", got)
	}
}

// An untrusted peer's X-Forwarded-For is ignored, so it cannot choose its key.
func TestKeyUntrustedPeerXFFIgnored(t *testing.T) {
	for _, xff := range []string{"192.0.2.1", "192.0.2.1, 192.0.2.2", "not-an-ip"} {
		if got := Key(req("203.0.113.9:4000", xff), proxyTrusted); got != "203.0.113.9" {
			t.Fatalf("XFF %q: key = %q, want the untrusted peer", xff, got)
		}
	}
}

// Behind a trusted proxy the rightmost untrusted entry is the client.
func TestKeyTrustedProxyPicksRightmostUntrusted(t *testing.T) {
	cases := []struct {
		name string
		xff  []string
		want string
	}{
		{"single client", []string{"198.51.100.7"}, "198.51.100.7"},
		{"client then proxy hop", []string{"198.51.100.7, 10.0.0.5"}, "198.51.100.7"},
		{"forged left entry ignored", []string{"192.0.2.66, 198.51.100.7"}, "198.51.100.7"},
		{"values split across headers", []string{"192.0.2.66", "198.51.100.7, 10.0.0.5"}, "198.51.100.7"},
		{"ipv6 client keys on /64", []string{"2001:db8:1:2:aaaa:bbbb:cccc:dddd"}, "2001:db8:1:2::/64"},
		{"mapped client keys as ipv4", []string{"::ffff:198.51.100.7"}, "198.51.100.7"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Key(req("10.0.0.2:4000", tc.xff...), proxyTrusted); got != tc.want {
				t.Fatalf("key = %q, want %q", got, tc.want)
			}
		})
	}
}

// Any malformed entry the walk reaches makes the header unusable, so the peer
// is the key.
func TestKeyMalformedXFFFallsBackToPeer(t *testing.T) {
	for _, xff := range []string{
		"", "198.51.100.7, ", "198.51.100.7,,10.0.0.5", "garbage",
		"198.51.100.7, garbage", "fe80::1%eth0", "10.0.0.5, 10.0.0.6",
		"198.51.100.7, fe80::1%eth0, 10.0.0.5",
	} {
		if got := Key(req("10.0.0.2:4000", xff), proxyTrusted); got != "10.0.0.2" {
			t.Fatalf("XFF %q: key = %q, want the trusted peer", xff, got)
		}
	}
}

// Only X-Forwarded-For is read.
func TestKeyIgnoresRealIPAndForwarded(t *testing.T) {
	r := req("10.0.0.2:4000")
	r.Header.Set("X-Real-IP", "198.51.100.7")
	r.Header.Set("Forwarded", "for=198.51.100.7")
	if got := Key(r, proxyTrusted); got != "10.0.0.2" {
		t.Fatalf("key = %q, want the peer", got)
	}
}

// Two IPv6 addresses in the same /64 share one key, so a host that rotates its
// low 64 bits gets one allowance. An address in another /64 gets its own.
func TestKeyIPv6SameSlash64SharesKey(t *testing.T) {
	a := Key(req("[2001:db8:1:2::aaaa]:4000"), nil)
	b := Key(req("[2001:db8:1:2:ffff:ffff:ffff:ffff]:4000"), nil)
	if a != b {
		t.Fatalf("same /64 keys differ: %q vs %q", a, b)
	}
	other := Key(req("[2001:db8:1:3::aaaa]:4000"), nil)
	if other == a {
		t.Fatalf("different /64 shares key %q", a)
	}
}

// The same /64 grouping holds behind a trusted proxy.
func TestKeyIPv6SameSlash64SharesKeyBehindProxy(t *testing.T) {
	a := Key(req("10.0.0.2:4000", "2001:db8:1:2::1"), proxyTrusted)
	b := Key(req("10.0.0.2:4000", "2001:db8:1:2::ffff"), proxyTrusted)
	if a != b {
		t.Fatalf("same /64 behind proxy keys differ: %q vs %q", a, b)
	}
}

// Every key fits the 64-byte bound the storage column enforces, even when the
// peer address cannot be parsed.
func TestKeyIsBounded(t *testing.T) {
	long := strings.Repeat("x", 200)
	for _, peer := range []string{
		"[2001:db8:1:2::aaaa]:4000",
		"198.51.100.7:4000",
		long + ":4000",
	} {
		if got := Key(req(peer), nil); len(got) > MaxKeyLength {
			t.Fatalf("key for %q is %d bytes, over %d", peer, len(got), MaxKeyLength)
		}
	}
}
