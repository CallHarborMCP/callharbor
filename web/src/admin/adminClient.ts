// Shared transport for the administration API. Every admin module sends through
// adminRequest, so credentials, CSRF, error-envelope mapping and response checks are
// written once. Server messages are never shown: describeAdminError returns fixed
// English copy for each code.

import { ownValue } from "../lib/ownKey";

const SERVER_ERROR_CODES = [
  "unauthenticated",
  "forbidden",
  "insufficient_scope",
  "not_found",
  "invalid_input",
  "conflict",
  "unavailable",
  "rate_limited",
  "internal",
] as const;

export type AdminErrorCode = (typeof SERVER_ERROR_CODES)[number] | "network";

export class AdminApiError extends Error {
  readonly code: AdminErrorCode;

  constructor(code: AdminErrorCode) {
    super(code);
    this.name = "AdminApiError";
    this.code = code;
  }
}

const STATUS_CODES: Readonly<Record<number, AdminErrorCode>> = {
  401: "unauthenticated",
  403: "forbidden",
  404: "not_found",
  409: "conflict",
  429: "rate_limited",
  503: "unavailable",
};

const MESSAGES: Readonly<Record<AdminErrorCode, string>> = {
  unauthenticated: "Your session ended. Sign in again.",
  forbidden: "You are not allowed to do that. Reload the page and try again.",
  insufficient_scope: "Your session does not have the permission this request needs.",
  not_found: "That item no longer exists. Refresh and try again.",
  invalid_input: "The server rejected the request. Check the values and try again.",
  conflict: "The change conflicts with the current state. Refresh and try again.",
  unavailable: "This feature cannot complete right now. Ask the administrator to check the server settings.",
  rate_limited: "Too many requests. Wait a moment, then try again.",
  internal: "Something went wrong. Try again.",
  network: "The server could not be reached. Check your connection and try again.",
};

/** The English message for one server code. Unknown codes read as internal. */
export function adminErrorMessage(code: string): string {
  return ownValue(MESSAGES, code) ?? MESSAGES.internal;
}

/**
 * The English message for an administration error. Accepts AdminApiError and the identity
 * clients' errors, which carry the same server code vocabulary on a `code` property.
 * Unknown errors read as internal.
 */
export function describeAdminError(error: unknown): string {
  if (error instanceof AdminApiError) return MESSAGES[error.code];
  if (error instanceof Error && "code" in error && typeof error.code === "string") return adminErrorMessage(error.code);
  return MESSAGES.internal;
}

/** Access reasons are 3 to 200 characters after trimming, with no control characters. */
export const REASON_MIN_CHARS = 3;
export const REASON_MAX_CHARS = 200;

function isControl(char: string): boolean {
  const code = char.codePointAt(0) ?? 0;
  return code < 0x20 || (code >= 0x7f && code <= 0x9f);
}

/**
 * Why a reason cannot be used, or null when it is valid. Length is checked first, so a
 * whitespace-only reason reads as too short. The form shows a different sentence for each.
 */
export function reasonProblem(raw: string): "length" | "control" | null {
  const chars = [...raw.trim()];
  if (chars.length < REASON_MIN_CHARS || chars.length > REASON_MAX_CHARS) return "length";
  if (chars.some(isControl)) return "control";
  return null;
}

/** Trims and checks an access reason the way the server does. Throws invalid_input before any request. */
export function validateReason(raw: string): string {
  if (reasonProblem(raw) !== null) throw new AdminApiError("invalid_input");
  return raw.trim();
}

/** Builds a query string from defined, non-empty values, encoding every key and value. */
export function buildQuery(params: Readonly<Record<string, string | number | undefined>>): string {
  const parts: string[] = [];
  for (const [key, value] of Object.entries(params)) {
    if (value === undefined || value === "") continue;
    parts.push(`${encodeURIComponent(key)}=${encodeURIComponent(String(value))}`);
  }
  return parts.length === 0 ? "" : `?${parts.join("&")}`;
}

/** Encodes a path id. An empty id is invalid input and never reaches the network. */
export function pathId(id: string): string {
  if (id === "") throw new AdminApiError("invalid_input");
  return encodeURIComponent(id);
}

export interface AdminRequestOptions {
  /** Required for every mutation. Omit it for reads. */
  readonly csrfToken?: string;
  readonly body?: unknown;
  readonly signal?: AbortSignal;
}

/** Sends one request and returns the parsed JSON body, or undefined for 204. */
export async function adminRequest(method: string, path: string, options: AdminRequestOptions = {}): Promise<unknown> {
  const headers: Record<string, string> = { Accept: "application/json" };
  if (options.csrfToken !== undefined) headers["X-CSRF-Token"] = options.csrfToken;
  if (options.body !== undefined) headers["Content-Type"] = "application/json";
  let response: Response;
  try {
    response = await fetch(path, {
      method,
      credentials: "same-origin",
      headers,
      body: options.body === undefined ? undefined : JSON.stringify(options.body),
      signal: options.signal,
    });
  } catch (caught) {
    if (caught instanceof DOMException && caught.name === "AbortError") throw caught;
    throw new AdminApiError("network");
  }
  if (response.status === 204) return undefined;
  const parsed: unknown = await response.json().catch(() => null);
  if (!response.ok) throw new AdminApiError(errorCode(response.status, parsed));
  return parsed;
}

function errorCode(status: number, body: unknown): AdminErrorCode {
  const error = isRecord(body) && isRecord(body.error) ? body.error : null;
  if (error && typeof error.code === "string" && (SERVER_ERROR_CODES as readonly string[]).includes(error.code)) {
    return error.code as AdminErrorCode;
  }
  return STATUS_CODES[status] ?? "internal";
}

/** Checks a decoded body against its guard. A body that does not match is internal, never a crash later on. */
export function expectShape<T>(body: unknown, isExpected: (value: unknown) => value is T): T {
  if (!isExpected(body)) throw new AdminApiError("internal");
  return body;
}

export function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

export function hasKeys(value: unknown, keys: readonly string[]): value is Record<string, unknown> {
  return isRecord(value) && keys.every((key) => key in value);
}

export function isCount(value: unknown): value is number {
  return typeof value === "number" && Number.isInteger(value) && value >= 0;
}

export function isStringArray(value: unknown): value is string[] {
  return Array.isArray(value) && value.every((item) => typeof item === "string");
}

export function isNullableString(value: unknown): value is string | null {
  return value === null || typeof value === "string";
}
