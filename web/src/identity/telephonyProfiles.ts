/**
 * Telnyx telephony profiles, under /api/v1. The browser never sees the API key
 * or the webhook public key after saving: both are write-only. Validate contacts
 * the provider, so the browser only triggers it and never calls Telnyx itself.
 */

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
  rate_limited: "Too many requests. Wait a moment, then try again.",
  network: "The server could not be reached. Check your connection and try again.",
  internal: "Something went wrong. Try again.",
};

/** The English message for a Telnyx profile error. Invalid input keeps the server's caller-safe detail. */
export function describeTelephonyError(error: unknown): string {
  if (!(error instanceof TelephonyError)) {
    return ERROR_MESSAGES.internal;
  }
  if (error.code === "invalid_input" && error.detail !== "") {
    return `${ERROR_MESSAGES.invalid_input} ${error.detail}`;
  }
  return ERROR_MESSAGES[error.code] ?? ERROR_MESSAGES.internal;
}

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
