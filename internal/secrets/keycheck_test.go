package secrets

import (
	"bytes"
	"testing"
)

func TestKeyCheckIsDeterministicAndKeyBound(t *testing.T) {
	a := bytes.Repeat([]byte{0x11}, 32)
	b := bytes.Repeat([]byte{0x22}, 32)

	c1, err := KeyCheck(a)
	if err != nil {
		t.Fatal(err)
	}
	c2, err := KeyCheck(a)
	if err != nil {
		t.Fatal(err)
	}
	if c1 != c2 || len(c1) != 64 {
		t.Fatalf("check not deterministic or wrong length: %q %q", c1, c2)
	}
	cb, err := KeyCheck(b)
	if err != nil {
		t.Fatal(err)
	}
	if cb == c1 {
		t.Fatal("different keys produced the same key check")
	}
}

func TestKeyCheckRejectsWrongLengthKey(t *testing.T) {
	if _, err := KeyCheck(make([]byte, 16)); err == nil {
		t.Fatal("short key accepted")
	}
}

func TestKeyCheckMatches(t *testing.T) {
	key := bytes.Repeat([]byte{0x33}, 32)
	want, err := KeyCheck(key)
	if err != nil {
		t.Fatal(err)
	}
	ok, err := KeyCheckMatches(want, key)
	if err != nil || !ok {
		t.Fatalf("right key: ok=%v err=%v", ok, err)
	}
	ok, err = KeyCheckMatches(want, bytes.Repeat([]byte{0x44}, 32))
	if err != nil || ok {
		t.Fatalf("wrong key: ok=%v err=%v, want false", ok, err)
	}
}
