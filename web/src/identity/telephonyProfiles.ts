/**
 * Telnyx telephony profiles, under /api/v1. The browser never sees the API key
 * or the webhook public key after saving: both are write-only. Validate contacts
 * the provider, so the browser only triggers it and never calls Telnyx itself.
 */

import { ownValue } from "../lib/ownKey";

export type TelephonyConnectivity = "unknown" | "verified" | "failed";
export type TelephonyAccess = "owner" | "granted";

export interface TelephonyProfile {
  readonly id: string;
  readonly name: string;
  readonly provider: string;
  readonly caller_number: string;
  /** Returned to the owner only. A granted view omits it. */
  readonly connection_id?: string;
  readonly connectivity_status: TelephonyConnectivity;
  readonly connectivity_reason: string;
  readonly access: TelephonyAccess;
}

/** The write body. api_key is always sent on create. Omitted secrets keep their stored value on update. */
export interface TelephonyWrite {
  readonly name: string;
  readonly caller_number: string;
  readonly connection_id: string;
  readonly api_key?: string;
  /** A base64 Ed25519 public key. null removes the stored key on update. */
  readonly webhook_public_key?: string | null;
}

export interface TelephonyValidation {
  readonly profile_id: string;
  readonly connectivity_status: TelephonyConnectivity;
  readonly connectivity_reason: string;
  readonly checked_at: string;
}

export class TelephonyError extends Error {
  readonly code: string;
  /** The server's caller-safe message, used only for invalid input. */
  readonly detail: string;

  constructor(code: string, detail = "") {
    super(code);
    this.name = "TelephonyError";
    this.code = code;
    this.detail = detail;
  }
}

const ERROR_MESSAGES: Readonly<Record<string, string>> = {
  invalid_input: "The server rejected the profile. Check the name, caller number, connection ID and keys.",
  conflict: "The profile could not be saved. A profile with this name may already exist, or it changed. Check and try again.",
  not_found: "This Telnyx profile no longer exists. Return to the list and try again.",
  // A missing or wrong CSRF token is forbidden in the v1 envelope, with the message "csrf token invalid".
  forbidden: "Your session changed or you do not have permission. Reload the page and try again.",
  unauthenticated: "Your session ended. Sign in again.",
  unavailable: "The server cannot complete this request right now. Ask the administrator to check the server settings.",
  rate_limited: "Too many requests. Wait a moment, then try again.",
  network: "The server could not be reached. Check your connection and try again.",
  internal: "Something went wrong. Try again.",
};

/**
 * Fixed English copy for each invalid-input detail the server can send. The server's detail
 * text is a closed set in internal/telephonyprofile; it is never shown raw. Anything not listed
 * falls back to the generic invalid-input message, so new server text cannot leak through.
 */
/**
 * The server's invalid-input text is "invalid input: <detail>" (internal/api/telephony.go,
 * invalidMessage, which drops only the "telephonyprofile: " package prefix). The keys below are
 * the exact <detail> strings from internal/telephonyprofile/service.go, so each one must match a
 * real server message, not a shortened form.
 */
const INVALID_INPUT_PREFIX = "invalid input: ";

const INVALID_INPUT_COPY: Readonly<Record<string, string>> = {
  name: "Enter a profile name of at most 128 bytes.",
  "caller_number must be E.164": "Enter the caller number in international format, such as +15550001234.",
  "connection_id required, at most 128 bytes": "Enter the Telnyx connection ID, at most 128 bytes.",
  "api_key required": "Enter the Telnyx API key.",
  "api_key too long": "The Telnyx API key is too long.",
  "webhook_public_key too long": "The webhook public key is too long.",
  "webhook_public_key must be a base64 Ed25519 key": "The webhook public key must be a base64 Ed25519 public key.",
  "webhook_public_key cannot be null on create": "A webhook public key cannot be removed when a profile is created.",
  grantee: "Choose a valid recipient.",
  secret: "The stored secret could not be used. Re-enter the key.",
};

/**
 * Removes the server's "invalid input: " prefix so the detail can be looked up. A detail without
 * the prefix is returned unchanged, so the lookup stays exact.
 */
export function invalidInputDetail(detail: string): string {
  return detail.startsWith(INVALID_INPUT_PREFIX) ? detail.slice(INVALID_INPUT_PREFIX.length) : detail;
}

