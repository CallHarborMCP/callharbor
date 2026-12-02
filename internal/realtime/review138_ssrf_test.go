package realtime

import (
	"net/netip"
	"testing"
)

// TestEndpointPolicyRefusesTranslationDestinationsEvenWhenAllowlisted: NAT64,
// 6to4 and Teredo addresses embed an IPv4 address, so a translation prefix can
// reach 169.254.169.254 or any private host. The allowlist must not admit them,
// even when the operator lists the translation prefix itself or a prefix that
// covers it.
func TestEndpointPolicyRefusesTranslationDestinationsEvenWhenAllowlisted(t *testing.T) {
	translated := []string{
		"64:ff9b::a9fe:a9fe",                   // NAT64 embedding 169.254.169.254
		"64:ff9b::7f00:1",                      // NAT64 embedding 127.0.0.1
		"64:ff9b:1::1",                         // NAT64 local-use prefix
		"2002:a9fe:a9fe::1",                    // 6to4 embedding 169.254.169.254
		"2002:7f00:1::1",                       // 6to4 embedding 127.0.0.1
		"2001:0:4136:e378:8000:63bf:f5ff:fffe", // Teredo
	}
	allowlists := []EndpointPolicy{
		{AllowPrefixes: []netip.Prefix{netip.MustParsePrefix("64:ff9b::/96")}},
		{AllowPrefixes: []netip.Prefix{netip.MustParsePrefix("64:ff9b:1::/48")}},
		{AllowPrefixes: []netip.Prefix{netip.MustParsePrefix("2002::/16")}},
		{AllowPrefixes: []netip.Prefix{netip.MustParsePrefix("2001::/32")}},
		{AllowPrefixes: []netip.Prefix{netip.MustParsePrefix("2001:0:4136::/48")}},
		{AllowPrefixes: []netip.Prefix{netip.MustParsePrefix("2002:a9fe::/32")}},
	}
	for _, s := range translated {
		ip := netip.MustParseAddr(s)
		for i, pol := range allowlists {
			if pol.Allowed(ip) {
				t.Errorf("allowlist %d admitted translation destination %s", i, s)
			}
		}
		if (EndpointPolicy{AllowPrivate: true}).Allowed(ip) != false {
			t.Errorf("AllowPrivate admitted translation destination %s", s)
		}
	}
}

// TestEndpointPolicyTranslationRuleLeavesPublicIPv6: the rule refuses only the
// translation prefixes. Ordinary public IPv6 stays dialable.
func TestEndpointPolicyTranslationRuleLeavesPublicIPv6(t *testing.T) {
	for _, s := range []string{"2606:4700:4700::1111", "2a00:1450:4001::200e"} {
		if !(EndpointPolicy{}).Allowed(netip.MustParseAddr(s)) {
			t.Errorf("public IPv6 %s refused", s)
		}
	}
}
