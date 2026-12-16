package buildinfo

import "testing"

// A stamped version wins; an unstamped test binary falls back to "dev" because its
// module version is "(devel)".
func TestVersionPrefersStampedValueAndFallsBackToDev(t *testing.T) {
	t.Cleanup(func() { version = "" })

	version = ""
	if got := Version(); got != "dev" {
		t.Fatalf("unstamped Version() = %q, want dev", got)
	}
	version = "v1.2.3"
	if got := Version(); got != "v1.2.3" {
		t.Fatalf("stamped Version() = %q, want v1.2.3", got)
	}
}
