import {
  HANDSHAKE_MAX_SECONDS,
  HANDSHAKE_MIN_SECONDS,
  MAX_ENDPOINT,
  MAX_INSTRUCTIONS,
  MAX_MODEL,
  MAX_NAME,
  MAX_VOICE,
  MIN_ENDPOINT,
  validateEndpoint,
  type AIProfile,
  type AIProfileWrite,
  type AIProtocol,
  type CredentialSource,
  type ModelSource,
} from "./profiles";

/** The only protocol a ChatGPT account can use: GPT-Live over WebSocket. */
export const CHATGPT_PROTOCOL: AIProtocol = "live_ws";

/** The documented GPT-Live endpoint, pre-filled for a ChatGPT profile when the endpoint is empty. */
export const CHATGPT_DEFAULT_ENDPOINT = "wss://api.openai.com/v1/live/sessions";

/** One custom header row. The value is write-only: stored values are never shown. */
export interface HeaderDraft {
  readonly name: string;
  readonly value: string;
}

/**
 * The editable state of the form. headers is null on edit when the stored
 * header set is kept, so the request omits the field and the server keeps it.
 */
export interface ProfileDraft {
  readonly name: string;
  readonly protocol: AIProtocol;
  readonly credentialSource: CredentialSource;
  /** "discovered" only while the model is the one picked from the ChatGPT list; any edit makes it "manual". */
  readonly modelSource: ModelSource;
  readonly endpoint: string;
  readonly model: string;
  readonly voice: string;
  readonly instructions: string;
  readonly timeout: string;
  readonly apiKey: string;
  readonly removeKey: boolean;
  readonly headers: readonly HeaderDraft[] | null;
}

export type ProfileDraftErrors = Partial<Record<"name" | "endpoint" | "model" | "voice" | "instructions" | "timeout" | "headers", string>>;

/** Shown when calls would be refused: several profiles and none is the default. */
export const NO_DEFAULT_WARNING = "Calls are refused until you choose a default AI profile.";

/**
 * Calls are refused when the owner has more than one profile and none is the
 * default (ai_profile_ambiguous). A single profile needs no default.
 */
export function needsDefault(profiles: readonly AIProfile[]): boolean {
  return profiles.length >= 2 && !profiles.some((profile) => profile.is_default);
}

