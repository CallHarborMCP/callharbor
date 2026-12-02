package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/CallHarborMCP/callharbor/internal/callpolicy"
	"github.com/CallHarborMCP/callharbor/internal/config"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// Audit vocabulary for the global call guardrail defaults.
const (
	callPolicyDefaultsUpdateAction = "call_policy_defaults.update"
	callPolicyDefaultsReadAction   = "call_policy_defaults.read"
	callPolicyDefaultsResource     = "call_policy_defaults"
)

// CallPolicyDefaultsView is the administrator's view of the global default
// guardrails. Defaults apply to every user without an override. Installation
// is the environment policy that caps them, so the administrator can see the
// ceiling a default cannot exceed.
type CallPolicyDefaultsView struct {
	Defaults     UserCallPolicyInput    `json:"defaults"`
	Installation InstallationPolicyView `json:"installation"`
	UpdatedAt    string                 `json:"updated_at,omitempty"`
	UpdatedBy    string                 `json:"updated_by,omitempty"`
}

// InstallationPolicyView is the installation-wide policy from the environment.
// It is the cap for every default and override. Money is a decimal string.
type InstallationPolicyView struct {
	MaxConcurrentCallsTotal int      `json:"max_concurrent_calls_total"`
	UserMaxConcurrentCalls  int      `json:"user_max_concurrent_calls"`
	UserMaxCallsPerHour     int      `json:"user_max_calls_per_hour"`
	MaxDurationSeconds      int      `json:"max_duration_seconds"`
	MaxCostAmount           *string  `json:"max_cost_amount"`
	CostCurrency            string   `json:"cost_currency,omitempty"`
	EstimateRatePerMinute   *string  `json:"estimate_rate_per_minute"`
	AllowPrefixes           []string `json:"allow_prefixes"`
	DenyPrefixes            []string `json:"deny_prefixes"`
	RingTimeoutSeconds      int      `json:"ring_timeout_seconds"`
}

// GetCallPolicyDefaults returns the global defaults to an administrator. A
// non-admin is refused with forbidden and a denied read is audited.
func (s *Service) GetCallPolicyDefaults(ctx context.Context, actor Actor) (CallPolicyDefaultsView, error) {
	if err := actor.Require(ScopeRead); err != nil {
		return CallPolicyDefaultsView{}, err
	}
	if !actor.Admin {
		s.auditDefaults(ctx, actor, callPolicyDefaultsReadAction, "denied")
		return CallPolicyDefaultsView{}, newError(CodeForbidden, "administrator role required")
	}
	return s.defaultsView(ctx)
}

// PutCallPolicyDefaults stores the global defaults. The field checks are the
// same ones the per-user override uses. The write and its audit event share one
// transaction, so an unaudited change is never stored. A refusal is audited as
// denied.
func (s *Service) PutCallPolicyDefaults(ctx context.Context, actor Actor, in UserCallPolicyInput) (CallPolicyDefaultsView, error) {
	if err := actor.Require(ScopeRead); err != nil {
		return CallPolicyDefaultsView{}, err
	}
	if !actor.Admin {
		s.auditDefaults(ctx, actor, callPolicyDefaultsUpdateAction, "denied")
		return CallPolicyDefaultsView{}, newError(CodeForbidden, "administrator role required")
	}
	if s.policies == nil {
		return CallPolicyDefaultsView{}, internal(errors.New("user call policy store not configured"))
	}
	p, err := policyFromInput(in)
	if err != nil {
		s.auditDefaults(ctx, actor, callPolicyDefaultsUpdateAction, "denied")
		return CallPolicyDefaultsView{}, err
	}
	p.UpdatedAt = s.now().UTC().Format("2006-01-02T15:04:05.000Z")
	p.UpdatedBy = actor.UserID
	if err := s.policies.UpsertCallPolicyDefaults(ctx, p, s.defaultsAudit(actor, callPolicyDefaultsUpdateAction, "success")); err != nil {
		return CallPolicyDefaultsView{}, internal(fmt.Errorf("store call policy defaults: %w", err))
	}
	return s.defaultsView(ctx)
}

