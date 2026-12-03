// Pure helpers for the audit screen: the filter fields, their URL query, the RFC 3339 conversion,
// and the display labels for an event. They live apart from AuditView.tsx so the component module
// exports only components (react-refresh), and so the logic can be tested without rendering.

import type { AuditEvent, AuditFilters, AuditOutcome } from "./audit";

export const AUDIT_PAGE_SIZE = 50;
export const ACTION_MAX_CHARS = 128;

export interface AuditFormFields {
  readonly actor: string;
  readonly target: string;
  readonly action: string;
  readonly outcome: AuditOutcome | "";
  /** datetime-local value, for example 2026-11-30T14:05. Empty means no bound. */
  readonly from: string;
  readonly to: string;
}

export const EMPTY_AUDIT_FIELDS: AuditFormFields = { actor: "", target: "", action: "", outcome: "", from: "", to: "" };

export const OUTCOMES: readonly AuditOutcome[] = ["success", "denied", "failed"];
export const OUTCOME_LABELS: Readonly<Record<AuditOutcome, string>> = { success: "Success", denied: "Denied", failed: "Failed" };

/** Reads the filter fields from a URL query string. Unknown or invalid values fall back to empty. */
export function auditFieldsFromSearch(search: string): AuditFormFields {
  const params = new URLSearchParams(search);
  const outcome = params.get("outcome") ?? "";
  return {
    actor: params.get("actor") ?? "",
    target: params.get("target") ?? "",
    action: params.get("action") ?? "",
    outcome: (OUTCOMES as readonly string[]).includes(outcome) ? (outcome as AuditOutcome) : "",
    from: params.get("from") ?? "",
    to: params.get("to") ?? "",
  };
}

/** The URL query for the filter fields. Empty fields are left out, so the URL stays short. */
export function searchFromAuditFields(fields: AuditFormFields): string {
  const params = new URLSearchParams();
  const entries: [string, string][] = [
    ["actor", fields.actor],
    ["target", fields.target],
    ["action", fields.action],
    ["outcome", fields.outcome],
    ["from", fields.from],
    ["to", fields.to],
  ];
  for (const [key, value] of entries) {
    if (value !== "") params.set(key, value);
  }
  return params.toString();
}

/**
 * Converts a datetime-local value to an RFC 3339 instant in UTC. The form is in the viewer's
 * local time. Returns null for an empty or unparseable value.
 */
export function localToRfc3339(value: string): string | null {
  if (value === "") return null;
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return null;
  return date.toISOString();
}

/** The end time must not be before the start time. Returns the field error, or null. */
export function auditRangeError(fields: AuditFormFields): string | null {
  const since = localToRfc3339(fields.from);
  const until = localToRfc3339(fields.to);
  if (since !== null && until !== null && until < since) return "The end time must be after the start time.";
  return null;
}

/** Turns the form fields into the API filters. The caller checks auditRangeError first. */
export function auditFiltersFromFields(fields: AuditFormFields): AuditFilters {
  const action = fields.action.trim();
  return {
    actorUserId: fields.actor === "" ? undefined : fields.actor,
    targetUserId: fields.target === "" ? undefined : fields.target,
    action: action === "" ? undefined : action,
    outcome: fields.outcome === "" ? undefined : fields.outcome,
    since: localToRfc3339(fields.from) ?? undefined,
    until: localToRfc3339(fields.to) ?? undefined,
    limit: AUDIT_PAGE_SIZE,
  };
}

/** The actor's name. System events and blank names have their own labels. */
export function actorLabel(event: AuditEvent): string {
  if (event.actor_role === "system") return "System";
  return event.actor_username === "" ? "Unknown user" : event.actor_username;
}

/**
 * Resource in "type id" form, or "—" when the event has none. The table and the phone card render
 * the id in monospace (see ResourceText in AuditView.tsx); this is the same text as a plain string,
 * for assistive technology and tests.
 */
export function resourceLabel(event: AuditEvent): string {
  if (event.resource_type === "" && event.resource_id === "") return "—";
  return [event.resource_type, event.resource_id].filter((part) => part !== "").join(" ");
}

/** Nested values become JSON text, so they render as text and never as markup. */
export function displayValue(value: unknown): string {
  if (typeof value === "string") return value;
  if (value === null || value === undefined) return "—";
  return JSON.stringify(value);
}
