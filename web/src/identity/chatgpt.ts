import { ownValue } from "../lib/ownKey";

/** The connection status. "not_connected" is the value when the account has never signed in. */
export type ChatGPTStatus = "not_connected" | "connected" | "reauth_required" | "plan_usage_disabled" | "disconnected";

export interface ChatGPTConnection {
  readonly status: ChatGPTStatus;
  readonly email: string | null;
  readonly connected_at: string | null;
  readonly access_expires_at: string | null;
  readonly plan_usage_enabled: boolean;
}

export interface ChatGPTAuthorization {
  readonly authorization_url: string;
  readonly redirect_uri: string;
  readonly expires_at: string;
}

export type RemoteRevocation = "confirmed" | "unconfirmed" | "not_needed";

export interface DisconnectResult {
  readonly connection: ChatGPTConnection;
  readonly remote_revocation: RemoteRevocation;
}

export interface ChatGPTModel {
  readonly id: string;
  readonly display_name: string;
}

export interface ChatGPTModelList {
  readonly models: readonly ChatGPTModel[];
  readonly fetched_at: string;
  readonly voice_capability: "unverified";
}

/** The server's v1 error codes, plus "network" for a request that never got a response. */
export class ChatGPTError extends Error {
  readonly code: string;

  constructor(code: string) {
    super(code);
    this.name = "ChatGPTError";
    this.code = code;
  }
}

const MESSAGES: Readonly<Record<string, string>> = {
  invalid_input: "That sign-in could not be completed. Start again.",
  conflict: "This ChatGPT account is different from the one this installation was connected to. Sign in with the original account, or disconnect first.",
  rate_limited: "Too many sign-in attempts. Wait a few minutes, then try again.",
  unavailable: "ChatGPT could not be reached right now. Try again in a moment.",
  unauthenticated: "Your session ended. Sign in again.",
  forbidden: "Your session changed. Reload the page and try again.",
  not_found: "The ChatGPT connection no longer exists. Reload the page and try again.",
  network: "The server could not be reached. Check your connection and try again.",
  internal: "Something went wrong. Try again.",
};

/** The English message for a ChatGPT account error. The server's text is never shown. Unknown codes read as internal. */
export function describeChatGPTError(error: unknown): string {
  if (error instanceof ChatGPTError) {
    return ownValue(MESSAGES, error.code) ?? MESSAGES.internal;
  }
  return MESSAGES.internal;
}

/** Shown after a disconnect when the ChatGPT side could not confirm the revocation. */
export const UNCONFIRMED_REVOCATION_MESSAGE =
  "CallHarbor signed out, but ChatGPT did not confirm that the connection was removed. To finish, open ChatGPT Settings and disconnect CallHarbor there.";

const BASE = "/api/v1/chatgpt-connection";

/** The id of the ChatGPT account section and its heading, so another section can link to it. */
export const CHATGPT_SECTION_ID = "chatgpt-account";

/** Moves focus to the ChatGPT account heading. Focusing scrolls it into view. */
export function focusChatGPTAccount(): void {
  document.getElementById(`${CHATGPT_SECTION_ID}-heading`)?.focus();
}

/** The one place a ChatGPT account can be authorized to plan usage in this browser. */
export const CHATGPT_USAGE_URL = "https://chatgpt.com/settings/usage";

const STATUS_CODES: Readonly<Record<string, string>> = {
  "400": "invalid_input",
  "401": "unauthenticated",
  "403": "forbidden",
  "404": "not_found",
  "409": "conflict",
  "429": "rate_limited",
  "503": "unavailable",
};

/** The server's error code when it is in the known vocabulary, otherwise the code implied by the status. */
function errorCode(status: number, body: unknown): string {
  if (typeof body === "object" && body !== null && "error" in body) {
    const error = (body as { error?: { code?: unknown } }).error;
    if (typeof error?.code === "string" && Object.hasOwn(MESSAGES, error.code)) {
      return error.code;
    }
  }
  return ownValue(STATUS_CODES, String(status)) ?? "internal";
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
    throw new ChatGPTError("network");
  }
  if (response.status === 204) {
    return undefined;
  }
  const parsed: unknown = await response.json().catch(() => null);
  if (!response.ok) {
    throw new ChatGPTError(errorCode(response.status, parsed));
  }
  return parsed;
}

/** GET the signed-in user's ChatGPT connection. */
export async function getChatGPTConnection(): Promise<ChatGPTConnection> {
  return (await call("GET", BASE, null)) as ChatGPTConnection;
}

/** POST an authorize attempt. The response holds the URL to open in a new tab. */
export async function startChatGPTAuthorization(csrfToken: string): Promise<ChatGPTAuthorization> {
  return (await call("POST", `${BASE}/authorize`, csrfToken, {})) as ChatGPTAuthorization;
}

/** POST the full callback address the browser could not open. The server validates it and finishes sign-in. */
export async function finishChatGPTSignIn(csrfToken: string, callbackUrl: string): Promise<ChatGPTConnection> {
  return (await call("POST", `${BASE}/callback`, csrfToken, { callback_url: callbackUrl })) as ChatGPTConnection;
}

/** DELETE the connection. remote_revocation says whether ChatGPT confirmed the sign-out. */
export async function disconnectChatGPT(csrfToken: string): Promise<DisconnectResult> {
  return (await call("DELETE", BASE, csrfToken)) as DisconnectResult;
}

/** GET the models this ChatGPT account can use. A fresh fetch each call, in the server's order. */
export async function listChatGPTModels(): Promise<ChatGPTModelList> {
  return (await call("GET", `${BASE}/models`, null)) as ChatGPTModelList;
}
