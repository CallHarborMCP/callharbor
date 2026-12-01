package aiprofile

import (
	"context"
	"errors"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/aivalidate"
	"github.com/CallHarborMCP/callharbor/internal/realtime"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
	"github.com/CallHarborMCP/callharbor/internal/storage"
	"github.com/CallHarborMCP/callharbor/internal/voicecall"
)

// stubResolver returns one fixed error, so each mapping case is exercised.
type stubResolver struct {
	err  error
	prof realtime.Profile
}

func (s stubResolver) Resolve(context.Context, string, string) (realtime.Profile, error) {
	return s.prof, s.err
}

// TestResolverAdapterMapsErrors: each call-path resolver error becomes the
// validation sentinel the classifier understands. Storage and secrets types
// never leak past the adapter.
func TestResolverAdapterMapsErrors(t *testing.T) {
	cases := []struct {
		name string
		in   error
		want error
	}{
		{"not found", storage.ErrAIProfileNotFound, aivalidate.ErrNotFound},
		{"no key bound", voicecall.ErrNoAPIKey, aivalidate.ErrNoAPIKey},
		{"secret missing", secrets.ErrNotFound, aivalidate.ErrNoAPIKey},
		{"no master key", secrets.ErrNoMasterKey, aivalidate.ErrSecretsUnavailable},
		{"unexpected failure", errors.New("disk gone"), aivalidate.ErrSecretsUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := resolverAdapter{inner: stubResolver{err: tc.in}}.Resolve(context.Background(), "alice", "ai_x")
			if !errors.Is(err, tc.want) {
				t.Fatalf("Resolve error = %v, want %v", err, tc.want)
			}
		})
	}
}

// TestResolverAdapterPassesProfileThrough: a successful resolve returns the
// profile unchanged and no error.
func TestResolverAdapterPassesProfileThrough(t *testing.T) {
	want := realtime.Profile{Model: "m", Voice: "v"}
	got, err := resolverAdapter{inner: stubResolver{prof: want}}.Resolve(context.Background(), "alice", "ai_x")
	if err != nil {
		t.Fatalf("Resolve error = %v", err)
	}
	if got.Model != want.Model || got.Voice != want.Voice {
		t.Fatalf("profile = %+v, want %+v", got, want)
	}
}

// TestProbeForReportsMissingProfile: ProbeFor wires the adapter in, so a profile
// that does not resolve reaches the probe as not_found. The error is returned,
// not turned into a connectivity result.
func TestProbeForReportsMissingProfile(t *testing.T) {
	v := ProbeFor(stubResolver{err: storage.ErrAIProfileNotFound}, realtime.Dialers{})
	if _, err := v.Check(context.Background(), "alice", "ai_x"); !errors.Is(err, aivalidate.ErrNotFound) {
		t.Fatalf("Check error = %v, want ErrNotFound", err)
	}
}
