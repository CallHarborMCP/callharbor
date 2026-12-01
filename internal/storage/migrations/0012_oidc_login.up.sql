-- Single-use server-side state for OIDC sign-in and account linking.
--
-- The browser receives only the authorization request; the state value itself
-- is never stored. state_hash is its SHA-256 (hex). A row is consumed exactly
-- once by an UPDATE that requires consumed_at IS NULL and expires_at in the
-- future, so a replayed state or authorization code finds no usable row.
--
-- binding_hash is the SHA-256 of a random browser cookie set when the flow
-- starts. The callback must present that cookie, which ties the response to
-- the browser that started the flow (login CSRF and session fixation).
--
-- A link flow records the user and the session hash that started it. The
-- session cookie is SameSite=Strict and is not sent on the cross-site return
-- from the identity provider, so the callback re-checks that session instead.
--
-- client_ip is the address that started the flow. It bounds how many flows one
-- client can hold open, so a single client cannot fill the global cap. It is
-- empty for flows started by an unknown address.
--
-- nonce and code_verifier are needed only for the token exchange. Consuming a
-- flow clears both, so a consumed row keeps no secret material. The CHECK ties
-- NULL to consumption: a pending row must still hold both values.
CREATE TABLE oidc_login_states (
    state_hash TEXT PRIMARY KEY CHECK (length(state_hash) = 64),
    provider_id TEXT NOT NULL CHECK (length(provider_id) BETWEEN 1 AND 32),
    purpose TEXT NOT NULL CHECK (purpose IN ('login', 'link')),
    nonce TEXT CHECK (nonce IS NULL OR length(nonce) BETWEEN 32 AND 128),
    code_verifier TEXT CHECK (code_verifier IS NULL OR length(code_verifier) BETWEEN 43 AND 128),
    return_to TEXT NOT NULL CHECK (length(return_to) BETWEEN 1 AND 512),
    binding_hash TEXT NOT NULL CHECK (length(binding_hash) = 64),
    link_user_id TEXT REFERENCES users (id) ON DELETE CASCADE,
    link_session_hash TEXT CHECK (link_session_hash IS NULL OR length(link_session_hash) = 64),
    client_ip TEXT NOT NULL DEFAULT '' CHECK (length(client_ip) <= 64),
    created_at TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    consumed_at TEXT,
    CHECK ((purpose = 'link') = (link_user_id IS NOT NULL)),
    CHECK ((purpose = 'link') = (link_session_hash IS NOT NULL)),
    CHECK ((consumed_at IS NULL) = (nonce IS NOT NULL)),
    CHECK ((consumed_at IS NULL) = (code_verifier IS NOT NULL))
);

CREATE INDEX oidc_login_states_expires_idx ON oidc_login_states (expires_at);
CREATE INDEX oidc_login_states_ip_idx ON oidc_login_states (client_ip, expires_at);
