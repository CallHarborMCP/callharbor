package callpolicy

import (
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/config"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// TestResolveDefaultPrecedence is the table for the numeric limits. Each row
// names the installation value, the default, the owner's override and the
// expected effective value. The effective value is never above the install.
func TestResolveDefaultPrecedence(t *testing.T) {
	install := config.CallPolicy{UserMaxConcurrentCalls: 10, UserMaxCallsPerHour: 100, MaxCallDurationSeconds: 600}
	cases := []struct {
		name     string
		defaults storage.UserCallPolicy
		user     storage.UserCallPolicy
		conc     int
		perHour  int
		dur      int
	}{
		{"no default, no override inherits install", storage.UserCallPolicy{}, storage.UserCallPolicy{}, 10, 100, 600},
		{"default tighter than install applies", storage.UserCallPolicy{MaxConcurrentCalls: i64(2), MaxCallsPerHour: i64(5), MaxDurationSeconds: i64(60)}, storage.UserCallPolicy{}, 2, 5, 60},
		{"default looser than install is capped", storage.UserCallPolicy{MaxConcurrentCalls: i64(50), MaxCallsPerHour: i64(9999), MaxDurationSeconds: i64(7200)}, storage.UserCallPolicy{}, 10, 100, 600},
		{"user override beats default", storage.UserCallPolicy{MaxDurationSeconds: i64(60)}, storage.UserCallPolicy{MaxDurationSeconds: i64(120)}, 10, 100, 120},
		{"user override tighter than default wins", storage.UserCallPolicy{MaxConcurrentCalls: i64(5)}, storage.UserCallPolicy{MaxConcurrentCalls: i64(1)}, 1, 100, 600},
		// The owner's 99 beats the default 3, and the install cap of 10 then applies.
		{"user override looser than default still capped by install", storage.UserCallPolicy{MaxConcurrentCalls: i64(3)}, storage.UserCallPolicy{MaxConcurrentCalls: i64(99)}, 10, 100, 600},
		// A zero override is set, so the default 4 is not used. Zero means no
		// limit in minPositive, so the install value 10 stands.
		{"explicit zero override is set, not inherited", storage.UserCallPolicy{MaxConcurrentCalls: i64(4)}, storage.UserCallPolicy{MaxConcurrentCalls: i64(0)}, 10, 100, 600},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := Resolve(install, tc.defaults, tc.user)
			if e.MaxConcurrentCalls != tc.conc || e.MaxCallsPerHour != tc.perHour || e.MaxDurationSeconds != tc.dur {
				t.Fatalf("got conc=%d perHour=%d dur=%d, want %d %d %d",
					e.MaxConcurrentCalls, e.MaxCallsPerHour, e.MaxDurationSeconds, tc.conc, tc.perHour, tc.dur)
			}
		})
	}
}

// TestResolveDefaultDurationFallsBackToSchemaMax: with no installation duration
// and a default, the default is the limit; with neither, the schema maximum.
func TestResolveDefaultDurationFallsBackToSchemaMax(t *testing.T) {
	e := Resolve(config.CallPolicy{}, storage.UserCallPolicy{MaxDurationSeconds: i64(90)}, storage.UserCallPolicy{})
	if e.MaxDurationSeconds != 90 {
		t.Fatalf("duration = %d, want the default 90", e.MaxDurationSeconds)
	}
	e = Resolve(config.CallPolicy{}, storage.UserCallPolicy{}, storage.UserCallPolicy{})
	if e.MaxDurationSeconds != SchemaMaxDurationSeconds {
		t.Fatalf("duration = %d, want schema max", e.MaxDurationSeconds)
	}
}

// TestResolveDefaultCostIsCappedByInstall: a default cost tighter than the
// installation wins; a looser default cannot exceed the installation cost; and
// a default alone sets a cost when the installation sets none.
func TestResolveDefaultCostIsCappedByInstall(t *testing.T) {
	install := config.CallPolicy{MaxCallCostMicros: i64(2_000_000)}

	e := Resolve(install, storage.UserCallPolicy{MaxCostMicros: i64(500_000)}, storage.UserCallPolicy{})
	if e.MaxCostMicros == nil || *e.MaxCostMicros != 500_000 {
		t.Fatalf("tighter default cost = %v, want 500000", e.MaxCostMicros)
	}
	e = Resolve(install, storage.UserCallPolicy{MaxCostMicros: i64(9_000_000)}, storage.UserCallPolicy{})
	if e.MaxCostMicros == nil || *e.MaxCostMicros != 2_000_000 {
		t.Fatalf("looser default cost = %v, want the install cap 2000000", e.MaxCostMicros)
	}
	e = Resolve(install, storage.UserCallPolicy{MaxCostMicros: i64(500_000)}, storage.UserCallPolicy{MaxCostMicros: i64(100)})
	if e.MaxCostMicros == nil || *e.MaxCostMicros != 100 {
		t.Fatalf("user cost over default = %v, want 100", e.MaxCostMicros)
	}
	e = Resolve(config.CallPolicy{}, storage.UserCallPolicy{MaxCostMicros: i64(300)}, storage.UserCallPolicy{})
	if e.MaxCostMicros == nil || *e.MaxCostMicros != 300 {
		t.Fatalf("default-only cost = %v, want 300", e.MaxCostMicros)
	}
}

