import { afterEach, describe, expect, it, vi } from "vitest";
import { AdminApiError } from "./adminClient";
import { adminRecordingAudioUrl, getAdminCall, getAdminCallBrief, getAdminCallEvents, getAdminRecording, getAdminTranscript, listUserCalls } from "./content";

function jsonResponse(status: number, body: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const callsPage = { calls: [], next_cursor: "" };
const brief = { call_id: "c1", available: true, version: 1, sha256: null, brief: null };
const events = { call_id: "c1", events: [], next_cursor: "" };
const transcript = { call_id: "c1", turns: [], quality_flags: [], finalized: true, next_cursor: "" };
const recording = {
  call_id: "c1",
  status: "complete",
  content_type: "audio/wav",
  duration_ms: 1000,
  byte_count: 44,
  download_path: "/api/v1/admin/calls/c1/recording/audio",
  sample_rate: 8000,
  channels: 2,
  channel_layout: ["remote_party", "agent"],
  quality_flags: [],
  partial: false,
  created_at: "2026-01-01T00:00:00Z",
  finalized_at: null,
};

describe("admin content access", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("sends the trimmed reason in the query of the user call list", async () => {
    const fetchMock = vi.fn().mockResolvedValue(jsonResponse(200, callsPage));
    vi.stubGlobal("fetch", fetchMock);

    await listUserCalls("u/1", "  case & review  ", { status: "ended", q: "+1 555", limit: 10 });
    const url = String(fetchMock.mock.calls[0]?.[0]);
    expect(url.startsWith("/api/v1/admin/users/u%2F1/calls?")).toBe(true);
    const params = new URLSearchParams(url.split("?")[1]);
    expect(params.get("reason")).toBe("case & review");
    expect(params.get("status")).toBe("ended");
    expect(params.get("q")).toBe("+1 555");
    expect(params.get("limit")).toBe("10");
  });

  it("refuses a short reason before any request", async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);

    await expect(listUserCalls("u1", "ab")).rejects.toBeInstanceOf(AdminApiError);
    await expect(getAdminCall("c1", "   ")).rejects.toMatchObject({ code: "invalid_input" });
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("refuses a reason with control characters or over 200 characters", async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);

    await expect(getAdminRecording("c1", "bad\treason")).rejects.toMatchObject({ code: "invalid_input" });
    await expect(getAdminCallBrief("c1", "x".repeat(201))).rejects.toMatchObject({ code: "invalid_input" });
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("fetches call details with the reason in the query", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(jsonResponse(200, brief))
      .mockResolvedValueOnce(jsonResponse(200, events))
      .mockResolvedValueOnce(jsonResponse(200, transcript))
      .mockResolvedValueOnce(jsonResponse(200, recording));
    vi.stubGlobal("fetch", fetchMock);

    await getAdminCallBrief("c1", "support case");
    await getAdminCallEvents("c1", "support case", "cur 1");
    await getAdminTranscript("c1", "support case");
    await getAdminRecording("c1", "support case");

    expect(fetchMock.mock.calls[0]?.[0]).toBe("/api/v1/admin/calls/c1/brief?reason=support%20case");
    expect(fetchMock.mock.calls[1]?.[0]).toBe("/api/v1/admin/calls/c1/events?reason=support%20case&cursor=cur%201");
    expect(fetchMock.mock.calls[2]?.[0]).toBe("/api/v1/admin/calls/c1/transcript?reason=support%20case");
    expect(fetchMock.mock.calls[3]?.[0]).toBe("/api/v1/admin/calls/c1/recording?reason=support%20case");
  });

  it("maps a forbidden admin read to forbidden", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(403, { error: { code: "forbidden", message: "x" } })));
    await expect(getAdminTranscript("c1", "support case")).rejects.toMatchObject({ code: "forbidden" });
  });

  it("reports a missing call as not_found", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(404, { error: { code: "not_found", message: "x" } })));
    await expect(getAdminCall("missing", "support case")).rejects.toMatchObject({ code: "not_found" });
  });

  it("rejects a call-list response that does not match", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(200, { calls: "nope" })));
    await expect(listUserCalls("u1", "support case")).rejects.toMatchObject({ code: "internal" });
  });

  it("builds the audio URL with the reason, encoded, and refuses a bad reason", () => {
    expect(adminRecordingAudioUrl("c1", "support case")).toBe("/api/v1/admin/calls/c1/recording/audio?reason=support%20case");
    expect(() => adminRecordingAudioUrl("c1", "no")).toThrow(AdminApiError);
  });
});
