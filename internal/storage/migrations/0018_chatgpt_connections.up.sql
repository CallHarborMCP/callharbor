-- callharbor:foreign_keys=off
-- Sign in with ChatGPT. A user connects a ChatGPT account so that AI profiles
-- with credential_source 'chatgpt' can use that user's plan. The user's OAuth
-- tokens are stored as one encrypted secret with purpose chatgpt_credentials.
-- They are never stored in plaintext and never shared with another user.
--
-- secrets is rebuilt to widen the purpose CHECK. Every other column, constraint
-- and index is recreated. Child tables (telephony_profiles, ai_profiles,
-- chatgpt_connections) keep referencing secrets(id, owner_user_id). SQLite
-- cannot alter a CHECK in place, so the rebuild follows the procedure from
-- https://www.sqlite.org/lang_altertable.html. The runner turns foreign key
-- enforcement off for this script and verifies with foreign_key_check before
-- commit.

CREATE TABLE secrets_new (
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

INSERT INTO secrets_new (id, owner_user_id, name, purpose, ciphertext, nonce, key_version, created_at, rotated_at)
SELECT id, owner_user_id, name, purpose, ciphertext, nonce, key_version, created_at, rotated_at
FROM secrets;

DROP TABLE secrets;
ALTER TABLE secrets_new RENAME TO secrets;

CREATE INDEX secrets_owner_idx ON secrets (owner_user_id);

-- Where an AI profile's bearer comes from. 'api_key' is the existing behaviour:
-- the profile's api_secret_id holds the key. 'chatgpt' means the profile owner's
-- ChatGPT access token is used. Existing rows keep 'api_key'. The rules that
-- tie 'chatgpt' to protocol live_ws and to a null api_secret_id are enforced by
-- ValidateAIProfile, because SQLite cannot add a multi-column CHECK to an
-- existing table with ALTER TABLE.
--
-- model_source records whether the model was picked from the discovered
-- catalog or typed by hand. It is informational. Any model string is allowed.
ALTER TABLE ai_profiles ADD COLUMN credential_source TEXT NOT NULL DEFAULT 'api_key'
    CHECK (credential_source IN ('api_key', 'chatgpt'));
ALTER TABLE ai_profiles ADD COLUMN model_source TEXT NOT NULL DEFAULT 'manual'
    CHECK (model_source IN ('manual', 'discovered'));

-- One ChatGPT connection per user. owner_user_id is the primary key, so a user
-- has at most one. The row exists once a registration has completed, so there
-- is no 'not_connected' status stored: no row means not connected.
--
-- client_id is the client id ChatGPT issued to this installation for this
-- account. It is needed for refresh, revocation and re-authorization. subject
-- is the validated ID token 'sub', which identifies the account. A
-- re-authorization must present the same subject, or it is refused.
--
-- status 'connected' means the credential secret holds usable tokens. A
-- terminal refresh error sets 'reauth_required' and clears the secret.
-- 'plan_usage_disabled' means the account signed in without the plan-usage
-- scope. 'disconnected' means the user signed out. The row is kept for
-- re-authorization. The secret is deleted at sign-out.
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

-- Pending ChatGPT authorization attempts. The design follows oidc_login_states.
-- The browser receives only the authorization URL. state_hash is the SHA-256
-- (hex) of the state value. nonce and code_verifier are kept server side for
-- the token exchange only. Consuming an attempt clears both, so a consumed row
-- keeps no secret material. A row is consumed exactly once by an UPDATE that
-- requires consumed_at IS NULL and expires_at in the future.
--
-- client_id is 'dynamic_agent_client' on first registration, or the issued
-- client id on re-authorization. It is the id the code must be exchanged with.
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
