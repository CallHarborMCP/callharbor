-- Restores the 0013 schema. Only the audit read indexes are dropped; no audit
-- row is changed.
DROP INDEX IF EXISTS audit_events_action_id_idx;
DROP INDEX IF EXISTS audit_events_actor_id_idx;
DROP INDEX IF EXISTS audit_events_target_id_idx;
