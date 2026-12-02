// Typed client for the call history endpoints. The types mirror the schemas in
// api/openapi.json (Call, CallsPage, CallStats, CostTotal, CallDetails).

export type TechnicalStatus = "queued" | "initiating" | "ringing" | "active" | "ending" | "ended" | "failed";
export type TaskOutcome = "success" | "partial" | "failed" | "unknown";
export type OutcomeFilter = TaskOutcome | "pending";
export type CostStatus = "known" | "estimated" | "unavailable";
export type CostSource = "provider" | "estimate";
export type TaskSource = "technical" | "voice_session";

export interface CallCost {
  readonly status: CostStatus;
  readonly amount: string | null;
  readonly currency: string | null;
  readonly source: CostSource | null;
}

export interface TaskEvidence {
  readonly kind: "transcript_turn" | "call_event";
  readonly seq: number;
  readonly criterion?: number;
  readonly met?: boolean | null;
  readonly speaker?: "assistant" | "callee" | "system";
  readonly fidelity?: string;
  readonly code?: string;
}

export interface TaskAssessment {
  readonly reason_codes: readonly string[];
  readonly evidence: readonly TaskEvidence[];
  readonly source: TaskSource;
  readonly assessed_at: string;
}

export interface CallDetails {
  readonly outcome_reason_code?: string;
  readonly task_assessment: TaskAssessment | null;
  readonly max_duration_seconds: number;
  readonly record_requested: boolean;
  readonly record_effective: boolean;
  readonly cost: CallCost;
}

export interface Call {
  readonly call_id: string;
  readonly telephony_profile_id: string;
  readonly ai_profile_id: string;
  readonly to_number: string;
  /** The brief's recipient. Null after a content purge or when it is empty. */
  readonly recipient: string | null;
  readonly technical_status: TechnicalStatus;
  readonly task_outcome: TaskOutcome | null;
  readonly details: CallDetails;
  readonly transcript_available: boolean;
  readonly recording_available: boolean;
  readonly created_at: string;
  readonly updated_at: string;
  readonly ended_at: string | null;
  /** Earliest answered event. Null when never answered. Connected time, not task success. */
  readonly answered_at: string | null;
  /** Whole seconds from answered_at to ended_at. Null when either is missing. */
  readonly duration_seconds: number | null;
}

/** One page of calls. next_cursor is an empty string on the last page. */
export interface CallsPage {
  readonly calls: readonly Call[];
  readonly next_cursor: string;
}

export interface CostTotal {
  readonly currency: string;
  readonly amount: string;
  readonly calls: number;
}

export type TaskOutcomeCounts = Record<TaskOutcome | "pending", number>;

export interface CallStats {
  /** The window in days, or null for all time. */
  readonly days: number | null;
  /** Window start (UTC), or null for all time. */
  readonly since: string | null;
  readonly total_calls: number;
  readonly technical_status: Record<TechnicalStatus, number>;
  /** Calls that reached the callee. Connected, not successful. */
  readonly connected_calls: number;
  readonly task_outcome: TaskOutcomeCounts;
  readonly cost: {
    readonly confirmed: readonly CostTotal[];
    readonly estimated: readonly CostTotal[];
    readonly unavailable_calls: number;
  };
}

export interface ListCallsQuery {
  readonly cursor?: string;
  readonly limit?: number;
  readonly status?: TechnicalStatus;
  readonly outcome?: OutcomeFilter;
  /** Recipient or number search. Trimmed before sending; empty means no filter. */
  readonly q?: string;
}

/** Longest search query, counted in code points, as the server counts runes. */
export const CALL_QUERY_MAX_RUNES = 100;
export const CALL_PAGE_MAX_LIMIT = 100;
export const CALL_STATS_MAX_DAYS = 3650;

export type CallsApiErrorCode = "network" | "internal" | "invalid_input" | "not_found" | "unauthenticated" | "forbidden" | "unavailable";

export class CallsApiError extends Error {
  readonly code: CallsApiErrorCode;

  constructor(code: CallsApiErrorCode) {
    super(code);
    this.name = "CallsApiError";
    this.code = code;
  }
}

