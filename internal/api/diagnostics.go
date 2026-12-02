package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/retention"
	"github.com/CallHarborMCP/callharbor/internal/service"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// DiagnosticsDeps are the sources the admin diagnostics view reads. The app
// passes them in. Nothing here is a secret or a filesystem path.
type DiagnosticsDeps struct {
	// Version is the build version the binary reports.
	Version string
	// StartedAt is the process start time. Uptime is measured from it.
	StartedAt time.Time
	// Now is the clock. Tests replace it. nil means time.Now.
	Now func() time.Time
	// SchemaVersion reports the newest applied migration.
	SchemaVersion func(ctx context.Context) (int, error)
	// CallsEnabled reports whether outbound calls are accepting requests.
	CallsEnabled bool
	// MasterKeyLoaded reports whether the secrets master key is configured.
	MasterKeyLoaded bool
	// OIDCProviderCount is the number of configured OIDC providers.
	OIDCProviderCount int
	// AIPrivateNetworks are the operator's allowed private AI endpoint prefixes,
	// as text.
	AIPrivateNetworks []string
	// Sizes measures the database and recordings tree. It is the same
	// measurement GET /api/v1/storage uses.
	Sizes *StorageDeps
	// LastSweep returns the last completed retention pass, if any.
	LastSweep func() (retention.Summary, bool)
}

// WithDiagnostics attaches the diagnostics sources. Without them
// GET /api/v1/admin/diagnostics answers an internal error.
func (h *Handler) WithDiagnostics(d DiagnosticsDeps) *Handler {
	h.diagnostics = &d
	return h
}

type diagnosticsUsers struct {
	Total        int `json:"total"`
	Active       int `json:"active"`
	AdminsActive int `json:"admins_active"`
}

type diagnosticsLast24h struct {
	Total          int                    `json:"total"`
	Failed         int                    `json:"failed"`
	FailureReasons []diagnosticsReasonRow `json:"failure_reasons"`
}

type diagnosticsReasonRow struct {
	Reason string `json:"reason"`
	Count  int    `json:"count"`
}

type diagnosticsCalls struct {
	ByStatus map[string]int     `json:"by_status"`
	Active   int                `json:"active"`
	Last24h  diagnosticsLast24h `json:"last_24h"`
}

type diagnosticsConnectivity struct {
	Verified int `json:"verified"`
	Failed   int `json:"failed"`
	Unknown  int `json:"unknown"`
}

type diagnosticsStorage struct {
	DatabaseBytes   int64 `json:"database_bytes"`
	RecordingsBytes int64 `json:"recordings_bytes"`
}

// diagnosticsView is the GET /api/v1/admin/diagnostics body. It carries counts,
// versions and states only.
type diagnosticsView struct {
	Version           string                  `json:"version"`
	StartedAt         string                  `json:"started_at"`
	UptimeSeconds     int64                   `json:"uptime_seconds"`
	SchemaVersion     int                     `json:"schema_version"`
	CallsEnabled      bool                    `json:"calls_enabled"`
	MasterKeyLoaded   bool                    `json:"master_key_loaded"`
	OIDCProviderCount int                     `json:"oidc_provider_count"`
	AIPrivateNetworks []string                `json:"ai_private_networks"`
	Users             diagnosticsUsers        `json:"users"`
	Calls             diagnosticsCalls        `json:"calls"`
	TelephonyProfiles diagnosticsConnectivity `json:"telephony_profiles"`
	AIProfiles        diagnosticsConnectivity `json:"ai_profiles"`
	Storage           diagnosticsStorage      `json:"storage"`
	Retention         diagnosticsRetention    `json:"retention"`
}

// diagnosticsRetention is the retention block. LastSweep is the last completed
// pass, or null before the first one finishes.
type diagnosticsRetention struct {
	LastSweep *retention.Summary `json:"last_sweep"`
}

// getDiagnostics serves GET /api/v1/admin/diagnostics to an administrator. A
// non-admin session gets 403 and a denied audit row. Anonymous gets 401. A
// successful read writes no audit row.
func (h *Handler) getDiagnostics(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.adminActor(w, r, false)
	if !ok {
		return
	}
	if h.diagnostics == nil {
		h.fail(w, service.InternalWithCause(errors.New("diagnostics view is not configured")))
		return
	}
	snap, err := h.svc.DiagnosticsSnapshot(r.Context(), actor)
	if err != nil {
		h.fail(w, err)
		return
	}
	view, err := h.diagnostics.view(r.Context(), snap)
	if err != nil {
		h.fail(w, service.InternalWithCause(err))
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// view renders the snapshot into the response body. Process facts come from
// DiagnosticsDeps and sizes come from the shared storage measurement.
func (d *DiagnosticsDeps) view(ctx context.Context, snap storage.DiagnosticsSnapshot) (diagnosticsView, error) {
	now := time.Now()
	if d.Now != nil {
		now = d.Now()
	}
	if d.Sizes == nil || d.SchemaVersion == nil {
		return diagnosticsView{}, errors.New("diagnostics sources are not configured")
	}
	schema, err := d.SchemaVersion(ctx)
	if err != nil {
		return diagnosticsView{}, err
	}
	sizes, err := d.Sizes.measure()
	if err != nil {
		return diagnosticsView{}, err
	}
	reasons := make([]diagnosticsReasonRow, 0, len(snap.RecentCalls.FailureReasons))
	for _, r := range snap.RecentCalls.FailureReasons {
		reasons = append(reasons, diagnosticsReasonRow{Reason: r.Reason, Count: r.Count})
	}
	nets := d.AIPrivateNetworks
	if nets == nil {
		nets = []string{}
	}
	out := diagnosticsView{
		Version:           d.Version,
		StartedAt:         d.StartedAt.UTC().Format(storageTimeLayoutAPI),
		UptimeSeconds:     int64(now.Sub(d.StartedAt).Seconds()),
		SchemaVersion:     schema,
		CallsEnabled:      d.CallsEnabled,
		MasterKeyLoaded:   d.MasterKeyLoaded,
		OIDCProviderCount: d.OIDCProviderCount,
		AIPrivateNetworks: nets,
		Users: diagnosticsUsers{
			Total:        snap.Users.Total,
			Active:       snap.Users.Active,
			AdminsActive: snap.Users.AdminsActive,
		},
		Calls: diagnosticsCalls{
			ByStatus: snap.CallsByStatus,
			Active:   snap.CallsActive,
			Last24h: diagnosticsLast24h{
				Total:          snap.RecentCalls.Total,
				Failed:         snap.RecentCalls.Failed,
				FailureReasons: reasons,
			},
		},
		TelephonyProfiles: diagnosticsConnectivity(snap.TelephonyProfiles),
		AIProfiles:        diagnosticsConnectivity(snap.AIProfiles),
		Storage: diagnosticsStorage{
			DatabaseBytes:   sizes.DatabaseBytes,
			RecordingsBytes: sizes.RecordingsBytes,
		},
	}
	if d.LastSweep != nil {
		if last, ok := d.LastSweep(); ok {
			out.Retention.LastSweep = &last
		}
	}
	return out, nil
}

// storageTimeLayoutAPI is the fixed-width UTC layout the API uses for instants.
const storageTimeLayoutAPI = "2006-01-02T15:04:05.000Z"
