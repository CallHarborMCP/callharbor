export type AIProtocol = "realtime_ws" | "live_ws";
export type ConnectivityStatus = "unknown" | "verified" | "failed";

export const PROTOCOL_LABELS: Record<AIProtocol, string> = {
  realtime_ws: "Realtime (WebSocket)",
  live_ws: "GPT-Live (WebSocket)",
};

export const MAX_INSTRUCTIONS = 8192;
export const HANDSHAKE_MIN_SECONDS = 2;
export const HANDSHAKE_MAX_SECONDS = 30;
export const HANDSHAKE_DEFAULT_SECONDS = 10;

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
  readonly header_names: readonly string[];
  readonly handshake_timeout_seconds: number;
  readonly is_default: boolean;
  readonly connectivity_status: ConnectivityStatus;
  readonly connectivity_reason: string;
  readonly connectivity_checked_at: string | null;
  readonly created_at: string;
  readonly updated_at: string;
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
  invalid_input: "The server rejected the profile. Check the endpoint, model, voice, timeout and headers.",
  invalid_json: "The request could not be read. Reload the page and try again.",
  unsupported_media_type: "The request could not be sent. Reload the page and try again.",
  conflict: "The profile could not be saved. A profile with this name may already exist, or it changed. Check and try again.",
  secrets_unavailable: "The server cannot store API keys right now. Ask the administrator to check the master key.",
  not_found: "This profile no longer exists. Return to the list and try again.",
  rate_limited: "Another connection check is running. Wait a moment, then try again.",
  in_use: "This profile is used by a call and cannot be deleted.",
  unauthenticated: "Your session ended. Sign in again.",
  csrf_invalid: "Your session changed. Reload the page and try again.",
  network: "The server could not be reached. Check your connection and try again.",
  internal: "Something went wrong. Try again.",
};

/** The English message for an error from an AI profile request. Unknown codes read as internal. */
export function describeProfileError(error: unknown): string {
  const code = error instanceof AIProfileError ? error.code : "internal";
  return ERROR_MESSAGES[code] ?? ERROR_MESSAGES.internal;
}

/** The English explanation for a failed check, from a fixed reason code. */
export function connectivityReasonMessage(reason: string): string {
  return REASON_MESSAGES[reason] ?? "The connection check failed.";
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

  constructor(code: string) {
    super(code);
    this.name = "AIProfileError";
    this.code = code;
  }
}

function extractCode(body: unknown): string {
  if (typeof body === "object" && body !== null && "error" in body) {
    const error = (body as { error?: { code?: unknown } }).error;
    if (typeof error?.code === "string") {
      return error.code;
    }
  }
  return "internal";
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
    throw new AIProfileError(extractCode(parsed));
  }
  return parsed;
}

function profilePath(id: string): string {
  return `/api/ai-profiles/${encodeURIComponent(id)}`;
}

export async function listAIProfiles(): Promise<readonly AIProfile[]> {
  const body = (await call("GET", "/api/ai-profiles", null)) as { profiles?: AIProfile[] } | null;
  return body?.profiles ?? [];
}

export async function createAIProfile(csrfToken: string, input: AIProfileWrite): Promise<AIProfile> {
  return (await call("POST", "/api/ai-profiles", csrfToken, input)) as AIProfile;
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
