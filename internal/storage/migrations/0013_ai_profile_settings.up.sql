-- AI profile settings: default selection, read-only connectivity validation and
-- a per-profile WebSocket handshake timeout.
--
-- is_default marks the profile make_call uses. At most one profile per owner
-- may be default, enforced by a partial unique index. An owner with exactly one
-- existing profile was already calling with it, so that profile becomes the
-- default. An owner with several profiles gets no default here: choosing one
-- would be arbitrary, and make_call reports the ambiguity until they choose.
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
-- api_key_owned is 1 when api_secret_id names an ai_api_key secret that the
-- profile routes sealed from a plaintext api_key. Only those keys may be deleted
-- when the profile stops referencing them. A key bound explicitly through
-- api_secret_id is the caller's secret and stays at 0.
ALTER TABLE ai_profiles ADD COLUMN api_key_owned INTEGER NOT NULL DEFAULT 0 CHECK (api_key_owned IN (0, 1));

CREATE UNIQUE INDEX ai_profiles_one_default_idx ON ai_profiles (owner_user_id) WHERE is_default = 1;

-- Keep the profile an upgraded single-profile owner was already calling with.
-- Owners with two or more profiles are left without a default on purpose.
UPDATE ai_profiles SET is_default = 1
WHERE owner_user_id IN (
    SELECT owner_user_id FROM ai_profiles GROUP BY owner_user_id HAVING COUNT(*) = 1
);
