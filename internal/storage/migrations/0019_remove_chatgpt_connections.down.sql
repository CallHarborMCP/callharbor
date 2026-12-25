-- callharbor:foreign_keys=off
-- Restores the exact 0018 schema: the ai_profiles source columns, the
-- chatgpt_connections and chatgpt_auth_attempts tables, and the secrets purpose
-- CHECK that accepts chatgpt_credentials.
--
-- Data that is not recoverable, by design: the ChatGPT connections, pending
-- sign-in attempts, the installation's ChatGPT host id, and every
-- chatgpt_credentials secret were deleted by the up migration. They are not
-- restored. Users must sign in with ChatGPT again after a re-upgrade. Any new
-- host id is created on that sign-in.
--
-- Legacy ChatGPT-credentialed AI profiles come back as keyless api_key
-- profiles, because the up migration cleared their api_secret_id. They take the
-- column defaults (credential_source 'api_key', model_source 'manual'). No API
-- key is substituted. Their owners must add one before a call can use them.

-- Rebuild secrets with the 0018 purpose CHECK. The procedure matches the 0018
-- up migration.
CREATE TABLE secrets_old (
    id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    owner_user_id TEXT NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 128),
    purpose TEXT NOT NULL CHECK (purpose IN ('telnyx_api_key', 'telnyx_webhook_public_key', 'ai_api_key', 'chatgpt_credentials')),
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

-- Source columns, with the same definitions as 0018.
ALTER TABLE ai_profiles ADD COLUMN credential_source TEXT NOT NULL DEFAULT 'api_key'
    CHECK (credential_source IN ('api_key', 'chatgpt'));
ALTER TABLE ai_profiles ADD COLUMN model_source TEXT NOT NULL DEFAULT 'manual'
    CHECK (model_source IN ('manual', 'discovered'));

-- Connection and pending-attempt tables, with the same definitions as 0018.
CREATE TABLE chatgpt_connections (
    owner_user_id TEXT PRIMARY KEY REFERENCES users (id) ON DELETE RESTRICT,
    client_id TEXT CHECK (client_id IS NULL OR length(client_id) BETWEEN 1 AND 128),
    subject TEXT CHECK (subject IS NULL OR length(subject) BETWEEN 1 AND 256),
    email TEXT CHECK (email IS NULL OR length(email) BETWEEN 1 AND 320),
    status TEXT NOT NULL CHECK (status IN ('connected', 'reauth_required', 'plan_usage_disabled', 'disconnected')),
    credentials_secret_id TEXT,
    scopes TEXT NOT NULL DEFAULT '' CHECK (length(scopes) <= 1024),
    access_expires_at TEXT,
    connected_at TEXT,
    updated_at TEXT NOT NULL,
    FOREIGN KEY (credentials_secret_id, owner_user_id) REFERENCES secrets (id, owner_user_id) ON DELETE RESTRICT,
    CHECK (status <> 'connected' OR (credentials_secret_id IS NOT NULL AND access_expires_at IS NOT NULL AND connected_at IS NOT NULL))
);

CREATE TABLE chatgpt_auth_attempts (
    state_hash TEXT PRIMARY KEY CHECK (length(state_hash) = 64),
    owner_user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    nonce TEXT CHECK (nonce IS NULL OR length(nonce) BETWEEN 32 AND 128),
    code_verifier TEXT CHECK (code_verifier IS NULL OR length(code_verifier) BETWEEN 43 AND 128),
    client_id TEXT NOT NULL CHECK (length(client_id) BETWEEN 1 AND 128),
    created_at TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    consumed_at TEXT,
    CHECK ((consumed_at IS NULL) = (nonce IS NOT NULL)),
    CHECK ((consumed_at IS NULL) = (code_verifier IS NOT NULL))
);

CREATE INDEX chatgpt_auth_attempts_expires_idx ON chatgpt_auth_attempts (expires_at);
CREATE INDEX chatgpt_auth_attempts_owner_idx ON chatgpt_auth_attempts (owner_user_id, consumed_at, expires_at);
