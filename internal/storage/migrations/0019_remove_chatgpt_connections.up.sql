-- callharbor:foreign_keys=off
-- Removes Sign in with ChatGPT as an AI credential source. The ChatGPT
-- connections, pending sign-in attempts, the installation's ChatGPT host id and
-- every stored ChatGPT credential are deleted. Call history and audit rows are
-- kept unchanged.
--
-- AI profiles with credential_source 'chatgpt' had no API key of their own.
-- They keep their name, protocol, endpoint, model, voice, instructions,
-- headers, timeout, default flag and grants. They lose their api_secret_id and
-- connectivity result, so they have no key. The owner must add an API key
-- before a call can use them. make_call refuses them and never moves a call to
-- another profile.
--
-- secrets is rebuilt to narrow the purpose CHECK back to the three API
-- purposes. Every other column, constraint and index is recreated. SQLite
-- cannot alter a CHECK in place, so the rebuild follows the procedure from
-- https://www.sqlite.org/lang_altertable.html. The runner turns foreign key
-- enforcement off for this script and verifies with foreign_key_check before
-- commit.

-- Clear the profile links first, while the secret rows they name still exist.
UPDATE ai_profiles
SET api_secret_id = NULL,
    api_key_owned = 0,
    connectivity_status = 'unknown',
    connectivity_reason = '',
    connectivity_checked_at = NULL
WHERE credential_source = 'chatgpt';

-- Drop the connection table first. Its credentials_secret_id references secrets.
DROP INDEX IF EXISTS chatgpt_auth_attempts_owner_idx;
DROP INDEX IF EXISTS chatgpt_auth_attempts_expires_idx;
DROP TABLE IF EXISTS chatgpt_auth_attempts;
DROP TABLE IF EXISTS chatgpt_connections;

DELETE FROM settings WHERE key = 'chatgpt.ext_agent_host_id';
DELETE FROM secrets WHERE purpose = 'chatgpt_credentials';

CREATE TABLE secrets_new (
    id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    owner_user_id TEXT NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 128),
    purpose TEXT NOT NULL CHECK (purpose IN ('telnyx_api_key', 'telnyx_webhook_public_key', 'ai_api_key')),
    ciphertext BLOB NOT NULL,
    nonce BLOB NOT NULL,
    key_version INTEGER NOT NULL CHECK (key_version >= 1),
    created_at TEXT NOT NULL,
    rotated_at TEXT,
    UNIQUE (id, owner_user_id),
    UNIQUE (owner_user_id, name)
);

INSERT INTO secrets_new (id, owner_user_id, name, purpose, ciphertext, nonce, key_version, created_at, rotated_at)
SELECT id, owner_user_id, name, purpose, ciphertext, nonce, key_version, created_at, rotated_at
FROM secrets;

DROP TABLE secrets;
ALTER TABLE secrets_new RENAME TO secrets;

CREATE INDEX secrets_owner_idx ON secrets (owner_user_id);

ALTER TABLE ai_profiles DROP COLUMN model_source;
ALTER TABLE ai_profiles DROP COLUMN credential_source;
