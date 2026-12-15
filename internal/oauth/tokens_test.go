package oauth

import (
	"strings"
	"testing"
)

func TestNewOpaqueHasPrefixAndEntropy(t *testing.T) {
	a, err := newOpaque(prefixCode)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := newOpaque(prefixCode)
	if !strings.HasPrefix(a, prefixCode) || a == b || len(a) < 40 {
		t.Fatalf("opaque tokens weak or unprefixed: %q %q", a, b)
	}
}
