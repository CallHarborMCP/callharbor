// Client for the optional OIDC routes. Every call is same-origin. Failures
// map to stable codes so components can show a fixed message and never echo
// server or provider text.

export interface OIDCProvider {
  readonly id: string;
  readonly display_name: string;
}

export type OIDCErrorCode =
  | "state_invalid"
  | "provider_error"
  | "token_invalid"
  | "not_linked"
  | "signin_failed"
  | "identity_in_use"
  | "already_linked"
  | "unavailable"
  | "setup_required";

const oidcErrorMessages: Record<OIDCErrorCode, string> = {
  setup_required: "Finish creating the first administrator account before signing in with a provider.",
  state_invalid: "The sign-in attempt expired or was already used. Start again.",
  provider_error: "The identity provider did not complete sign-in. Try again.",
  token_invalid: "The identity provider's response could not be verified. Try again.",
  not_linked: "This identity is not linked to a CallHarbor account.",
  signin_failed: "Sign-in with this identity provider is not available for this account.",
  identity_in_use: "This identity provider account is already linked to another CallHarbor user.",
  already_linked: "This account already has a linked identity provider account.",
  unavailable: "The identity provider could not be reached. Try again later.",
};

const genericOIDCMessage = "Sign-in did not complete. Try again.";

// oidcErrorMessage maps a callback code from the URL to fixed English text.
// Unknown codes get a generic message, so the URL cannot inject arbitrary text.
export function oidcErrorMessage(code: string | null): string | null {
  if (code === null || code === "") {
    return null;
  }
  return Object.prototype.hasOwnProperty.call(oidcErrorMessages, code)
    ? oidcErrorMessages[code as OIDCErrorCode]
    : genericOIDCMessage;
}

// readAndClearQueryParam returns a query value and removes it from the address
// bar, so a refresh does not repeat the message.
export function readAndClearQueryParam(name: string): string | null {
  const url = new URL(window.location.href);
  const value = url.searchParams.get(name);
  if (value === null) {
    return null;
  }
  url.searchParams.delete(name);
  window.history.replaceState(window.history.state, "", url.pathname + url.search + url.hash);
  return value;
}

export class OIDCRequestError extends Error {
  readonly status: number;
  readonly code: string;

  constructor(status: number, code: string) {
    super(code);
    this.name = "OIDCRequestError";
    this.status = status;
    this.code = code;
  }
}

async function request(path: string, init: RequestInit): Promise<Response> {
  let response: Response;
  try {
    response = await fetch(path, {
      ...init,
      credentials: "same-origin",
      headers: { Accept: "application/json", ...init.headers },
    });
  } catch {
    throw new OIDCRequestError(0, "network");
  }
  return response;
}

async function errorCode(response: Response): Promise<string> {
  const body: unknown = await response.json().catch(() => null);
  if (body && typeof body === "object" && "error" in body) {
    const err = (body as { error?: unknown }).error;
    if (err && typeof err === "object" && "code" in err && typeof (err as { code?: unknown }).code === "string") {
      return (err as { code: string }).code;
    }
  }
  return "internal";
}

// listOIDCProviders returns the configured providers. Any failure resolves to
// an empty list, so a broken OIDC setup never blocks local sign-in.
export async function listOIDCProviders(): Promise<readonly OIDCProvider[]> {
  try {
    const response = await request("/api/oidc/providers", { method: "GET" });
    if (!response.ok) {
      return [];
    }
    const body: unknown = await response.json();
    if (!Array.isArray(body)) {
      return [];
    }
    return body.filter(
      (p): p is OIDCProvider =>
        typeof p === "object" && p !== null && typeof (p as OIDCProvider).id === "string" &&
        typeof (p as OIDCProvider).display_name === "string",
    );
  } catch {
    return [];
  }
}

// providerLoginPath is the full-page sign-in link for a provider. The return
// path must be a same-origin path; the server sanitizes it again.
export function providerLoginPath(id: string, returnTo: string): string {
  return `/api/oidc/${encodeURIComponent(id)}/login?return_to=${encodeURIComponent(returnTo)}`;
}

export async function startOIDCLink(id: string, password: string, csrfToken: string): Promise<string> {
  const response = await request(`/api/oidc/${encodeURIComponent(id)}/link`, {
    method: "POST",
    headers: { "Content-Type": "application/json", "X-CSRF-Token": csrfToken },
    body: JSON.stringify({ password }),
  });
  if (!response.ok) {
    throw new OIDCRequestError(response.status, await errorCode(response));
  }
  const body = (await response.json()) as { authorization_url?: unknown };
  if (typeof body.authorization_url !== "string") {
    throw new OIDCRequestError(response.status, "internal");
  }
  return body.authorization_url;
}

export async function unlinkOwnOIDC(csrfToken: string): Promise<void> {
  const response = await request("/api/oidc/identity", {
    method: "DELETE",
    headers: { "X-CSRF-Token": csrfToken },
  });
  if (!response.ok) {
    throw new OIDCRequestError(response.status, await errorCode(response));
  }
}

export async function unlinkUserOIDC(userId: string, csrfToken: string): Promise<void> {
  const response = await request(`/api/users/${encodeURIComponent(userId)}/oidc`, {
    method: "DELETE",
    headers: { "X-CSRF-Token": csrfToken },
  });
  if (!response.ok) {
    throw new OIDCRequestError(response.status, await errorCode(response));
  }
}