// TestResolveDefaultAllowGroupSelection: the owner's allow list replaces the
// default's, the default applies only without an owner list, and the install
// group always stays. Each non-empty group is a separate requirement.
func TestResolveDefaultAllowGroupSelection(t *testing.T) {
	install := config.CallPolicy{AllowPrefixes: []string{"+1"}}

	groups := func(e Effective) int { return len(e.AllowGroups) }

	// Default allow only: install group plus the default group.
	e := Resolve(install, storage.UserCallPolicy{AllowPrefixes: []string{"+1415"}}, storage.UserCallPolicy{})
	if groups(e) != 2 {
		t.Fatalf("groups = %d, want 2 (install + default)", groups(e))
	}
	if CheckDestination(e, "+14155550111") != "" {
		t.Fatal("+1415 should pass install +1 and default +1415")
	}
	if CheckDestination(e, "+12125550111") != ReasonDestinationNotAllowed {
		t.Fatal("+1212 is outside the default +1415 group")
	}

	// Owner allow overrides the default: the default +1415 no longer applies.
	e = Resolve(install, storage.UserCallPolicy{AllowPrefixes: []string{"+1415"}}, storage.UserCallPolicy{AllowPrefixes: []string{"+1212"}})
	if groups(e) != 2 {
		t.Fatalf("groups = %d, want 2 (install + owner)", groups(e))
	}
	if CheckDestination(e, "+14155550111") != ReasonDestinationNotAllowed {
		t.Fatal("owner list +1212 must replace the default +1415")
	}
	if CheckDestination(e, "+12125550111") != "" {
		t.Fatal("+1212 should pass install +1 and owner +1212")
	}

	// No installation allow: the single default group is the only requirement.
	e = Resolve(config.CallPolicy{}, storage.UserCallPolicy{AllowPrefixes: []string{"+44"}}, storage.UserCallPolicy{})
	if groups(e) != 1 || CheckDestination(e, "+14155550111") != ReasonDestinationNotAllowed {
		t.Fatalf("default-only allow group = %+v", e.AllowGroups)
	}
}

// TestResolveDefaultDenyIsUnion: deny prefixes from the installation, the
// defaults and the owner all apply, and deny still wins over allow.
func TestResolveDefaultDenyIsUnion(t *testing.T) {
	install := config.CallPolicy{DenyPrefixes: []string{"+1900"}, AllowPrefixes: []string{"+1"}}
	e := Resolve(install, storage.UserCallPolicy{DenyPrefixes: []string{"+1800"}}, storage.UserCallPolicy{DenyPrefixes: []string{"+1700"}})
	if len(e.DenyPrefixes) != 3 {
		t.Fatalf("deny union = %v, want 3 entries", e.DenyPrefixes)
	}
	for _, to := range []string{"+19005550111", "+18005550111", "+17005550111"} {
		if CheckDestination(e, to) != ReasonDestinationDenied {
			t.Fatalf("%s should be denied by the union", to)
		}
	}
	if CheckDestination(e, "+12125550111") != "" {
		t.Fatal("+1212 is not denied and should pass the +1 allow")
	}
}

// TestResolveDefaultsDoNotLoosenInstallationDeny: a default cannot remove an
// installation deny. The deny list is only ever added to.
func TestResolveDefaultsDoNotLoosenInstallationDeny(t *testing.T) {
	install := config.CallPolicy{DenyPrefixes: []string{"+1900"}}
	e := Resolve(install, storage.UserCallPolicy{AllowPrefixes: []string{"+1900"}}, storage.UserCallPolicy{})
	if CheckDestination(e, "+19005550111") != ReasonDestinationDenied {
		t.Fatal("a default allow must not reopen an installation deny")
	}
}

// TestResolveDoesNotAliasInputs: changing the returned slices must not change
// the caller's defaults or install values.
func TestResolveDoesNotAliasInputs(t *testing.T) {
	install := config.CallPolicy{AllowPrefixes: []string{"+1"}}
	defaults := storage.UserCallPolicy{AllowPrefixes: []string{"+1415"}, DenyPrefixes: []string{"+1900"}}
	e := Resolve(install, defaults, storage.UserCallPolicy{})
	e.AllowGroups[0][0] = "+99"
	e.DenyPrefixes[0] = "+98"
	if install.AllowPrefixes[0] != "+1" || defaults.DenyPrefixes[0] != "+1900" || defaults.AllowPrefixes[0] != "+1415" {
		t.Fatal("Resolve aliased an input slice")
	}
}
