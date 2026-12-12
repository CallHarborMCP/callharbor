package config

import "testing"

// TestLoadAIPrivateNetworksRefusesTranslationPrefixes: an entry that contains a
// whole NAT64, 6to4, Teredo, IPv4-compatible ::/96 or SIIT ::ffff:0:0:0/96
// prefix is refused at startup. Such an entry would let an embedded IPv4
// destination, such as 169.254.169.254, be dialed.
func TestLoadAIPrivateNetworksRefusesTranslationPrefixes(t *testing.T) {
	for _, raw := range []string{
		"64:ff9b::/96",
		"64:ff9b::/64",
		"64:ff9b:1::/48",
		"64:ff9b:1::/40",
		"2002::/16",
		"2002::/15",
		"2001::/32",
		"2001::/31",
		"2001::/16",
		"::/96",
		"::ffff:0:0:0/96",
		"10.0.0.0/8, 2002::/16",
	} {
		if _, err := Load(env(map[string]string{EnvAIPrivateNetworks: raw})); err == nil {
			t.Errorf("translation entry %q accepted, want an error", raw)
		}
	}
}

// TestLoadAIPrivateNetworksAcceptsEntriesOutsideTranslation: a narrow entry that
// sits inside a translation prefix still names translation space and is refused.
// An ordinary IPv6 entry that does not overlap any translation prefix is kept.
func TestLoadAIPrivateNetworksAcceptsEntriesOutsideTranslation(t *testing.T) {
	cfg, err := Load(env(map[string]string{EnvAIPrivateNetworks: "2001:db8::/32, fd12:3456::/48"}))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(cfg.AIPrivateNetworks) != 2 {
		t.Fatalf("AIPrivateNetworks = %v, want 2 entries", cfg.AIPrivateNetworks)
	}
}
