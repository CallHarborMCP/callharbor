import { afterEach, describe, expect, it, vi } from "vitest";
import { CallsApiError, getCall, getCallStats, listCalls, type Call, type CallStats } from "./api";

function jsonResponse(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

function call(overrides: Partial<Call> = {}): Call {
  return {
    call_id: "call_1",
    telephony_profile_id: "tel_1",
    ai_profile_id: "ai_1",
    to_number: "+14155550100",
    recipient: "Dr Smith",
    technical_status: "ended",
    task_outcome: "success",
    details: {
      max_duration_seconds: 300,
      record_requested: false,
      record_effective: false,
      task_assessment: null,
      cost: { status: "known", amount: "0.0123", currency: "USD", source: "provider" },
    },
    transcript_available: false,
    recording_available: false,
    created_at: "2026-11-30T10:00:00Z",
    updated_at: "2026-11-30T10:03:00Z",
    ended_at: "2026-11-30T10:03:00Z",
    answered_at: "2026-11-30T10:00:10Z",
    duration_seconds: 170,
    ...overrides,
  };
}

const emptyStats: CallStats = {
  days: null,
  since: null,
  total_calls: 0,
  technical_status: { queued: 0, initiating: 0, ringing: 0, active: 0, ending: 0, ended: 0, failed: 0 },
  connected_calls: 0,
  task_outcome: { success: 0, partial: 0, failed: 0, unknown: 0, pending: 0 },
  cost: { confirmed: [], estimated: [], unavailable_calls: 0 },
};

function requestedURL(mock: ReturnType<typeof vi.fn>, call = 0): string {
  return String((mock.mock.calls[call] as [string])[0]);
}

describe("calls API", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  describe("listCalls", () => {
    it("sends only the parameters that are set, with q trimmed", async () => {
      const fetchMock = vi.fn().mockResolvedValue(jsonResponse(200, { calls: [], next_cursor: "" }));
      vi.stubGlobal("fetch", fetchMock);

      await listCalls({ cursor: "abc", limit: 20, status: "ended", outcome: "pending", q: "  +1 415  " });

      const url = new URL(requestedURL(fetchMock), "http://localhost");
      expect(url.pathname).toBe("/api/v1/calls");
      expect(Object.fromEntries(url.searchParams)).toEqual({ cursor: "abc", limit: "20", status: "ended", outcome: "pending", q: "+1 415" });
      expect((fetchMock.mock.calls[0] as [string, RequestInit])[1]).toMatchObject({ credentials: "same-origin", method: "GET" });
    });

    it("sends no query string when nothing is set, and no q when it is blank", async () => {
      // A Response body can be read once, so each call gets its own response.
      const fetchMock = vi.fn().mockImplementation(async () => jsonResponse(200, { calls: [], next_cursor: "" }));
      vi.stubGlobal("fetch", fetchMock);

      await listCalls();
      await listCalls({ q: "   " });

      expect(requestedURL(fetchMock, 0)).toBe("/api/v1/calls");
      expect(requestedURL(fetchMock, 1)).toBe("/api/v1/calls");
    });

    it("returns the page as received", async () => {
      vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(200, { calls: [call()], next_cursor: "next" })));

      const page = await listCalls({ limit: 20 });

      expect(page.calls).toHaveLength(1);
      expect(page.calls[0].duration_seconds).toBe(170);
      expect(page.next_cursor).toBe("next");
    });

    it("rejects an over-long query and a bad limit without sending a request", async () => {
      const fetchMock = vi.fn();
      vi.stubGlobal("fetch", fetchMock);

      await expect(listCalls({ q: "x".repeat(101) })).rejects.toMatchObject({ code: "invalid_input" });
      await expect(listCalls({ limit: 0 })).rejects.toMatchObject({ code: "invalid_input" });
      await expect(listCalls({ limit: 101 })).rejects.toMatchObject({ code: "invalid_input" });
      await expect(listCalls({ limit: 1.5 })).rejects.toMatchObject({ code: "invalid_input" });
      expect(fetchMock).not.toHaveBeenCalled();
    });

    it("counts the query length in code points, so 100 emoji are allowed and 101 are not", async () => {
      const fetchMock = vi.fn().mockResolvedValue(jsonResponse(200, { calls: [], next_cursor: "" }));
      vi.stubGlobal("fetch", fetchMock);

      await listCalls({ q: "😀".repeat(100) });
      await expect(listCalls({ q: "😀".repeat(101) })).rejects.toMatchObject({ code: "invalid_input" });
      expect(fetchMock).toHaveBeenCalledTimes(1);
    });

    it("maps a server invalid_input envelope to invalid_input", async () => {
      vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(400, { error: { code: "invalid_input", message: "bad" } })));

      await expect(listCalls({ outcome: "pending" })).rejects.toMatchObject({ code: "invalid_input" });
    });

    it("maps 401 to unauthenticated", async () => {
      vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(401, { error: { code: "unauthenticated", message: "no" } })));

      await expect(listCalls()).rejects.toMatchObject({ code: "unauthenticated" });
    });

    it("maps a 500 with an HTML body to internal", async () => {
      vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response("<html>", { status: 500 })));

      await expect(listCalls()).rejects.toMatchObject({ code: "internal" });
    });

    it("rejects a 200 body that is not a page as internal", async () => {
      vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(200, { calls: [{ nope: true }], next_cursor: "" })));

      await expect(listCalls()).rejects.toMatchObject({ code: "internal" });
    });

    it("reports a network failure as network", async () => {
      vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new TypeError("offline")));

      const error = await listCalls().catch((caught: unknown) => caught);

      expect(error).toBeInstanceOf(CallsApiError);
      expect((error as CallsApiError).code).toBe("network");
    });

    it("rethrows an aborted request instead of reporting a network failure", async () => {
      const controller = new AbortController();
      controller.abort();
      vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new DOMException("aborted", "AbortError")));

      const error = await listCalls({}, controller.signal).catch((caught: unknown) => caught);

      expect((error as Error).name).toBe("AbortError");
    });
  });

  describe("getCall", () => {
    it("requests the call by encoded id", async () => {
      const fetchMock = vi.fn().mockResolvedValue(jsonResponse(200, call()));
      vi.stubGlobal("fetch", fetchMock);

      await getCall("call_1");

      expect(requestedURL(fetchMock)).toBe("/api/v1/calls/call_1");
    });

    it("maps 404 to not_found, the same for missing and foreign calls", async () => {
      vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(404, { error: { code: "not_found", message: "missing" } })));

      await expect(getCall("call_other")).rejects.toMatchObject({ code: "not_found" });
    });

    it("maps a 404 with no JSON body to not_found from the status", async () => {
      vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response("404 page not found", { status: 404 })));

      await expect(getCall("call_x")).rejects.toMatchObject({ code: "not_found" });
    });

    it("rejects an empty id before sending", async () => {
      const fetchMock = vi.fn();
      vi.stubGlobal("fetch", fetchMock);

      await expect(getCall("")).rejects.toMatchObject({ code: "invalid_input" });
      expect(fetchMock).not.toHaveBeenCalled();
    });

    it("rejects a 200 body without call_id as internal", async () => {
      vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(200, { status: "ok" })));

      await expect(getCall("call_1")).rejects.toMatchObject({ code: "internal" });
    });
  });

  describe("getCallStats", () => {
    it("omits days for all time", async () => {
      const fetchMock = vi.fn().mockResolvedValue(jsonResponse(200, emptyStats));
      vi.stubGlobal("fetch", fetchMock);

      await getCallStats();

      expect(requestedURL(fetchMock)).toBe("/api/v1/call-stats");
    });

    it("sends a valid day count, and rejects out-of-range ones before sending", async () => {
      const fetchMock = vi.fn().mockResolvedValue(jsonResponse(200, { ...emptyStats, days: 7 }));
      vi.stubGlobal("fetch", fetchMock);

      await getCallStats(7);
      expect(requestedURL(fetchMock)).toBe("/api/v1/call-stats?days=7");

      await expect(getCallStats(0)).rejects.toMatchObject({ code: "invalid_input" });
      await expect(getCallStats(3651)).rejects.toMatchObject({ code: "invalid_input" });
      await expect(getCallStats(2.5)).rejects.toMatchObject({ code: "invalid_input" });
      expect(fetchMock).toHaveBeenCalledTimes(1);
    });

    it("returns the stats with every key present", async () => {
      vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(200, emptyStats)));

      const stats = await getCallStats();

      expect(stats.total_calls).toBe(0);
      expect(stats.task_outcome.pending).toBe(0);
      expect(stats.cost.unavailable_calls).toBe(0);
    });

    it("rejects a body whose cost block is missing as internal", async () => {
      const broken = { ...emptyStats, cost: undefined };
      vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(200, broken)));

      await expect(getCallStats()).rejects.toMatchObject({ code: "internal" });
    });

    it("maps 401 to unauthenticated", async () => {
      vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(401, { error: { code: "unauthenticated", message: "no" } })));

      await expect(getCallStats()).rejects.toMatchObject({ code: "unauthenticated" });
    });
  });
});