/** GET /api/v1/calls. Invalid input is rejected before any request is sent. */
export async function listCalls(query: ListCallsQuery = {}, signal?: AbortSignal): Promise<CallsPage> {
  const params = new URLSearchParams();
  if (query.cursor) params.set("cursor", query.cursor);
  if (query.limit !== undefined) {
    if (!Number.isInteger(query.limit) || query.limit < 1 || query.limit > CALL_PAGE_MAX_LIMIT) {
      throw new CallsApiError("invalid_input");
    }
    params.set("limit", String(query.limit));
  }
  if (query.status) params.set("status", query.status);
  if (query.outcome) params.set("outcome", query.outcome);
  const q = query.q?.trim() ?? "";
  if (q !== "") {
    if ([...q].length > CALL_QUERY_MAX_RUNES) throw new CallsApiError("invalid_input");
    params.set("q", q);
  }
  return getJSON(`/api/v1/calls${withQuery(params)}`, isCallsPage, signal);
}

/** GET /api/v1/calls/{id}. A call that is missing or owned by someone else is not_found. */
export async function getCall(id: string, signal?: AbortSignal): Promise<Call> {
  if (id === "") throw new CallsApiError("invalid_input");
  return getJSON(`/api/v1/calls/${encodeURIComponent(id)}`, isCall, signal);
}

/** GET /api/v1/call-stats. Omit days for all time; otherwise 1 to 3650. */
export async function getCallStats(days?: number, signal?: AbortSignal): Promise<CallStats> {
  const params = new URLSearchParams();
  if (days !== undefined) {
    if (!Number.isInteger(days) || days < 1 || days > CALL_STATS_MAX_DAYS) throw new CallsApiError("invalid_input");
    params.set("days", String(days));
  }
  return getJSON(`/api/v1/call-stats${withQuery(params)}`, isCallStats, signal);
}

function withQuery(params: URLSearchParams): string {
  const encoded = params.toString();
  return encoded === "" ? "" : `?${encoded}`;
}

export async function getJSON<T>(path: string, isExpected: (body: unknown) => body is T, signal?: AbortSignal): Promise<T> {
  let response: Response;
  try {
    response = await fetch(path, {
      method: "GET",
      credentials: "same-origin",
      headers: { Accept: "application/json" },
      signal,
    });
  } catch (cause) {
    // An aborted request is the caller's choice, not a network failure.
    if (signal?.aborted) throw cause;
    throw new CallsApiError("network");
  }
  const body: unknown = await response.json().catch(() => null);
  if (!response.ok) {
    throw new CallsApiError(errorCode(response.status, body));
  }
  if (!isExpected(body)) {
    throw new CallsApiError("internal");
  }
  return body;
}

const serverErrorCodes: readonly string[] = ["invalid_input", "not_found", "unauthenticated", "forbidden", "internal", "unavailable"];

/**
 * Prefers the server's error code when it is one the client handles. Otherwise
 * the HTTP status decides, so a proxy page with no JSON body still maps cleanly.
 */
function errorCode(status: number, body: unknown): CallsApiErrorCode {
  if (isRecord(body) && isRecord(body.error) && typeof body.error.code === "string") {
    const code = body.error.code;
    if (serverErrorCodes.includes(code)) return code as CallsApiErrorCode;
  }
  switch (status) {
    case 400:
      return "invalid_input";
    case 401:
      return "unauthenticated";
    case 404:
      return "not_found";
    case 503:
      return "unavailable";
    default:
      return "internal";
  }
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

export function isCall(value: unknown): value is Call {
  return isRecord(value) && typeof value.call_id === "string" && typeof value.technical_status === "string" && isRecord(value.details);
}

export function isCallsPage(value: unknown): value is CallsPage {
  return isRecord(value) && Array.isArray(value.calls) && value.calls.every(isCall) && typeof value.next_cursor === "string";
}

function isCallStats(value: unknown): value is CallStats {
  if (!isRecord(value) || typeof value.total_calls !== "number") return false;
  if (!isRecord(value.technical_status) || !isRecord(value.task_outcome) || !isRecord(value.cost)) return false;
  return Array.isArray(value.cost.confirmed) && Array.isArray(value.cost.estimated);
}
