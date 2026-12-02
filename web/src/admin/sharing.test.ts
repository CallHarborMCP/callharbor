import { afterEach, describe, expect, it, vi } from "vitest";
import { grantProfile, listGrants, revokeProfileGrant } from "./sharing";
import { revokeUserSessions } from "./users";

function jsonResponse(status: number, body: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const grant = { user_id: "u2", granted_by: "admin", created_at: "2026-01-01T00:00:00Z" };

describe("profile grants", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("lists AI and telephony grants on their own routes", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(jsonResponse(200, { grants: [grant] }))
      .mockResolvedValueOnce(jsonResponse(200, { grants: [grant] }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(listGrants("ai", "p1")).resolves.toEqual([grant]);
    await expect(listGrants("telephony", "t1")).resolves.toEqual([grant]);
    expect(fetchMock.mock.calls[0]?.[0]).toBe("/api/v1/ai-profiles/p1/grants");
    expect(fetchMock.mock.calls[1]?.[0]).toBe("/api/v1/telephony-profiles/t1/grants");
  });

  it("rejects a grant list whose entries do not match", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(200, { grants: [{ user_id: "u2" }] })));
    await expect(listGrants("ai", "p1")).rejects.toMatchObject({ code: "internal" });
  });

  it("grants and revokes with CSRF, encoding both ids", async () => {
    const fetchMock = vi.fn().mockResolvedValue(new Response(null, { status: 204 }));
    vi.stubGlobal("fetch", fetchMock);

    await grantProfile("tok", "ai", "p/1", "u 2");
    await revokeProfileGrant("tok", "telephony", "t1", "u2");

    expect(fetchMock.mock.calls[0]?.[0]).toBe("/api/v1/ai-profiles/p%2F1/grants/u%202");
    expect(fetchMock.mock.calls[0]?.[1]).toMatchObject({ method: "PUT", headers: { Accept: "application/json", "X-CSRF-Token": "tok" } });
    expect(fetchMock.mock.calls[1]?.[0]).toBe("/api/v1/telephony-profiles/t1/grants/u2");
    expect(fetchMock.mock.calls[1]?.[1]).toMatchObject({ method: "DELETE" });
  });

  it("maps a non-owner grant attempt to not_found", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(404, { error: { code: "not_found", message: "x" } })));
    await expect(grantProfile("tok", "ai", "p1", "u2")).rejects.toMatchObject({ code: "not_found" });
  });

  it("maps an unknown recipient to invalid_input", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(400, { error: { code: "invalid_input", message: "grantee" } })));
    await expect(grantProfile("tok", "telephony", "t1", "nobody")).rejects.toMatchObject({ code: "invalid_input" });
  });
});

describe("revokeUserSessions", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("posts with CSRF and returns the revoke counts", async () => {
    const counts = { sessions_revoked: 2, oauth_grants_revoked: 1 };
    const fetchMock = vi.fn().mockResolvedValue(jsonResponse(200, counts));
    vi.stubGlobal("fetch", fetchMock);

    await expect(revokeUserSessions("tok", "u1")).resolves.toEqual(counts);
    expect(fetchMock.mock.calls[0]?.[0]).toBe("/api/v1/users/u1/sessions/revoke");
    expect(fetchMock.mock.calls[0]?.[1]).toMatchObject({ method: "POST", headers: expect.objectContaining({ "X-CSRF-Token": "tok" }) });
  });

  it("maps a forbidden revoke to forbidden", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(403, { error: { code: "forbidden", message: "x" } })));
    await expect(revokeUserSessions("tok", "u1")).rejects.toMatchObject({ code: "forbidden" });
  });

  it("rejects a response without the counts", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(200, { sessions_revoked: 2 })));
    await expect(revokeUserSessions("tok", "u1")).rejects.toMatchObject({ code: "internal" });
  });
});
