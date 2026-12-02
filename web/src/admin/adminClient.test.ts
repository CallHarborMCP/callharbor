import { afterEach, describe, expect, it, vi } from "vitest";
import {
  AdminApiError,
  adminRequest,
  buildQuery,
  describeAdminError,
  pathId,
  validateReason,
} from "./adminClient";

function jsonResponse(status: number, body: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

describe("adminRequest", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("sends same-origin credentials, Accept, and CSRF on mutations", async () => {
    const fetchMock = vi.fn().mockResolvedValue(jsonResponse(200, { ok: true }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(adminRequest("PUT", "/api/v1/x", { csrfToken: "tok", body: { a: 1 } })).resolves.toEqual({ ok: true });
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/v1/x",
      expect.objectContaining({
        method: "PUT",
        credentials: "same-origin",
        body: JSON.stringify({ a: 1 }),
        headers: { Accept: "application/json", "X-CSRF-Token": "tok", "Content-Type": "application/json" },
      }),
    );
  });

  it("sends no CSRF header on reads", async () => {
    const fetchMock = vi.fn().mockResolvedValue(jsonResponse(200, {}));
    vi.stubGlobal("fetch", fetchMock);

    await adminRequest("GET", "/api/v1/x");
    expect(fetchMock.mock.calls[0]?.[1]?.headers).toEqual({ Accept: "application/json" });
  });

  it("returns undefined for 204", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(null, { status: 204 })));
    await expect(adminRequest("DELETE", "/api/v1/x", { csrfToken: "tok" })).resolves.toBeUndefined();
  });

  it("maps the server error envelope code", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(400, { error: { code: "invalid_input", message: "secret detail" } })));
    await expect(adminRequest("GET", "/api/v1/x")).rejects.toMatchObject({ code: "invalid_input" });
  });

  it("maps 403 to forbidden when the body has no known code", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response("nope", { status: 403 })));
    await expect(adminRequest("GET", "/api/v1/x")).rejects.toMatchObject({ code: "forbidden" });
  });

  it("maps an unknown error code to internal, never the raw code", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(500, { error: { code: "database exploded" } })));
    await expect(adminRequest("GET", "/api/v1/x")).rejects.toMatchObject({ code: "internal" });
  });

  it("maps a network failure to network", async () => {
    vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new TypeError("offline")));
    await expect(adminRequest("GET", "/api/v1/x")).rejects.toMatchObject({ code: "network" });
  });

  it("rethrows an abort so the caller can ignore it", async () => {
    vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new DOMException("stopped", "AbortError")));
    await expect(adminRequest("GET", "/api/v1/x")).rejects.toMatchObject({ name: "AbortError" });
  });
});

describe("describeAdminError", () => {
  it("returns fixed copy for each known code", () => {
    expect(describeAdminError(new AdminApiError("forbidden"))).toMatch(/not allowed/);
    expect(describeAdminError(new AdminApiError("network"))).toMatch(/could not be reached/);
  });

  it("maps the identity clients' errors by their server code", () => {
    const forbidden = Object.assign(new Error("forbidden"), { code: "forbidden" });
    expect(describeAdminError(forbidden)).toMatch(/not allowed/);
    expect(describeAdminError(Object.assign(new Error("network"), { code: "network" }))).toMatch(/could not be reached/);
  });

  it("returns the internal copy for an error code it does not know", () => {
    expect(describeAdminError(Object.assign(new Error("x"), { code: "not_a_code" }))).toBe(describeAdminError(new AdminApiError("internal")));
  });

  it("returns the internal copy for anything else", () => {
    expect(describeAdminError(new Error("raw server text"))).toBe(describeAdminError(new AdminApiError("internal")));
  });
});

describe("validateReason", () => {
  it("trims and accepts 3 to 200 characters", () => {
    expect(validateReason("  support ticket  ")).toBe("support ticket");
    expect(validateReason("abc")).toBe("abc");
    expect(validateReason("a".repeat(200))).toHaveLength(200);
  });

  it("rejects short, long and control-character reasons before any request", () => {
    expect(() => validateReason("ab")).toThrow(AdminApiError);
    expect(() => validateReason("   ")).toThrow(AdminApiError);
    expect(() => validateReason("a".repeat(201))).toThrow(AdminApiError);
    expect(() => validateReason("bad\nreason")).toThrow(AdminApiError);
    expect(() => validateReason("bad\u0085reason")).toThrow(AdminApiError);
  });

  it("counts code points, not UTF-16 units", () => {
    expect(validateReason("ééé")).toBe("ééé");
    expect(() => validateReason("😀".repeat(201))).toThrow(AdminApiError);
  });
});

describe("buildQuery and pathId", () => {
  it("encodes keys and values and drops empty ones", () => {
    expect(buildQuery({ reason: "a & b", cursor: undefined, q: "", limit: 5 })).toBe("?reason=a%20%26%20b&limit=5");
    expect(buildQuery({})).toBe("");
  });

  it("encodes path ids and rejects empty ids", () => {
    expect(pathId("a/b")).toBe("a%2Fb");
    expect(() => pathId("")).toThrow(AdminApiError);
  });
});
