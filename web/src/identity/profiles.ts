import { ownValue } from "../lib/ownKey";

export type AIProtocol = "realtime_ws" | "live_ws";
export type ConnectivityStatus = "unknown" | "verified" | "failed";
/** "chatgpt" profiles use the owner's ChatGPT account instead of a stored API key. */
export type CredentialSource = "api_key" | "chatgpt";
/** "discovered" means the model was picked from the ChatGPT account's list. */
export type ModelSource = "manual" | "discovered";

export const PROTOCOL_LABELS: Record<AIProtocol, string> = {
  realtime_ws: "Realtime (WebSocket)",
  live_ws: "GPT-Live (WebSocket)",
};

export const MAX_INSTRUCTIONS = 8192;
export const HANDSHAKE_MIN_SECONDS = 2;
export const HANDSHAKE_MAX_SECONDS = 30;
export const HANDSHAKE_DEFAULT_SECONDS = 10;

// Mirror the server limits (internal/storage/ai_profiles.go). The server counts
// Unicode code points, so the client counts code points too, not UTF-16 units.
export const MAX_NAME = 128;
export const MAX_MODEL = 256;
export const MAX_VOICE = 128;
export const MIN_ENDPOINT = 8;
export const MAX_ENDPOINT = 2048;

/** One AI profile as the server returns it. It never carries a key or a header value. */
export interface AIProfile {
  readonly id: string;
  readonly name: string;
  readonly protocol: AIProtocol;
  readonly primary_transport: "websocket";
  readonly endpoint_url: string;
  readonly model: string;
  readonly voice: string;
  readonly instructions: string;
  readonly has_api_key: boolean;
  readonly credential_source: CredentialSource;
  readonly model_source: ModelSource;
  readonly header_names: readonly string[];
  readonly handshake_timeout_seconds: number;
  readonly is_default: boolean;
  readonly connectivity_status: ConnectivityStatus;
  readonly connectivity_reason: string;
  readonly connectivity_checked_at: string | null;
  readonly created_at: string;
  readonly updated_at: string;
  /**
   * "owner" for profiles the caller owns, "granted" for profiles an administrator shared with
   * the caller. The list returns both. A granted profile carries no endpoint, headers, key state
   * or instructions, so the owner-only fields above are empty for it.
   */
  readonly access?: "owner" | "granted";
  /** True when this is the installation default. Set on granted profiles too. */
  readonly is_installation_default?: boolean;
}

/**
 * The write body. Omitted fields keep the stored value on update:
 * api_key omitted keeps the key, api_secret_id null removes it, and headers
 * omitted keeps the stored header set. The client never sends an id.
 */
export interface AIProfileWrite {
  readonly name: string;
  readonly protocol: AIProtocol;
  readonly endpoint_url: string;
  readonly model: string;
  readonly voice: string;
  readonly instructions: string;
  readonly handshake_timeout_seconds: number;
  readonly api_key?: string;
  readonly api_secret_id?: null;
  readonly headers?: Readonly<Record<string, string>>;
  /** Omitted on create means api_key; omitted on update keeps the stored value. */
  readonly credential_source?: CredentialSource;
  /** Omitted on create means manual; omitted on update keeps the stored value. */
  readonly model_source?: ModelSource;
}

export interface ValidationResult {
  readonly profile_id: string;
  readonly connectivity_status: ConnectivityStatus;
  readonly connectivity_reason: string;
  readonly checked_at: string;
}

const REASON_MESSAGES: Readonly<Record<string, string>> = {
  no_api_key: "No API key is stored for this profile. Add a key and save the profile.",
  secrets_unavailable: "The server cannot open stored keys. Ask the administrator to check the master key.",
  endpoint_blocked: "The endpoint resolves to a private address that this server does not allow.",
  unreachable: "The endpoint could not be reached.",
  timeout: "The endpoint did not finish the handshake in time.",
  auth_rejected: "The provider rejected the API key.",
  not_websocket: "The endpoint did not accept a WebSocket connection. Check the URL.",
  protocol_mismatch: "The endpoint speaks a different protocol from the one this profile selects.",
  capability_mismatch: "The endpoint cannot meet the audio requirements of this protocol.",
  provider_rejected: "The provider rejected the session during startup.",
  chatgpt_not_connected: "Connect your ChatGPT account first.",
  chatgpt_reauth_required: "Sign in with ChatGPT again.",
};

/** The status badge text. */
export function connectivityBadge(status: ConnectivityStatus): string {
  switch (status) {
    case "verified":
      return "Verified";
    case "failed":
      return "Failed";
    default:
      return "Not checked";
  }
}