// RefuseCallPolicyDefaultsWrite handles a defaults write the transport refused
// before the service ran, such as a malformed body. It audits the refusal as
// denied and returns the error for the caller.
func (s *Service) RefuseCallPolicyDefaultsWrite(ctx context.Context, actor Actor, refusal *Error) error {
	s.auditDefaults(ctx, actor, callPolicyDefaultsUpdateAction, "denied")
	return refusalFor(actor, refusal)
}

// defaultsView reads the stored defaults and the installation policy and
// renders them for the API.
func (s *Service) defaultsView(ctx context.Context) (CallPolicyDefaultsView, error) {
	if s.policies == nil {
		return CallPolicyDefaultsView{}, internal(errors.New("user call policy store not configured"))
	}
	stored, err := s.policies.GetCallPolicyDefaults(ctx)
	if err != nil {
		return CallPolicyDefaultsView{}, internal(fmt.Errorf("read call policy defaults: %w", err))
	}
	view := CallPolicyDefaultsView{
		Defaults: UserCallPolicyInput{
			MaxConcurrentCalls: stored.MaxConcurrentCalls,
			MaxCallsPerHour:    stored.MaxCallsPerHour,
			MaxDurationSeconds: stored.MaxDurationSeconds,
			AllowPrefixes:      nonNilPrefixes(stored.AllowPrefixes),
			DenyPrefixes:       nonNilPrefixes(stored.DenyPrefixes),
		},
		Installation: installationView(s.policyInstall),
		UpdatedAt:    stored.UpdatedAt,
		UpdatedBy:    stored.UpdatedBy,
	}
	if stored.MaxCostMicros != nil {
		amount := config.FormatMicros(*stored.MaxCostMicros)
		view.Defaults.MaxCostAmount = &amount
	}
	return view, nil
}

// installationView renders the environment policy. It is the effective policy
// with no overrides and no defaults, so the ceiling is computed by the same
// resolver that caps every real call.
func installationView(install config.CallPolicy) InstallationPolicyView {
	e := callpolicy.Resolve(install, storage.UserCallPolicy{}, storage.UserCallPolicy{})
	v := effectiveView(e)
	return InstallationPolicyView{
		MaxConcurrentCallsTotal: e.GlobalMaxConcurrent,
		UserMaxConcurrentCalls:  v.MaxConcurrentCalls,
		UserMaxCallsPerHour:     v.MaxCallsPerHour,
		MaxDurationSeconds:      v.MaxDurationSeconds,
		MaxCostAmount:           v.MaxCostAmount,
		CostCurrency:            v.CostCurrency,
		EstimateRatePerMinute:   v.EstimateRatePerMinute,
		AllowPrefixes:           v.AllowPrefixes,
		DenyPrefixes:            v.DenyPrefixes,
		RingTimeoutSeconds:      install.RingTimeoutSeconds,
	}
}

// defaultsAudit builds the audit event for a defaults write or refusal. The
// detail carries only the outcome, as the per-user policy audit does.
func (s *Service) defaultsAudit(actor Actor, action, outcome string) storage.AuditEvent {
	detail, _ := json.Marshal(map[string]string{"outcome": outcome})
	return storage.AuditEvent{
		OccurredAt:   s.now().UTC().Format("2006-01-02T15:04:05.000Z"),
		ActorUserID:  actor.UserID,
		ActorRole:    roleOf(actor),
		Action:       action,
		ResourceType: callPolicyDefaultsResource,
		ResourceID:   storage.CallPolicyDefaultsKey,
		Outcome:      outcome,
		DetailJSON:   string(detail),
	}
}

// auditDefaults records a refusal. It is best effort, like auditPolicy, because
// the refusal itself is already decided.
func (s *Service) auditDefaults(ctx context.Context, actor Actor, action, outcome string) {
	if s.policies == nil {
		return
	}
	_ = s.policies.InsertAudit(ctx, s.defaultsAudit(actor, action, outcome))
}
