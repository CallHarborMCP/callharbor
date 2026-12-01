import { afterEach, describe, expect, it, vi } from "vitest";
import { CallsApiError } from "./api";
import {
  getCallBrief,
  getCallEvents,
  getRecording,
  getTranscript,
  isCallBrief,
  isCallEventsPage,
  isRecordingMetadata,
  isTranscriptPage,
} from "./detailApi";
import { buildBrief, buildEvents, buildRecording, buildTranscript, buildTurn, jsonResponse } from "./detailTestData";
import { requestedUrls, stubRoutes } from "./detailFetchStub";

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("detail API requests", () => {
  it("requests the brief for the call with the session cookie", async () => {
    const fetchMock = stubRoutes({ "/api/v1/calls/call_1/brief": jsonResponse(200, buildBrief()) });
    const brief = await getCallBrief("call_1");
    expect(brief.brief?.language).toBe("en-US");
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/v1/calls/call_1/brief",
      expect.objectContaining({ credentials: "same-origin", method: "GET" }),
    );
  });

  it("sends the cursor only when there is one", async () => {
    const fetchMock = stubRoutes({
      "/api/v1/calls/call_1/events": jsonResponse(200, buildEvents([])),
      "/api/v1/calls/call_1/transcript": jsonResponse(200, buildTranscript([])),
    });
    await getCallEvents("call_1");
    await getCallEvents("call_1", "abc+/=");
    await getTranscript("call_1", "page2");
    expect(requestedUrls(fetchMock)).toEqual([
      "/api/v1/calls/call_1/events",
      "/api/v1/calls/call_1/events?cursor=abc%2B%2F%3D",
      "/api/v1/calls/call_1/transcript?cursor=page2",
    ]);
  });

  it("maps a 503 to the unavailable code", async () => {
    stubRoutes({ "/api/v1/calls/call_1/recording": jsonResponse(503, { error: { code: "unavailable" } }) });
    await expect(getRecording("call_1")).rejects.toMatchObject({ code: "unavailable" });
  });

  it("maps a 404 to not_found and a 500 to internal", async () => {
    stubRoutes({ "/api/v1/calls/call_1/recording": jsonResponse(404, { error: { code: "not_found" } }) });
    await expect(getRecording("call_1")).rejects.toBeInstanceOf(CallsApiError);
    await expect(getRecording("call_1")).rejects.toMatchObject({ code: "not_found" });
    vi.unstubAllGlobals();
    stubRoutes({ "/api/v1/calls/call_1/recording": new Response("<html>", { status: 500 }) });
    await expect(getRecording("call_1")).rejects.toMatchObject({ code: "internal" });
  });

  it("rejects a body that does not match the contract", async () => {
    stubRoutes({ "/api/v1/calls/call_1/transcript": jsonResponse(200, { call_id: "call_1", turns: [{ seq: "one" }] }) });
    await expect(getTranscript("call_1")).rejects.toMatchObject({ code: "internal" });
  });
});

describe("detail type guards", () => {
  it("accepts a brief that has been purged", () => {
    expect(isCallBrief({ call_id: "c", available: false, version: null, sha256: null, brief: null })).toBe(true);
  });

  it("rejects a brief with a non-string list entry", () => {
    expect(isCallBrief({ ...buildBrief(), brief: { ...buildBrief().brief, constraints: [1] } })).toBe(false);
  });

  it("accepts events with a null state and reason", () => {
    const page = buildEvents([
      { seq: 1, kind: "transcript.started", state: null, reason_code: null, provider: null, correlation_id: null, occurred_at: "2026-11-30T14:05:09Z", detail: {} },
    ]);
    expect(isCallEventsPage(page)).toBe(true);
  });

  it("rejects an event page whose events are not objects", () => {
    expect(isCallEventsPage({ call_id: "c", events: ["nope"], next_cursor: "" })).toBe(false);
  });

  it("accepts a transcript turn with unknown fidelity text, which the UI labels as unavailable", () => {
    const page = buildTranscript([buildTurn({ fidelity: "some_future_value" as never })]);
    expect(isTranscriptPage(page)).toBe(true);
  });

  it("rejects a turn with an unknown speaker", () => {
    expect(isTranscriptPage(buildTranscript([{ ...buildTurn(), speaker: "robot" } as never]))).toBe(false);
  });

  it("accepts recording metadata for every documented status", () => {
    for (const status of ["recording", "complete", "partial", "failed", "deleted"]) {
      expect(isRecordingMetadata(buildRecording({ status: status as never }))).toBe(true);
    }
  });

  it("rejects recording metadata with an unknown status", () => {
    expect(isRecordingMetadata(buildRecording({ status: "exploded" as never }))).toBe(false);
  });
});
