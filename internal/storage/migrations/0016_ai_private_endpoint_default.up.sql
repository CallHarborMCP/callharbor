-- Writes the initial ai_private_endpoint_access setting once, so the value is
-- stored instead of inferred. An installation that already has users keeps the
-- pre-0015 behaviour (all_users). An empty installation, where the first user
-- is created by setup, starts with administrators. No companion updated_by row
-- is written, because no administrator changed the setting.
--
-- Once the row exists, the runtime fallback in storage.GetAIEndpointPolicy is
-- administrators, so a missing row never widens access.
INSERT OR IGNORE INTO settings (key, value, updated_at)
SELECT 'ai_private_endpoint_access',
       CASE WHEN EXISTS (SELECT 1 FROM users) THEN 'all_users' ELSE 'administrators' END,
       strftime('%Y-%m-%dT%H:%M:%fZ', 'now');
