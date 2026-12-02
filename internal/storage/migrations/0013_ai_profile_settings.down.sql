-- Restores the 0012 schema. Default selection, connectivity results and the
-- handshake timeout are dropped; the profiles themselves are kept.
DROP INDEX IF EXISTS ai_profiles_one_default_idx;
ALTER TABLE ai_profiles DROP COLUMN api_key_owned;
ALTER TABLE ai_profiles DROP COLUMN handshake_timeout_seconds;
ALTER TABLE ai_profiles DROP COLUMN connectivity_checked_at;
ALTER TABLE ai_profiles DROP COLUMN connectivity_reason;
ALTER TABLE ai_profiles DROP COLUMN connectivity_status;
ALTER TABLE ai_profiles DROP COLUMN is_default;
