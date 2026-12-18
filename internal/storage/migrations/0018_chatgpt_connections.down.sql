-- callharbor:foreign_keys=off
-- Restores the 0017 schema.
--
-- Data loss on rollback, by design: the ChatGPT connections and pending
-- authorization attempts are removed, and so are the secrets with purpose
-- chatgpt_credentials, which hold the users' ChatGPT tokens. Those secrets
-- cannot be kept, because the 0017 purpose CHECK rejects them. Users must
-- connect again after a re-upgrade. AI profiles with credential_source
-- 'chatgpt' lose the source column. They keep their other fields and have no
-- api_secret_id, so after rollback they fail setup the same way a profile
-- with no key does. No API key is substituted.
--
-- The rollback fails with a foreign key violation if any telephony profile or
-- AI profile still references a chatgpt_credentials secret. That cannot happen
-- through the application, which never binds such a secret.

DROP INDEX IF EXISTS chatgpt_auth_attempts_owner_idx;
DROP INDEX IF EXISTS chatgpt_auth_attempts_expires_idx;
DROP TABLE IF EXISTS chatgpt_auth_attempts;
DROP TABLE IF EXISTS chatgpt_connections;

DELETE FROM secrets WHERE purpose = 'chatgpt_credentials';

CREATE TABLE secrets_old (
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

INSERT INTO secrets_old (id, owner_user_id, name, purpose, ciphertext, nonce, key_version, created_at, rotated_at)
SELECT id, owner_user_id, name, purpose, ciphertext, nonce, key_version, created_at, rotated_at
FROM secrets;

DROP TABLE secrets;
ALTER TABLE secrets_old RENAME TO secrets;

CREATE INDEX secrets_owner_idx ON secrets (owner_user_id);

ALTER TABLE ai_profiles DROP COLUMN model_source;
ALTER TABLE ai_profiles DROP COLUMN credential_source;
