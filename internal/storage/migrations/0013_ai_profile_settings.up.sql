-- AI profile settings: default selection, read-only connectivity validation and
-- a per-profile WebSocket handshake timeout.
--
-- is_default marks the profile make_call uses. At most one profile per owner
-- may be default, enforced by a partial unique index. No default is assigned
-- here: existing owners keep their rows, and the API chooses the default when
-- a first profile is created or one is chosen explicitly.
--
-- connectivity_status is the last read-only validation result. It starts as
-- 'unknown'. connectivity_reason is a fixed machine code, never provider text.
-- connectivity_checked_at is the time of that check and is NULL until one runs.
--
-- handshake_timeout_seconds bounds the provider dial. It defaults to 10 seconds,
-- the value the adapters used before this column existed.
ALTER TABLE ai_profiles ADD COLUMN is_default INTEGER NOT NULL DEFAULT 0 CHECK (is_default IN (0, 1));
ALTER TABLE ai_profiles ADD COLUMN connectivity_status TEXT NOT NULL DEFAULT 'unknown'
    CHECK (connectivity_status IN ('unknown', 'verified', 'failed'));
ALTER TABLE ai_profiles ADD COLUMN connectivity_reason TEXT NOT NULL DEFAULT ''
    CHECK (length(connectivity_reason) <= 64);
ALTER TABLE ai_profiles ADD COLUMN connectivity_checked_at TEXT;
ALTER TABLE ai_profiles ADD COLUMN handshake_timeout_seconds INTEGER NOT NULL DEFAULT 10
    CHECK (handshake_timeout_seconds BETWEEN 2 AND 30);

CREATE UNIQUE INDEX ai_profiles_one_default_idx ON ai_profiles (owner_user_id) WHERE is_default = 1;
