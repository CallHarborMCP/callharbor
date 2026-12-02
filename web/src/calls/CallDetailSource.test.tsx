import { afterEach, describe, expect, it } from "vitest";
import { cleanup, renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { CallDetailSourceProvider } from "./CallDetailSource";
import { useCallDetailSource } from "./callDetailContext";
import { adminCallDetailSource, ownerCallDetailSource } from "./callDetailSources";
import { CallsApiError } from "./api";
import type { RecordingMetadata } from "./detailApi";
import { downloadHref } from "./detailFormat";
import { AdminApiError } from "../admin/adminClient";
import { adminRecordingAudioUrl } from "../admin/content";
import { requestedUrls, stubRoutes } from "./detailFetchStub";

function jsonResponse(status: number, body: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const REASON = "Support ticket 4411";
const CALL_ID = "call_7Q2K9";

const call = {
  call_id: CALL_ID,
  telephony_profile_id: "tp",
  ai_profile_id: "ap",
  to_number: "+14155550111",
  recipient: "Dental office",
  technical_status: "ended",
  task_outcome: "partial",
  details: {
    outcome_reason_code: "hangup",
    max_duration_seconds: 300,
    record_requested: false,
    record_effective: false,
    task_assessment: null,
    cost: { status: "unavailable", amount: null, currency: null, source: null },
  },
  transcript_available: false,
  recording_available: false,
  created_at: "2026-11-30T14:05:00Z",
  updated_at: "2026-11-30T14:08:00Z",
  ended_at: "2026-11-30T14:07:41Z",
  answered_at: "2026-11-30T14:05:09Z",
  duration_seconds: 152,
};

const recording = {
  call_id: CALL_ID,
  download_path: `/api/v1/calls/${CALL_ID}/recording/audio`,
} as unknown as RecordingMetadata;

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", "/");
});

describe("owner source (default)", () => {
  it("is used when no provider is mounted", () => {
    const { result } = renderHook(() => useCallDetailSource());
    expect(result.current).toBe(ownerCallDetailSource);
  });

  it("is supplied by the hook under a provider with the owner source", () => {
    const wrapper = ({ children }: { children: ReactNode }) => (
      <CallDetailSourceProvider source={ownerCallDetailSource}>{children}</CallDetailSourceProvider>
    );
    const { result } = renderHook(() => useCallDetailSource(), { wrapper });
    expect(result.current).toBe(ownerCallDetailSource);
  });

  it("plays and downloads the server's download_path, and goes back to the calls list", () => {
    expect(ownerCallDetailSource.audioUrl(recording)).toBe(recording.download_path);
    expect(ownerCallDetailSource.downloadUrl(recording)).toBe(downloadHref(recording.download_path));
    expect(ownerCallDetailSource.back).toEqual({ href: "/calls", label: "Back to calls" });
  });

  it("reads the owner call route", async () => {
    const fetchMock = stubRoutes({ [`/api/v1/calls/${CALL_ID}`]: jsonResponse(200, call) });
    await expect(ownerCallDetailSource.getCall(CALL_ID)).resolves.toMatchObject({ call_id: CALL_ID });
    expect(requestedUrls(fetchMock)).toEqual([`/api/v1/calls/${CALL_ID}`]);
  });
});

describe("admin source", () => {
  it("reads the admin call route with the encoded reason, never the owner route", async () => {
    const fetchMock = stubRoutes({ [`/api/v1/admin/calls/${CALL_ID}`]: jsonResponse(200, call) });
    const source = adminCallDetailSource(REASON, "bob");
    await expect(source.getCall(CALL_ID)).resolves.toMatchObject({ call_id: CALL_ID });
    const urls = requestedUrls(fetchMock);
    expect(urls).toHaveLength(1);
    expect(urls[0]).toBe(`/api/v1/admin/calls/${CALL_ID}?reason=${encodeURIComponent(REASON)}`);
    expect(urls.some((url) => url.startsWith(`/api/v1/calls/`))).toBe(false);
  });

  it("validates the reason before building any request", () => {
    expect(() => adminCallDetailSource("ab", "bob")).toThrow(AdminApiError);
    expect(() => adminCallDetailSource("   ", "bob")).toThrow(AdminApiError);
  });

  it("plays audio from the admin route with the reason, and ignores the owner download_path", () => {
    const source = adminCallDetailSource(REASON, "bob");
    const audio = source.audioUrl(recording);
    expect(audio).toBe(adminRecordingAudioUrl(CALL_ID, REASON));
    expect(audio).toContain(`/api/v1/admin/calls/${CALL_ID}/recording/audio`);
    expect(audio).toContain(`reason=${encodeURIComponent(REASON)}`);
    expect(audio).not.toBe(recording.download_path);
  });

  it("downloads from the same admin route with download=1", () => {
    const source = adminCallDetailSource(REASON, "bob");
    expect(source.downloadUrl(recording)).toBe(`${adminRecordingAudioUrl(CALL_ID, REASON)}&download=1`);
  });

  it("links back to the content list with the user's name", () => {
    expect(adminCallDetailSource(REASON, "bob").back).toEqual({ href: "/admin/content", label: "Back to bob's calls" });
  });

  it.each([
    ["forbidden", 403, "forbidden"],
    ["not_found", 404, "not_found"],
    ["unauthenticated", 401, "unauthenticated"],
    ["network", 0, "network"],
  ])("re-throws an AdminApiError %s as a CallsApiError with the same code", async (code, status, expected) => {
    if (status === 0) {
      // A network failure has no response; the stub throws, which the client maps to a network code.
      stubRoutes({
        [`/api/v1/admin/calls/${CALL_ID}`]: () => {
          throw new TypeError("offline");
        },
      });
    } else {
      stubRoutes({ [`/api/v1/admin/calls/${CALL_ID}`]: jsonResponse(status, { error: { code } }) });
    }
    const caught = await adminCallDetailSource(REASON, "bob")
      .getCall(CALL_ID)
      .catch((error: unknown) => error);
    expect(caught).toBeInstanceOf(CallsApiError);
    expect(caught).toMatchObject({ code: expected });
  });

  it("maps an unrecognised admin code to internal", async () => {
    stubRoutes({ [`/api/v1/admin/calls/${CALL_ID}`]: jsonResponse(409, { error: { code: "conflict" } }) });
    const caught = await adminCallDetailSource(REASON, "bob")
      .getCall(CALL_ID)
      .catch((error: unknown) => error);
    expect(caught).toBeInstanceOf(CallsApiError);
    expect(caught).toMatchObject({ code: "internal" });
  });

  it("is supplied by the provider in place of the owner source", () => {
    const admin = adminCallDetailSource(REASON, "bob");
    const wrapper = ({ children }: { children: ReactNode }) => (
      <CallDetailSourceProvider source={admin}>{children}</CallDetailSourceProvider>
    );
    const { result } = renderHook(() => useCallDetailSource(), { wrapper });
    expect(result.current).toBe(admin);
  });
});
