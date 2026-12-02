-- Audit log reads for administrators. The audit list pages newest first by id,
-- so each filter gets an index that ends in id. The keyset comparison and the
-- ORDER BY then need no sort step. The existing occurred_at indexes stay.

CREATE INDEX audit_events_target_id_idx ON audit_events (target_user_id, id);
CREATE INDEX audit_events_actor_id_idx ON audit_events (actor_user_id, id);
CREATE INDEX audit_events_action_id_idx ON audit_events (action, id);