/** The English message for a Telnyx profile error. Server detail is never shown raw. */
export function describeTelephonyError(error: unknown): string {
  if (!(error instanceof TelephonyError)) {
    return ERROR_MESSAGES.internal;
  }
  if (error.code === "invalid_input") {
    const copy = ownValue(INVALID_INPUT_COPY, invalidInputDetail(error.detail));
    return copy !== undefined ? `${ERROR_MESSAGES.invalid_input} ${copy}` : ERROR_MESSAGES.invalid_input;
  }
  return ownValue(ERROR_MESSAGES, error.code) ?? ERROR_MESSAGES.internal;
}

const GENERIC_REASON_MESSAGE = "Check the connection ID, caller number and API key, then validate again.";

/** English explanations for the server's fixed connectivity_reason codes (internal/telephonyprofile). */
const REASON_MESSAGES: Readonly<Record<string, string>> = {
  secrets_unavailable: "The server cannot open stored keys. Ask the administrator to check the master key.",
  invalid_credentials: "Telnyx refused the API key. Check the key, then validate again.",
  application_not_found: "Telnyx has no Call Control application with this connection ID. Check the connection ID, then validate again.",
  application_inactive: "The Call Control application is inactive in Telnyx. Activate it there, then validate again.",
  webhook_api_version_unsupported:
    "The Call Control application's webhook API version must be v2. In the Telnyx portal, set Webhook API Version to API v2 for this application, then validate again.",
  number_not_found: "Telnyx has no owned number matching the caller number. Check the caller number, then validate again.",
  number_inactive: "The caller number is not active in Telnyx. Check the number there, then validate again.",
  number_not_on_application: "The caller number is not assigned to this Call Control application. Assign it in Telnyx, then validate again.",
  provider_unreachable: "Telnyx could not be reached or did not complete the check. Try again later.",
};

/** The English explanation for a failed validation. Unknown or empty codes get the generic guidance. */
export function telephonyReasonMessage(reason: string): string {
  return ownValue(REASON_MESSAGES, reason) ?? GENERIC_REASON_MESSAGE;
}

/** Mirrors the server name limit (maxName, 128 bytes) and connection ID limit (maxConnectionID, 128 bytes). */
export const TELEPHONY_MAX_NAME = 128;
export const TELEPHONY_MAX_CONNECTION_ID = 128;

/** The connectivity result, in English. Reasons are fixed codes from the server. */
export function telephonyStatusLabel(status: TelephonyConnectivity): string {
  switch (status) {
    case "verified":
      return "Verified";
    case "failed":
      return "Failed";
    default:
      return "Not checked";
  }
}

async function call(method: string, path: string, csrfToken: string | null, body?: unknown): Promise<unknown> {
  const headers: Record<string, string> = { Accept: "application/json" };
  if (csrfToken !== null) {
    headers["X-CSRF-Token"] = csrfToken;
  }
  if (body !== undefined) {
    headers["Content-Type"] = "application/json";
  }
  let response: Response;
  try {
    response = await fetch(path, {
      method,
      credentials: "same-origin",
      headers,
      body: body === undefined ? undefined : JSON.stringify(body),
    });
  } catch {
    throw new TelephonyError("network");
  }
  if (response.status === 204) {
    return undefined;
  }
  const parsed: unknown = await response.json().catch(() => null);
  if (!response.ok) {
    const error = (parsed as { error?: { code?: unknown; message?: unknown } } | null)?.error;
    const code = typeof error?.code === "string" ? error.code : "internal";
    const detail = typeof error?.message === "string" ? error.message : "";
    throw new TelephonyError(code, code === "invalid_input" || code === "conflict" ? detail : "");
  }
  return parsed;
}

const BASE = "/api/v1/telephony-profiles";

function profilePath(id: string): string {
  return `${BASE}/${encodeURIComponent(id)}`;
}

export async function listTelephonyProfiles(): Promise<readonly TelephonyProfile[]> {
  const body = (await call("GET", BASE, null)) as { telephony_profiles?: TelephonyProfile[] } | null;
  return body?.telephony_profiles ?? [];
}

export async function createTelephonyProfile(csrfToken: string, input: TelephonyWrite): Promise<TelephonyProfile> {
  return (await call("POST", BASE, csrfToken, input)) as TelephonyProfile;
}

export async function updateTelephonyProfile(csrfToken: string, id: string, input: TelephonyWrite): Promise<TelephonyProfile> {
  return (await call("PUT", profilePath(id), csrfToken, input)) as TelephonyProfile;
}

export async function deleteTelephonyProfile(csrfToken: string, id: string): Promise<void> {
  await call("DELETE", profilePath(id), csrfToken);
}

export async function validateTelephonyProfile(csrfToken: string, id: string): Promise<TelephonyValidation> {
  return (await call("POST", `${profilePath(id)}/validate`, csrfToken)) as TelephonyValidation;
}
