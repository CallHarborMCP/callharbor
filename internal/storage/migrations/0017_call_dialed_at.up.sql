-- Records when CallHarbor first recorded a call's provider control id, which is
-- no earlier than the moment the dial was sent to Telnyx. Provider-expiry decisions
-- (the overdue watchdog, the orphan sweep and reconcile_expired) measure from
-- this instead of created_at, because a queued call can wait well before its
-- dial, and Telnyx's time limit starts only when the dial is sent.
--
-- The column is written with the control id, and never overwritten. An existing
-- row with a control id has no record of when it was first written, so its
-- updated_at is used. updated_at is at or after that write, so it is the
-- conservative choice. It is never created_at.
ALTER TABLE calls ADD COLUMN dialed_at TEXT;
UPDATE calls SET dialed_at = updated_at WHERE provider_call_control_id IS NOT NULL;
