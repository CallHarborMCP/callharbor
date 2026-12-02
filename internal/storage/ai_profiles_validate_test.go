package storage

import (
	"errors"
	"strings"
	"testing"
)

// TestValidateAIProfileFieldLengths mirrors the 0001 column limits. A value
// outside them must return ErrInvalidAIProfile, so the API answers 400
// invalid_input. Before this check the database CHECK failed and the request
// returned 500.
func TestValidateAIProfileFieldLengths(t *testing.T) {
	long := func(n int) string { return strings.Repeat("x", n) }
	base := func() AIProfile {
		return aiProfile("ok", "alice", "live_ws", "wss://ai.example.test/live")
	}
	cases := []struct {
		name   string
		mutate func(*AIProfile)
		valid  bool
	}{
		{"name blank", func(p *AIProfile) { p.Name = "" }, false},
		{"name whitespace only", func(p *AIProfile) { p.Name = "   " }, false},
		{"name 128 bytes", func(p *AIProfile) { p.Name = long(128) }, true},
		{"name 129 bytes", func(p *AIProfile) { p.Name = long(129) }, false},
		{"model 256 bytes", func(p *AIProfile) { p.Model = long(256) }, true},
		{"model 257 bytes", func(p *AIProfile) { p.Model = long(257) }, false},
		{"voice 128 bytes", func(p *AIProfile) { p.Voice = long(128) }, true},
		{"voice 129 bytes", func(p *AIProfile) { p.Voice = long(129) }, false},
		{"endpoint 2048 bytes", func(p *AIProfile) {
			p.EndpointURL = "wss://ai.example.test/" + long(2048-len("wss://ai.example.test/"))
		}, true},
		{"endpoint 2049 bytes", func(p *AIProfile) {
			p.EndpointURL = "wss://ai.example.test/" + long(2049-len("wss://ai.example.test/"))
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := base()
			tc.mutate(&p)
			err := ValidateAIProfile(p)
			if tc.valid && err != nil {
				t.Fatalf("valid profile rejected: %v", err)
			}
			if !tc.valid {
				if err == nil {
					t.Fatal("invalid profile accepted")
				}
				if !errors.Is(err, ErrInvalidAIProfile) {
					t.Fatalf("error = %v, want ErrInvalidAIProfile", err)
				}
			}
		})
	}
}

// TestCreateAIProfileRejectsOversizeFieldsBeforeDatabase checks that the
// storage write returns ErrInvalidAIProfile rather than the raw CHECK failure,
// so the caller never sees a database error for a length problem.
func TestCreateAIProfileRejectsOversizeFieldsBeforeDatabase(t *testing.T) {
	s := openMigrated(t, t.TempDir()+"/len.db")
	seedProfiles(t, s)
	p := aiProfile("long-name", "alice", "live_ws", "wss://ai.example.test/live")
	p.Name = strings.Repeat("n", 129)
	err := s.CreateAIProfile(t.Context(), p)
	if !errors.Is(err, ErrInvalidAIProfile) {
		t.Fatalf("oversize name = %v, want ErrInvalidAIProfile", err)
	}
}
