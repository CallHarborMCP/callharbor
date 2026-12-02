-- callharbor:foreign_keys=off
-- Owner-granted AI profiles. An administrator who owns an AI profile may grant
-- it to other users, who then place calls with it. The call row is owned by the
-- grantee, so the composite foreign key to ai_profiles(id, owner_user_id) cannot
-- hold those rows. The profile reference becomes a plain reference to
-- ai_profiles(id). Access is checked by the AI profile resolver and by the
-- triggers below before any call row is written. A profile still cannot be
-- deleted while a call references it.
--
-- SQLite cannot alter a foreign key in place, so calls is rebuilt with the
-- procedure from https://www.sqlite.org/lang_altertable.html. The runner turns
-- foreign key enforcement off for this script and verifies with
-- foreign_key_check before commit. Every other constraint, index, and trigger
-- on calls is recreated, including those added by 0007, 0009 and 0010. Child
-- tables keep referencing calls(id, owner_user_id).

-- A grant lets another user place calls with an AI profile. It never exposes
-- the profile's endpoint, headers, instructions or secret references. Only an
-- admin who owns the profile may create, list or remove grants. Deleting the
-- profile removes its grants.
CREATE TABLE ai_profile_grants (
    profile_id TEXT NOT NULL REFERENCES ai_profiles (id) ON DELETE CASCADE,
    grantee_user_id TEXT NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    granted_by_user_id TEXT NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    created_at TEXT NOT NULL,
    PRIMARY KEY (profile_id, grantee_user_id)
);

-- Grant lookups by grantee list every AI profile a user can use.
CREATE INDEX ai_profile_grants_grantee_idx ON ai_profile_grants (grantee_user_id);

CREATE TABLE calls_new (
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
    FOREIGN KEY (ai_profile_id) REFERENCES ai_profiles (id) ON DELETE RESTRICT
);

INSERT INTO calls_new (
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
ALTER TABLE calls_new RENAME TO calls;

CREATE INDEX calls_owner_created_idx ON calls (owner_user_id, created_at DESC);
CREATE INDEX calls_owner_status_idx ON calls (owner_user_id, status);
CREATE INDEX calls_outcome_pending_idx ON calls (ended_at, id) WHERE outcome IS NULL;

CREATE TRIGGER calls_guarded_delete
BEFORE DELETE ON calls
WHEN NOT EXISTS (SELECT 1 FROM retention_purge_markers WHERE scope = 'call' AND key = OLD.id)
BEGIN
    SELECT RAISE(ABORT, 'calls may only be deleted by retention purge');
END;

-- Telephony access, carried over from 0007.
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

-- AI profile access replaces the composite foreign key. A call's AI profile
-- must be owned by the call's owner or granted to the call's owner. The admin
-- ownership rule for grants and the active-user checks are enforced by the AI
-- profile resolver before any write.
CREATE TRIGGER calls_ai_access_insert
BEFORE INSERT ON calls
WHEN NOT EXISTS (SELECT 1 FROM ai_profiles p WHERE p.id = NEW.ai_profile_id AND p.owner_user_id = NEW.owner_user_id)
    AND NOT EXISTS (SELECT 1 FROM ai_profile_grants g WHERE g.profile_id = NEW.ai_profile_id AND g.grantee_user_id = NEW.owner_user_id)
BEGIN
    SELECT RAISE(ABORT, 'call AI profile is not owned or granted to the call owner');
END;

CREATE TRIGGER calls_ai_access_update
BEFORE UPDATE OF ai_profile_id, owner_user_id ON calls
WHEN NOT EXISTS (SELECT 1 FROM ai_profiles p WHERE p.id = NEW.ai_profile_id AND p.owner_user_id = NEW.owner_user_id)
    AND NOT EXISTS (SELECT 1 FROM ai_profile_grants g WHERE g.profile_id = NEW.ai_profile_id AND g.grantee_user_id = NEW.owner_user_id)
BEGIN
    SELECT RAISE(ABORT, 'call AI profile is not owned or granted to the call owner');
END;

-- Task outcome, carried over from 0010. All five fields are NULL together or
-- set together.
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

-- Once an outcome is recorded, none of the five fields can change.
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
