-- callharbor:foreign_keys=off
-- Restores the 0014 AI profile foreign key, the composite reference to
-- ai_profiles(id, owner_user_id). The telephony reference stays as 0007 left
-- it. A rollback fails with a foreign key violation while any call uses an AI
-- profile granted to a user other than the call's owner. Such calls must be
-- removed by retention purge before the schema can go back.

CREATE TABLE calls_old (
    id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    owner_user_id TEXT NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    telephony_profile_id TEXT NOT NULL,
    ai_profile_id TEXT NOT NULL,
    idempotency_key TEXT NOT NULL CHECK (length(idempotency_key) BETWEEN 1 AND 128),
    to_number TEXT NOT NULL CHECK (to_number GLOB '+[1-9][0-9]*' AND length(to_number) BETWEEN 8 AND 16),
    status TEXT NOT NULL CHECK (status IN ('queued', 'initiating', 'ringing', 'active', 'ending', 'ended', 'failed')),
    outcome TEXT CHECK (outcome IN ('success', 'partial', 'failed', 'unknown')),
    outcome_reason_code TEXT,
    provider_call_control_id TEXT UNIQUE,
    record_requested INTEGER NOT NULL DEFAULT 0 CHECK (record_requested IN (0, 1)),
    record_effective INTEGER NOT NULL DEFAULT 0 CHECK (record_effective IN (0, 1)),
    max_duration_seconds INTEGER NOT NULL CHECK (max_duration_seconds BETWEEN 1 AND 7200),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    ended_at TEXT,
    cost_status TEXT CHECK (cost_status IS NULL OR cost_status IN ('known', 'estimated', 'unavailable')),
    cost_amount_micros INTEGER CHECK (cost_amount_micros IS NULL OR cost_amount_micros >= 0),
    cost_currency TEXT CHECK (cost_currency IS NULL OR length(cost_currency) = 3),
    provider_cost_status TEXT CHECK (provider_cost_status IS NULL OR provider_cost_status IN ('success', 'error')),
    provider_cost_amount_micros INTEGER CHECK (provider_cost_amount_micros IS NULL OR provider_cost_amount_micros >= 0),
    provider_cost_currency TEXT CHECK (provider_cost_currency IS NULL OR length(provider_cost_currency) = 3),
    provider_cost_event_id TEXT,
    hangup_requested_at TEXT,
    hangup_attempts INTEGER NOT NULL DEFAULT 0 CHECK (hangup_attempts >= 0),
    outcome_reason_codes TEXT CHECK (outcome_reason_codes IS NULL OR (json_valid(outcome_reason_codes) AND json_type(outcome_reason_codes) = 'array')),
    outcome_evidence TEXT CHECK (outcome_evidence IS NULL OR (json_valid(outcome_evidence) AND json_type(outcome_evidence) = 'array')),
    outcome_source TEXT CHECK (outcome_source IS NULL OR outcome_source IN ('technical', 'voice_session')),
    outcome_assessed_at TEXT,
    UNIQUE (id, owner_user_id),
    UNIQUE (owner_user_id, idempotency_key),
    CHECK (record_effective = 0 OR record_requested = 1),
    CHECK ((status IN ('ended', 'failed')) = (ended_at IS NOT NULL)),
    CHECK (outcome IS NULL OR status IN ('ended', 'failed')),
    FOREIGN KEY (telephony_profile_id) REFERENCES telephony_profiles (id) ON DELETE RESTRICT,
    FOREIGN KEY (ai_profile_id, owner_user_id) REFERENCES ai_profiles (id, owner_user_id) ON DELETE RESTRICT
);

INSERT INTO calls_old (
    id, owner_user_id, telephony_profile_id, ai_profile_id, idempotency_key, to_number,
    status, outcome, outcome_reason_code, provider_call_control_id, record_requested,
    record_effective, max_duration_seconds, created_at, updated_at, ended_at,
    cost_status, cost_amount_micros, cost_currency,
    provider_cost_status, provider_cost_amount_micros, provider_cost_currency, provider_cost_event_id,
    hangup_requested_at, hangup_attempts,
    outcome_reason_codes, outcome_evidence, outcome_source, outcome_assessed_at
)
SELECT
    id, owner_user_id, telephony_profile_id, ai_profile_id, idempotency_key, to_number,
    status, outcome, outcome_reason_code, provider_call_control_id, record_requested,
    record_effective, max_duration_seconds, created_at, updated_at, ended_at,
    cost_status, cost_amount_micros, cost_currency,
    provider_cost_status, provider_cost_amount_micros, provider_cost_currency, provider_cost_event_id,
    hangup_requested_at, hangup_attempts,
    outcome_reason_codes, outcome_evidence, outcome_source, outcome_assessed_at