/** The HTTP token rule for header names (RFC 9110 "token"). */
const HEADER_NAME = /^[!#$%&'*+.^_`|~0-9A-Za-z-]+$/;

export function emptyDraft(protocol: AIProtocol = "realtime_ws"): ProfileDraft {
  return {
    name: "",
    protocol,
    credentialSource: "api_key",
    modelSource: "manual",
    endpoint: "",
    model: "",
    voice: "",
    instructions: "",
    timeout: "10",
    apiKey: "",
    removeKey: false,
    headers: [],
  };
}

/** The draft an edit form starts from. Stored header values are never loaded, so headers starts as "keep". */
export function draftFromProfile(profile: AIProfile): ProfileDraft {
  return {
    name: profile.name,
    protocol: profile.protocol,
    credentialSource: profile.credential_source,
    modelSource: profile.model_source,
    endpoint: profile.endpoint_url,
    model: profile.model,
    voice: profile.voice,
    instructions: profile.instructions,
    timeout: String(profile.handshake_timeout_seconds),
    apiKey: "",
    removeKey: false,
    headers: null,
  };
}

/** Byte length, because the server limits instructions in bytes. */
export function byteLength(text: string): number {
  return new TextEncoder().encode(text).length;
}

/**
 * Length in Unicode code points. The server counts runes (utf8.RuneCountInString),
 * so the client must count the same way; UTF-16 length would differ for emoji.
 */
export function codePointLength(text: string): number {
  return [...text].length;
}

/** Checks the draft the way the server does, so most mistakes are caught before a request. */
export function validateDraft(draft: ProfileDraft): ProfileDraftErrors {
  const errors: ProfileDraftErrors = {};
  const name = draft.name.trim();
  if (name === "") {
    errors.name = "Enter a profile name.";
  } else if (codePointLength(name) > MAX_NAME) {
    errors.name = `The name must be at most ${MAX_NAME} characters.`;
  }
  const endpoint = draft.endpoint.trim();
  const endpointError = validateEndpoint(endpoint);
  if (endpointError !== null) {
    errors.endpoint = endpointError;
  } else if (codePointLength(endpoint) < MIN_ENDPOINT || codePointLength(endpoint) > MAX_ENDPOINT) {
    errors.endpoint = `The endpoint must be between ${MIN_ENDPOINT} and ${MAX_ENDPOINT} characters.`;
  }
  const model = draft.model.trim();
  if (model === "") {
    errors.model = "Enter the model.";
  } else if (codePointLength(model) > MAX_MODEL) {
    errors.model = `The model must be at most ${MAX_MODEL} characters.`;
  }
  const voice = draft.voice.trim();
  if (voice === "") {
    errors.voice = "Enter the voice.";
  } else if (codePointLength(voice) > MAX_VOICE) {
    errors.voice = `The voice must be at most ${MAX_VOICE} characters.`;
  }
  if (byteLength(draft.instructions) > MAX_INSTRUCTIONS) {
    errors.instructions = `Instructions must be at most ${MAX_INSTRUCTIONS} bytes.`;
  }
  const seconds = Number(draft.timeout);
  // The timeout is always sent. 0 is not "use the default": the server rejects it, so only 2..30 pass.
  if (draft.timeout.trim() === "" || !Number.isInteger(seconds) || seconds < HANDSHAKE_MIN_SECONDS || seconds > HANDSHAKE_MAX_SECONDS) {
    errors.timeout = `Enter a whole number of seconds from ${HANDSHAKE_MIN_SECONDS} to ${HANDSHAKE_MAX_SECONDS}.`;
  }
  if (draft.headers !== null) {
    const headerError = validateHeaders(draft.headers);
    if (headerError !== null) {
      errors.headers = headerError;
    }
  }
  return errors;
}

/** Mirrors MaxHeaders in internal/realtime/session.go. */
export const MAX_HEADERS = 16;

/** Mirrors MaxHeaderValue in internal/realtime/session.go, in bytes. */
export const MAX_HEADER_VALUE = 1024;

/**
 * Headers CallHarbor sets or forbids on the provider handshake. Mirrors reservedHeaders in
 * internal/realtime/session.go; the server compares canonical names, so the client compares
 * case-insensitively.
 */
export const RESERVED_HEADERS: ReadonlySet<string> = new Set([
  "authorization",
  "connection",
  "content-length",
  "host",
  "sec-websocket-accept",
  "sec-websocket-extensions",
  "sec-websocket-key",
  "sec-websocket-protocol",
  "sec-websocket-version",
  "te",
  "trailer",
  "transfer-encoding",
  "upgrade",
]);

/** The canonical HTTP form of a header name, as Go's CanonicalHeaderKey writes it: "x-team" becomes "X-Team". */
function canonicalHeaderName(name: string): string {
  return name
    .split("-")
    .map((part) => (part === "" ? part : part.charAt(0).toUpperCase() + part.slice(1).toLowerCase()))
    .join("-");
}

function validateHeaders(headers: readonly HeaderDraft[]): string | null {
  if (headers.length > MAX_HEADERS) {
    return `Use at most ${MAX_HEADERS} custom headers. Remove ${headers.length - MAX_HEADERS} to save.`;
  }
  const seen = new Set<string>();
  for (const header of headers) {
    const name = header.name.trim();
    if (name === "") {
      return "Each header needs a name, or remove the empty row.";
    }
    if (!HEADER_NAME.test(name)) {
      return `The header name "${name}" contains characters that are not allowed.`;
    }
    const lower = name.toLowerCase();
    if (RESERVED_HEADERS.has(lower)) {
      const display = canonicalHeaderName(name);
      return lower === "authorization"
        ? `${display} is set by CallHarbor from the API key; remove this header.`
        : `${display} is reserved by CallHarbor and cannot be set here; remove this header.`;
    }
    if (seen.has(lower)) {
      return `The header "${name}" is listed more than once.`;
    }
    seen.add(lower);
    if (/[\r\n\0]/.test(header.value)) {
      return `The value of "${name}" contains a line break.`;
    }
    if (byteLength(header.value) > MAX_HEADER_VALUE) {
      return `The value of "${name}" must be at most ${MAX_HEADER_VALUE} bytes.`;
    }
  }
  return null;
}

export function hasDraftErrors(errors: ProfileDraftErrors): boolean {
  return Object.values(errors).some((message) => message !== undefined);
}

/**
 * The handshake timeout to send. validateDraft refuses anything outside 2..30 before a save,
 * so this only defends the request itself: an out-of-range or unreadable value is never sent
 * (the server rejects 0 instead of applying the default), and the default of 10 is used.
 */
export function sendableTimeout(text: string): number {
  const seconds = Number(text);
  if (text.trim() !== "" && Number.isInteger(seconds) && seconds >= HANDSHAKE_MIN_SECONDS && seconds <= HANDSHAKE_MAX_SECONDS) {
    return seconds;
  }
  return 10;
}

/**
 * The request body for a save. Omitted fields keep the stored value on update:
 * an empty key keeps the key, removeKey sends api_secret_id null, and headers
 * null omits the header set.
 */
export function buildWrite(draft: ProfileDraft): AIProfileWrite {
  const chatgpt = draft.credentialSource === "chatgpt";
  const write: { -readonly [K in keyof AIProfileWrite]: AIProfileWrite[K] } = {
    name: draft.name.trim(),
    // A ChatGPT profile is always GPT-Live; the selector is disabled, so the draft cannot disagree.
    protocol: chatgpt ? CHATGPT_PROTOCOL : draft.protocol,
    endpoint_url: draft.endpoint.trim(),
    model: draft.model.trim(),
    voice: draft.voice.trim(),
    instructions: draft.instructions,
    handshake_timeout_seconds: sendableTimeout(draft.timeout),
    // Sent on every save, so switching an edited profile back to an API key is stored too.
    credential_source: draft.credentialSource,
    model_source: draft.modelSource,
  };
  // A ChatGPT profile sends no key fields: the server uses the owner's ChatGPT connection and clears any stored key.
  if (!chatgpt) {
    const key = draft.apiKey.trim();
    if (draft.removeKey) {
      write.api_secret_id = null;
    } else if (key !== "") {
      write.api_key = key;
    }
  }
  if (draft.headers !== null) {
    const headers: Record<string, string> = {};
    for (const header of draft.headers) {
      headers[header.name.trim()] = header.value;
    }
    write.headers = headers;
  }
  return write;
}
