-- Removes the setting written by 0016 and its companion updated_by row. The
-- schema from 0015 has no ai_private_endpoint_access row, so a rollback returns
-- to the unset state, which storage.GetAIEndpointPolicy reads as administrators.
DELETE FROM settings WHERE key IN ('ai_private_endpoint_access', 'ai_private_endpoint_access.updated_by');