FROM calls;

DROP TABLE calls;
ALTER TABLE calls_old RENAME TO calls;

CREATE INDEX calls_owner_created_idx ON calls (owner_user_id, created_at DESC);
CREATE INDEX calls_owner_status_idx ON calls (owner_user_id, status);
CREATE INDEX calls_outcome_pending_idx ON calls (ended_at, id) WHERE outcome IS NULL;

CREATE TRIGGER calls_guarded_delete
BEFORE DELETE ON calls
WHEN NOT EXISTS (SELECT 1 FROM retention_purge_markers WHERE scope = 'call' AND key = OLD.id)
BEGIN
    SELECT RAISE(ABORT, 'calls may only be deleted by retention purge');
END;

CREATE TRIGGER calls_telephony_access_insert
BEFORE INSERT ON calls
WHEN NOT EXISTS (SELECT 1 FROM telephony_profiles p WHERE p.id = NEW.telephony_profile_id AND p.owner_user_id = NEW.owner_user_id)
    AND NOT EXISTS (SELECT 1 FROM telephony_profile_grants g WHERE g.profile_id = NEW.telephony_profile_id AND g.grantee_user_id = NEW.owner_user_id)
BEGIN
    SELECT RAISE(ABORT, 'call telephony profile is not owned or granted to the call owner');
END;

CREATE TRIGGER calls_telephony_access_update
BEFORE UPDATE OF telephony_profile_id, owner_user_id ON calls
WHEN NOT EXISTS (SELECT 1 FROM telephony_profiles p WHERE p.id = NEW.telephony_profile_id AND p.owner_user_id = NEW.owner_user_id)
    AND NOT EXISTS (SELECT 1 FROM telephony_profile_grants g WHERE g.profile_id = NEW.telephony_profile_id AND g.grantee_user_id = NEW.owner_user_id)
BEGIN
    SELECT RAISE(ABORT, 'call telephony profile is not owned or granted to the call owner');
END;

CREATE TRIGGER calls_task_outcome_consistent_insert
BEFORE INSERT ON calls
WHEN ((NEW.outcome IS NULL) <> (NEW.outcome_reason_codes IS NULL))
    OR ((NEW.outcome IS NULL) <> (NEW.outcome_evidence IS NULL))
    OR ((NEW.outcome IS NULL) <> (NEW.outcome_source IS NULL))
    OR ((NEW.outcome IS NULL) <> (NEW.outcome_assessed_at IS NULL))
BEGIN
    SELECT RAISE(ABORT, 'task outcome fields must be set together');
END;

CREATE TRIGGER calls_task_outcome_consistent_update
BEFORE UPDATE OF outcome, outcome_reason_codes, outcome_evidence, outcome_source, outcome_assessed_at ON calls
WHEN ((NEW.outcome IS NULL) <> (NEW.outcome_reason_codes IS NULL))
    OR ((NEW.outcome IS NULL) <> (NEW.outcome_evidence IS NULL))
    OR ((NEW.outcome IS NULL) <> (NEW.outcome_source IS NULL))
    OR ((NEW.outcome IS NULL) <> (NEW.outcome_assessed_at IS NULL))
BEGIN
    SELECT RAISE(ABORT, 'task outcome fields must be set together');
END;

CREATE TRIGGER calls_task_outcome_write_once
BEFORE UPDATE OF outcome, outcome_reason_codes, outcome_evidence, outcome_source, outcome_assessed_at ON calls
WHEN OLD.outcome IS NOT NULL AND (
    NEW.outcome IS NOT OLD.outcome
    OR NEW.outcome_reason_codes IS NOT OLD.outcome_reason_codes
    OR NEW.outcome_evidence IS NOT OLD.outcome_evidence
    OR NEW.outcome_source IS NOT OLD.outcome_source
    OR NEW.outcome_assessed_at IS NOT OLD.outcome_assessed_at)
BEGIN
    SELECT RAISE(ABORT, 'task outcome is write-once');
END;

DROP INDEX ai_profile_grants_grantee_idx;
DROP TABLE ai_profile_grants;
