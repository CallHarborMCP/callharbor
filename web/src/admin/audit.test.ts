import { afterEach, describe, expect, it, vi } from "vitest";
import { listAuditEvents } from "./audit";

function jsonResponse(status: number, body: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const event = {
  id: 1,
  occurred_at: "2026-01-01T00:00:00Z",
  actor_user_id: "a1",
  actor_username: "root",
  actor_role: "admin",
  target_user_id: "",
  target_username: "",
  action: "user.create",
  resource_type: "user",
  resource_id: "u2",
  outcome: "success",
  detail: { note: "<b>kept as text</b>" },
};

describe("listAuditEvents", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("sends only the filters that are set, with the server's names", async () => {
    const fetchMock = vi.fn().mockResolvedValue(jsonResponse(200, { items: [event], next_cursor: null }));
    vi.stubGlobal("fetch", fetchMock);

    await listAuditEvents({
      actorUserId: "a1",
      action: "user.create",
      outcome: "denied",
      since: "2026-01-01T00:00:00Z",
      until: "2026-01-02T00:00:00Z",
      cursor: "c+1",
      limit: 25,
    });
    const url = String(fetchMock.mock.calls[0]?.[0]);
    expect(url.startsWith("/api/v1/audit-events?")).toBe(true);
    const params = new URLSearchParams(url.split("?")[1]);
    expect(params.get("actor_user_id")).toBe("a1");
    expect(params.get("action")).toBe("user.create");
    expect(params.get("outcome")).toBe("denied");
    expect(params.get("since")).toBe("2026-01-01T00:00:00Z");
    expect(params.get("until")).toBe("2026-01-02T00:00:00Z");
    expect(params.get("cursor")).toBe("c+1");
    expect(params.get("limit")).toBe("25");
    expect(params.has("target_user_id")).toBe(false);
  });

  it("requests the bare path when no filters are set", async () => {
    const fetchMock = vi.fn().mockResolvedValue(jsonResponse(200, { items: [], next_cursor: null }));
    vi.stubGlobal("fetch", fetchMock);

    await listAuditEvents();
    expect(fetchMock.mock.calls[0]?.[0]).toBe("/api/v1/audit-events");
  });

  it("returns rows with detail kept as an opaque object and the next cursor", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(200, { items: [event], next_cursor: "next" })));

    const page = await listAuditEvents();
    expect(page.items[0]?.detail).toEqual({ note: "<b>kept as text</b>" });
    expect(page.next_cursor).toBe("next");
  });

  it("maps forbidden to the forbidden code for non-admins", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(403, { error: { code: "forbidden", message: "x" } })));
    await expect(listAuditEvents()).rejects.toMatchObject({ code: "forbidden" });
  });

  it("maps a malformed cursor to invalid_input", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(400, { error: { code: "invalid_input", message: "cursor" } })));
    await expect(listAuditEvents({ cursor: "bad" })).rejects.toMatchObject({ code: "invalid_input" });
  });

  it("rejects a page with an event that does not match", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(200, { items: [{ id: 1 }], next_cursor: null })));
    await expect(listAuditEvents()).rejects.toMatchObject({ code: "internal" });
  });

  it("returns an empty page with no next cursor", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(200, { items: [], next_cursor: null })));
    await expect(listAuditEvents()).resolves.toEqual({ items: [], next_cursor: null });
  });
});
