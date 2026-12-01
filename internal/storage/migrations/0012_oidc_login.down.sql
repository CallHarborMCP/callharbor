-- Restores the 0011 schema. Pending OIDC login states are discarded; they are
-- short-lived and hold no account data.
DROP INDEX IF EXISTS oidc_login_states_ip_idx;
DROP INDEX IF EXISTS oidc_login_states_expires_idx;
DROP TABLE IF EXISTS oidc_login_states;
