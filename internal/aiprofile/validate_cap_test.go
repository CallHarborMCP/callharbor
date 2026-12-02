package aiprofile

import (
	"fmt"
	"testing"
)

// TestProfileValidateInstallationCap: validations are capped across the whole
// installation, not per owner. Eight owners may validate at once; a ninth is
// refused with 429 rate_limited until one run finishes.
func TestProfileValidateInstallationCap(t *testing.T) {
	s := newInflightSet()
	var releases []func()
	for i := 0; i < maxInstallationValidations; i++ {
		release, ok := s.acquire(fmt.Sprintf("owner-%d", i))
		if !ok {
			t.Fatalf("validation %d refused below the cap", i+1)
		}
		releases = append(releases, release)
	}
	if _, ok := s.acquire("owner-ninth"); ok {
		t.Fatal("ninth concurrent validation across owners was admitted")
	}
	releases[0]()
	release, ok := s.acquire("owner-ninth")
	if !ok {
		t.Fatal("slot not freed when one installation-wide validation finished")
	}
	release()
	for _, r := range releases[1:] {
		r()
	}
}
