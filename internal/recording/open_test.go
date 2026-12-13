package recording

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestPathRejectsUnsafeIDs: owner and recording ids become path components, so
// anything outside the id alphabet (separators, dot segments, percent escapes,
// NUL, empty, over 64 characters) must be refused and no path returned.
func TestPathRejectsUnsafeIDs(t *testing.T) {
	bad := []string{
		"", "..", ".", "../x", "x/../y", "a/b", `a\b`, "%2e%2e", "%2e", "a%2fb",
		"a\x00b", "a b", strings.Repeat("a", 65),
	}
	for _, id := range bad {
		if p, err := Path("/data", id, "rec"); err == nil {
			t.Errorf("owner %q accepted, path %q", id, p)
		}
		if p, err := Path("/data", "alice", id); err == nil {
			t.Errorf("recording id %q accepted, path %q", id, p)
		}
	}
}

func TestPathAcceptsIDAlphabetInsideDataDir(t *testing.T) {
	ok := strings.Repeat("a", 64)
	p, err := Path("/data", ok, "rec-1_B")
	if err != nil {
		t.Fatalf("valid ids refused: %v", err)
	}
	want := filepath.Join("/data", "recordings", ok, "rec-1_B.chrec")
	if p != want {
		t.Fatalf("path = %q, want %q", p, want)
	}
}