const ERROR_MESSAGES: Readonly<Record<string, string>> = {
  // The v1 error envelope codes. The server's message is shown when it is present.
  invalid_input: "The server rejected the profile. Check the endpoint, model, voice, timeout and headers.",
  conflict: "The profile could not be saved. A profile with this name may already exist, or it changed. Check and try again.",
  forbidden: "Your session changed. Reload the page and try again.",
  not_found: "This profile no longer exists. Return to the list and try again.",
  unavailable: "The server cannot complete this request right now. Ask the administrator to check the server settings.",
  rate_limited: "Another connection check is running. Wait a moment, then try again.",
  unauthenticated: "Your session ended. Sign in again.",
  network: "The server could not be reached. Check your connection and try again.",
  internal: "Something went wrong. Try again.",
};

/**
 * The English message for an error from an AI profile request. The server's
 * fixed message is shown when it sent one, because it is safe to display. Unknown
 * codes read as internal.
 */
export function describeProfileError(error: unknown): string {
  if (!(error instanceof AIProfileError)) {
    return ERROR_MESSAGES.internal;
  }
  if (error.serverMessage !== "") {
    return error.serverMessage;
  }
  return ownValue(ERROR_MESSAGES, error.code) ?? ERROR_MESSAGES.internal;
}

/** The English explanation for a failed check, from a fixed reason code. */
export function connectivityReasonMessage(reason: string): string {
  return ownValue(REASON_MESSAGES, reason) ?? "The connection check failed.";
}

/** Client-side endpoint rule. The server enforces the same rule on save. */
export function validateEndpoint(raw: string): string | null {
  let url: URL;
  try {
    url = new URL(raw);
  } catch {
    return "Enter a valid WebSocket URL.";
  }
  if (url.protocol === "wss:") {
    return null;
  }
  if (url.protocol === "ws:") {
    const loopback = ["localhost", "127.0.0.1", "[::1]"].includes(url.hostname);
    return loopback ? null : "Plain ws endpoints must be loopback. Use wss.";
  }
  return "Endpoint must use wss.";
}

export class AIProfileError extends Error {
  readonly code: string;
  /** The server's fixed English message. The server never echoes input or secrets in it. */
  readonly serverMessage: string;

  constructor(code: string, serverMessage = "") {
    super(code);
    this.name = "AIProfileError";
    this.code = code;
    this.serverMessage = serverMessage;
  }
}

function extractError(body: unknown): { code: string; message: string } {
  if (typeof body === "object" && body !== null && "error" in body) {
    const error = (body as { error?: { code?: unknown; message?: unknown } }).error;
    if (typeof error?.code === "string") {
      return { code: error.code, message: typeof error.message === "string" ? error.message : "" };
    }
  }
  return { code: "internal", message: "" };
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
    throw new AIProfileError("network");
  }
  if (response.status === 204) {
    return undefined;
  }
  const parsed: unknown = await response.json().catch(() => null);
  if (!response.ok) {
    const { code, message } = extractError(parsed);
    throw new AIProfileError(code, message);
  }
  return parsed;
}

/** The versioned route. The deprecated /api/ai-profiles alias is not used by the client. */
const BASE = "/api/v1/ai-profiles";

function profilePath(id: string): string {
  return `${BASE}/${encodeURIComponent(id)}`;
}

export async function listAIProfiles(): Promise<readonly AIProfile[]> {
  const body = (await call("GET", BASE, null)) as { profiles?: AIProfile[] } | null;
  return body?.profiles ?? [];
}

export async function createAIProfile(csrfToken: string, input: AIProfileWrite): Promise<AIProfile> {
  return (await call("POST", BASE, csrfToken, input)) as AIProfile;
}

export async function updateAIProfile(csrfToken: string, id: string, input: AIProfileWrite): Promise<AIProfile> {
  return (await call("PUT", profilePath(id), csrfToken, input)) as AIProfile;
}

export async function deleteAIProfile(csrfToken: string, id: string): Promise<void> {
  await call("DELETE", profilePath(id), csrfToken);
}

export async function setDefaultAIProfile(csrfToken: string, id: string): Promise<AIProfile> {
  return (await call("PUT", `${profilePath(id)}/default`, csrfToken)) as AIProfile;
}

export async function validateAIProfile(csrfToken: string, id: string): Promise<ValidationResult> {
  return (await call("POST", `${profilePath(id)}/validate`, csrfToken)) as ValidationResult;
}
