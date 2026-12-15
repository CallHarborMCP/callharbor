/** Recording opt-in and retention, as the server returns them. */

import { ownValue } from "../lib/ownKey";

export interface RecordingPreference {
  readonly enabled: boolean;
  readonly acknowledged_at: string | null;
  readonly retention_days: number;
}

export interface RetentionPreference {
  readonly recording_retention_days: number;
  readonly transcript_retention_days: number;
  readonly effective_recording_retention_days: number;
  readonly effective_transcript_retention_days: number;
  readonly max_recording_retention_days: number;
  readonly max_transcript_retention_days: number;
  readonly audit_retention_days: number;
}

export interface RetentionInput {
  readonly recording_retention_days: number;
  readonly transcript_retention_days: number;
}

export class PreferenceError extends Error {
  readonly code: string;

  constructor(code: string) {
    super(code);
    this.name = "PreferenceError";
    this.code = code;
  }
}

const ERROR_MESSAGES: Readonly<Record<string, string>> = {
  invalid_input: "The server refused these values. Check that each value is within the limit for this installation.",
  invalid_json: "The request could not be read. Reload the page and try again.",
  unsupported_media_type: "The request could not be sent. Reload the page and try again.",
  unauthenticated: "Your session ended. Sign in again.",
  csrf_invalid: "Your session changed. Reload the page and try again.",
  network: "The server could not be reached. Check your connection and try again.",
  internal: "Something went wrong. Try again.",
};

/** The English message for a settings error. Unknown codes read as internal. */
export function describePreferenceError(error: unknown): string {
  const code = error instanceof PreferenceError ? error.code : "internal";
  return ownValue(ERROR_MESSAGES, code) ?? ERROR_MESSAGES.internal;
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
    throw new PreferenceError("network");
  }
  const parsed: unknown = await response.json().catch(() => null);
  if (!response.ok) {
    const error = (parsed as { error?: { code?: unknown } } | null)?.error;
    throw new PreferenceError(typeof error?.code === "string" ? error.code : "internal");
  }
  return parsed;
}

export async function getRecordingPreference(): Promise<RecordingPreference> {
  return (await call("GET", "/api/preferences/recording", null)) as RecordingPreference;
}

/**
 * Sets the opt-in. Turning recording on must send acknowledged true, which the
 * server requires; turning it off needs no acknowledgement.
 */
export async function setRecordingPreference(csrfToken: string, enabled: boolean, acknowledged: boolean): Promise<RecordingPreference> {
  return (await call("PUT", "/api/preferences/recording", csrfToken, { enabled, acknowledged })) as RecordingPreference;
}

export async function getRetentionPreference(): Promise<RetentionPreference> {
  return (await call("GET", "/api/preferences/retention", null)) as RetentionPreference;
}

export async function setRetentionPreference(csrfToken: string, input: RetentionInput): Promise<RetentionPreference> {
  return (await call("PUT", "/api/preferences/retention", csrfToken, input)) as RetentionPreference;
}
