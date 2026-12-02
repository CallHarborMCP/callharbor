package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// CallPolicyDefaultsKey is the settings key that holds the installation-wide
// default call guardrails, as JSON in the UserCallPolicy shape.
const CallPolicyDefaultsKey = "call_policy.user_defaults"

// callPolicyDefaultsJSON is the stored form. The numeric and prefix fields are
// the same as UserCallPolicy; UserID is not stored because the defaults belong
// to no user.
type callPolicyDefaultsJSON struct {
	MaxConcurrentCalls *int64   `json:"max_concurrent_calls,omitempty"`
	MaxCallsPerHour    *int64   `json:"max_calls_per_hour,omitempty"`
	MaxDurationSeconds *int64   `json:"max_duration_seconds,omitempty"`
	MaxCostMicros      *int64   `json:"max_cost_micros,omitempty"`
	AllowPrefixes      []string `json:"allow_prefixes"`
	DenyPrefixes       []string `json:"deny_prefixes"`
	UpdatedBy          string   `json:"updated_by,omitempty"`
}

// GetCallPolicyDefaults returns the stored global defaults. With no stored row
// the result is the zero value, where every limit inherits the installation
// value. UpdatedAt is the settings row's updated_at; UpdatedBy is inside the
// JSON. UserID is always empty.
func (s *Store) GetCallPolicyDefaults(ctx context.Context) (UserCallPolicy, error) {
	var raw string
	var updatedAt string
	err := s.db.QueryRowContext(ctx,
		"SELECT value, updated_at FROM settings WHERE key = ?", CallPolicyDefaultsKey).Scan(&raw, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return UserCallPolicy{}, nil
	}
	if err != nil {
		return UserCallPolicy{}, fmt.Errorf("read call policy defaults: %w", err)
	}
	var j callPolicyDefaultsJSON
	if err := json.Unmarshal([]byte(raw), &j); err != nil {
		return UserCallPolicy{}, fmt.Errorf("decode call policy defaults: %w", err)
	}
	return UserCallPolicy{
		MaxConcurrentCalls: j.MaxConcurrentCalls,
		MaxCallsPerHour:    j.MaxCallsPerHour,
		MaxDurationSeconds: j.MaxDurationSeconds,
		MaxCostMicros:      j.MaxCostMicros,
		AllowPrefixes:      j.AllowPrefixes,
		DenyPrefixes:       j.DenyPrefixes,
		UpdatedAt:          updatedAt,
		UpdatedBy:          j.UpdatedBy,
	}, nil
}

// UpsertCallPolicyDefaults replaces the stored defaults and writes the audit
// event in one transaction, so a change is never stored without its record.
// p.UpdatedAt and p.UpdatedBy are written as given.
func (s *Store) UpsertCallPolicyDefaults(ctx context.Context, p UserCallPolicy, audit AuditEvent) error {
	raw, err := json.Marshal(callPolicyDefaultsJSON{
		MaxConcurrentCalls: p.MaxConcurrentCalls,
		MaxCallsPerHour:    p.MaxCallsPerHour,
		MaxDurationSeconds: p.MaxDurationSeconds,
		MaxCostMicros:      p.MaxCostMicros,
		AllowPrefixes:      nonNilStrings(p.AllowPrefixes),
		DenyPrefixes:       nonNilStrings(p.DenyPrefixes),
		UpdatedBy:          p.UpdatedBy,
	})
	if err != nil {
		return fmt.Errorf("encode call policy defaults: %w", err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin call policy defaults: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		CallPolicyDefaultsKey, string(raw), p.UpdatedAt); err != nil {
		return fmt.Errorf("upsert call policy defaults: %w", err)
	}
	if err := insertAudit(ctx, tx, audit); err != nil {
		return fmt.Errorf("audit call policy defaults: %w", err)
	}
	return tx.Commit()
}
