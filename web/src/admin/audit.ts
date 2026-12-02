// Audit log, from GET /api/v1/audit-events. Filters map to the query names the server reads
// (actor_user_id, target_user_id, action, outcome, since, until, cursor, limit).
// The detail object is typed as an opaque record; the UI renders it as text, never as HTML.

import { adminRequest, buildQuery, expectShape, hasKeys, isCount, isRecord, isNullableString } from "./adminClient";

export type AuditOutcome = "success" | "denied" | "failed";

export interface AuditEvent {
  readonly id: number;
  readonly occurred_at: string;
  readonly actor_user_id: string;
  readonly actor_username: string;
  readonly actor_role: "admin" | "user" | "system" | "";
  readonly target_user_id: string;
  readonly target_username: string;
  readonly action: string;
  readonly resource_type: string;
  readonly resource_id: string;
  readonly outcome: AuditOutcome;
  readonly detail: Readonly<Record<string, unknown>>;
}

export interface AuditEventsPage {
  readonly items: readonly AuditEvent[];
  readonly next_cursor: string | null;
}

export interface AuditFilters {
  readonly actorUserId?: string;
  readonly targetUserId?: string;
  readonly action?: string;
  readonly outcome?: AuditOutcome;
  /** RFC 3339 instant, inclusive lower bound. */
  readonly since?: string;
  /** RFC 3339 instant, inclusive upper bound. */
  readonly until?: string;
  readonly cursor?: string;
  readonly limit?: number;
}

export const AUDIT_PAGE_MAX_LIMIT = 100;

function isAuditEvent(value: unknown): value is AuditEvent {
  return (
    hasKeys(value, ["id", "occurred_at", "actor_user_id", "actor_username", "actor_role", "target_user_id", "target_username", "action", "resource_type", "resource_id", "outcome", "detail"]) &&
    isCount(value.id) &&
    typeof value.occurred_at === "string" &&
    typeof value.action === "string" &&
    typeof value.outcome === "string" &&
    isRecord(value.detail)
  );
}

function isAuditPage(value: unknown): value is AuditEventsPage {
  return isRecord(value) && Array.isArray(value.items) && value.items.every(isAuditEvent) && isNullableString(value.next_cursor);
}

/** GET /api/v1/audit-events. Omitted filters are not sent. */
export async function listAuditEvents(filters: AuditFilters = {}, signal?: AbortSignal): Promise<AuditEventsPage> {
  const query = buildQuery({
    actor_user_id: filters.actorUserId,
    target_user_id: filters.targetUserId,
    action: filters.action,
    outcome: filters.outcome,
    since: filters.since,
    until: filters.until,
    cursor: filters.cursor,
    limit: filters.limit,
  });
  return expectShape(await adminRequest("GET", `/api/v1/audit-events${query}`, { signal }), isAuditPage);
}
