import { afterEach, describe, expect, it, vi } from "vitest";
import {
  listOIDCProviders,
  oidcErrorMessage,
  OIDCRequestError,
  providerLoginPath,
  readAndClearQueryParam,
  startOIDCLink,
  unlinkOwnOIDC,
  unlinkUserOIDC,
} from "./oidc";

function jsonResponse(status: number, body: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

describe("oidcErrorMessage", () => {
  it("returns null when no code is present", () => {
    expect(oidcErrorMessage(null)).toBeNull();
    expect(oidcErrorMessage("")).toBeNull();
  });

  it("maps every known callback code to fixed text", () => {
    expect(oidcErrorMessage("identity_in_use")).toBe(
      "This identity provider account is already linked to another CallHarbor user.",
    );
    expect(oidcErrorMessage("unavailable")).toBe("The identity provider could not be reached. Try again later.");
    expect(oidcErrorMessage("setup_required")).toBe(
      "Finish creating the first administrator account before signing in with a provider.",
    );
  });

  it("falls back to a generic message for unknown codes, including prototype keys", () => {
    expect(oidcErrorMessage("toString")).toBe("Sign-in did not complete. Try again.");
    expect(oidcErrorMessage("<img src=x>")).toBe("Sign-in did not complete. Try again.");
  });
});

describe("readAndClearQueryParam", () => {
  afterEach(() => {
    window.history.replaceState(null, "", "/");
  });

  it("returns the value and removes only that parameter", () => {
    window.history.replaceState(null, "", "/settings?oidc_linked=1&tab=x#top");

    expect(readAndClearQueryParam("oidc_linked")).toBe("1");
    expect(window.location.search).toBe("?tab=x");
    expect(window.location.hash).toBe("#top");
  });

  it("returns null and leaves the URL alone when the parameter is absent", () => {
    window.history.replaceState(null, "", "/?other=1");

    expect(readAndClearQueryParam("oidc_error")).toBeNull();
    expect(window.location.search).toBe("?other=1");
  });
});

describe("providerLoginPath", () => {
  it("encodes the provider id and the return path", () => {
    expect(providerLoginPath("corp", "/calls?page=2")).toBe(
      "/api/oidc/corp/login?return_to=%2Fcalls%3Fpage%3D2",
    );
  });
});

describe("OIDC API client", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("lists providers and drops malformed entries", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        jsonResponse(200, [{ id: "corp", display_name: "Corp" }, { id: 7 }, null, "x"]),
      ),
    );

    await expect(listOIDCProviders()).resolves.toEqual([{ id: "corp", display_name: "Corp" }]);
  });

  it("resolves to an empty list when the providers call fails or is not an array", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(jsonResponse(500, {})));
    await expect(listOIDCProviders()).resolves.toEqual([]);

    vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(jsonResponse(200, { not: "array" })));
    await expect(listOIDCProviders()).resolves.toEqual([]);

    vi.stubGlobal("fetch", vi.fn().mockRejectedValueOnce(new TypeError("offline")));
    await expect(listOIDCProviders()).resolves.toEqual([]);
  });

  it("returns the authorization URL from a link request with the password and CSRF token", async () => {
    const fetchMock = vi.fn().mockResolvedValue(jsonResponse(200, { authorization_url: "https://idp.example/auth" }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(startOIDCLink("corp", "pw-123", "tok")).resolves.toBe("https://idp.example/auth");
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/oidc/corp/link",
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify({ password: "pw-123" }),
        headers: expect.objectContaining({ "X-CSRF-Token": "tok" }),
      }),
    );
  });

  it("surfaces the server error code from a failed link request", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(jsonResponse(403, { error: { code: "password_invalid" } })),
    );

    const err = await startOIDCLink("corp", "wrong", "tok").catch((e: unknown) => e);
    expect(err).toBeInstanceOf(OIDCRequestError);
    expect((err as OIDCRequestError).code).toBe("password_invalid");
    expect((err as OIDCRequestError).status).toBe(403);
  });

  it("rejects a successful link response that lacks an authorization URL", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(200, {})));

    await expect(startOIDCLink("corp", "pw", "tok")).rejects.toMatchObject({ code: "internal" });
  });

  it("reports a network failure as a network code", async () => {
    vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new TypeError("offline")));

    await expect(unlinkOwnOIDC("tok")).rejects.toMatchObject({ code: "network", status: 0 });
  });

  it("unlinks the caller and the target user with the CSRF token", async () => {
    const fetchMock = vi.fn().mockResolvedValue(new Response(null, { status: 204 }));
    vi.stubGlobal("fetch", fetchMock);

    await unlinkOwnOIDC("tok");
    await unlinkUserOIDC("user-9", "tok");

    expect(fetchMock).toHaveBeenNthCalledWith(
      1,
      "/api/oidc/identity",
      expect.objectContaining({ method: "DELETE", headers: expect.objectContaining({ "X-CSRF-Token": "tok" }) }),
    );
    expect(fetchMock).toHaveBeenNthCalledWith(
      2,
      "/api/users/user-9/oidc",
      expect.objectContaining({ method: "DELETE", headers: expect.objectContaining({ "X-CSRF-Token": "tok" }) }),
    );
  });

  it("maps a 409 password_required unlink to its code", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(409, { error: { code: "password_required" } })));

    await expect(unlinkOwnOIDC("tok")).rejects.toMatchObject({ code: "password_required", status: 409 });
  });
});
