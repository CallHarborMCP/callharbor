import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { ContentAccessView } from "./ContentAccessView";
import { CONTENT_NOTICE, contentErrorMessage } from "./contentAccess";
import { reasonProblem, validateReason } from "./adminClient";
import { requestedUrls, stubRoutes } from "../calls/detailFetchStub";
import { adminCallDetailSource, ownerCallDetailSource } from "../calls/callDetailSources";
import { adminRecordingAudioUrl } from "./content";
import { AdminApiError } from "./adminClient";
import { CallsApiError } from "../calls/api";
import { useEffect, useState } from "react";
import { parseRoute } from "../shell/routes";

/**
 * Mirrors the shell: the call id comes from the address and changes on popstate, so an in-app
 * link keeps this mounted view (and its reason in memory).
 */
function ShellLikeContent() {
  const [pathname, setPathname] = useState(window.location.pathname);
  useEffect(() => {
    const onPop = () => setPathname(window.location.pathname);
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, []);
  const route = parseRoute(pathname);
  return <ContentAccessView callId={route.section === "admin" && route.callId !== null ? route.callId : null} />;
}

function jsonResponse(status: number, body: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const users = {
  users: [
    { id: "u2", username: "bob", role: "user", active: true, created_at: "2026-01-01T00:00:00Z", updated_at: "2026-01-01T00:00:00Z" },
  ],
};

const call = {
  call_id: "call_7Q2K9",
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

const listPage = { calls: [call], next_cursor: "" };

const REASON = "Support ticket 4411";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  window.history.replaceState(null, "", "/");
});

/** Picks bob and types a reason, which enables View calls. */
function fillGate(reason: string = REASON) {
  fireEvent.change(screen.getByLabelText("User"), { target: { value: "u2" } });
  fireEvent.change(screen.getByLabelText("Reason for access"), { target: { value: reason } });
}

describe("reason rules", () => {
  it("accepts 3 characters and 200 characters", () => {
    expect(reasonProblem("abc")).toBeNull();
    expect(reasonProblem("a".repeat(200))).toBeNull();
  });

  it("rejects 2 characters and 201 characters as a length problem", () => {
    expect(reasonProblem("ab")).toBe("length");
    expect(reasonProblem("a".repeat(201))).toBe("length");
  });

  it("rejects a control character", () => {
    expect(reasonProblem("ab\ncd")).toBe("control");
    expect(reasonProblem("ab\u0007cd")).toBe("control");
  });

  it("rejects a whitespace-only reason as too short", () => {
    expect(reasonProblem("     ")).toBe("length");
  });

  it("counts the trimmed reason, not the raw one", () => {
    expect(reasonProblem("   abc   ")).toBeNull();
    expect(validateReason("   abc   ")).toBe("abc");
  });

  it("throws invalid_input before any request for a bad reason", () => {
    expect(() => validateReason("ab")).toThrow(AdminApiError);
    expect(() => validateReason("ab")).toThrow(expect.objectContaining({ code: "invalid_input" }));
  });
});

describe("ContentAccessView gate", () => {
  it("shows the persistent notice and makes no request before the reason is submitted", async () => {
    const fetchMock = stubRoutes({ "/api/users": jsonResponse(200, users) });
    render(<ContentAccessView callId={null} />);
    expect(screen.getByRole("note")).toHaveTextContent(CONTENT_NOTICE);
    await screen.findByRole("option", { name: "bob" });
    expect(requestedUrls(fetchMock).some((url) => url.startsWith("/api/v1/admin/users/"))).toBe(false);
  });

  it("disables View calls until a user is chosen and the reason is valid", async () => {
    stubRoutes({ "/api/users": jsonResponse(200, users) });
    render(<ContentAccessView callId={null} />);
    await screen.findByRole("option", { name: "bob" });
    const button = screen.getByRole("button", { name: "View calls" });
    expect(button).toBeDisabled();
    fireEvent.change(screen.getByLabelText("User"), { target: { value: "u2" } });
    expect(button).toBeDisabled();
    fireEvent.change(screen.getByLabelText("Reason for access"), { target: { value: "ab" } });
    expect(button).toBeDisabled();
    expect(screen.getByText("Enter a reason of 3 to 200 characters.")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Reason for access"), { target: { value: REASON } });
    expect(button).toBeEnabled();
  });

  it("shows the control-character message for a reason with a line break", async () => {
    stubRoutes({ "/api/users": jsonResponse(200, users) });
    render(<ContentAccessView callId={null} />);
    await screen.findByRole("option", { name: "bob" });
    fireEvent.change(screen.getByLabelText("Reason for access"), { target: { value: "abc\ndef" } });
    expect(screen.getByText("Remove line breaks and control characters from the reason.")).toBeInTheDocument();
  });

  it("loads the user's calls with the reason in the query, and keeps the reason out of the URL", async () => {
    const fetchMock = stubRoutes({
      "/api/users": jsonResponse(200, users),
      "/api/v1/admin/users/u2/calls": jsonResponse(200, listPage),
    });
    render(<ContentAccessView callId={null} />);
    await screen.findByRole("option", { name: "bob" });
    fillGate();
    fireEvent.click(screen.getByRole("button", { name: "View calls" }));
    expect(await screen.findByRole("heading", { name: "Calls for bob", level: 2 })).toHaveFocus();
    const urls = requestedUrls(fetchMock);
    expect(urls.some((url) => url.startsWith(`/api/v1/admin/users/u2/calls?reason=${encodeURIComponent(REASON)}`))).toBe(true);
    expect(window.location.search).toBe("");
    expect(window.location.href).not.toContain("Support");
  });

  it("asks for a reason again when a call address opens with no reason in memory", async () => {
    const fetchMock = stubRoutes({ "/api/users": jsonResponse(200, users) });
    render(<ContentAccessView callId="call_7Q2K9" />);
    expect(await screen.findByRole("heading", { name: "Enter a reason to open this call", level: 2 })).toBeInTheDocument();
    expect(requestedUrls(fetchMock).some((url) => url.includes("/api/v1/admin/calls/"))).toBe(false);
  });

  it("shows a user-list error with a retry, and keeps the form", async () => {
    let attempt = 0;
    stubRoutes({
      "/api/users": () => {
        attempt += 1;
        return attempt === 1 ? jsonResponse(500, { error: { code: "internal" } }) : jsonResponse(200, users);
      },
    });
    render(<ContentAccessView callId={null} />);
    expect(await screen.findByText("Users could not be loaded.")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    await screen.findByRole("option", { name: "bob" });
  });
});

describe("back link from call detail", () => {
  const detailRoutes = {
    "/api/v1/admin/calls/call_7Q2K9": jsonResponse(200, call),
    "/api/v1/admin/calls/call_7Q2K9/brief": jsonResponse(200, { call_id: "call_7Q2K9", available: false, version: 0, sha256: null, brief: null }),
    "/api/v1/admin/calls/call_7Q2K9/events": jsonResponse(200, { call_id: "call_7Q2K9", events: [], next_cursor: "" }),
    "/api/v1/admin/calls/call_7Q2K9/transcript": jsonResponse(200, { call_id: "call_7Q2K9", turns: [], quality_flags: [], finalized: true, next_cursor: "" }),
    "/api/v1/admin/calls/call_7Q2K9/recording": jsonResponse(200, { call_id: "call_7Q2K9", status: "partial", content_type: "audio/wav", duration_ms: 0, byte_count: 0, download_path: "/api/v1/calls/call_7Q2K9/recording/audio", sample_rate: 8000, channels: 2, channel_layout: [], quality_flags: [], partial: true, created_at: "2026-01-01T00:00:00Z", finalized_at: null }),
  };

  it("returns to the list with no reason prompt, and makes exactly one list request", async () => {
    window.history.replaceState(null, "", "/admin/content");
    const fetchMock = stubRoutes({
      "/api/users": jsonResponse(200, users),
      "/api/v1/admin/users/u2/calls": jsonResponse(200, listPage),
      ...detailRoutes,
    });
    render(<ShellLikeContent />);
    await screen.findByRole("option", { name: "bob" });
    fireEvent.change(screen.getByLabelText("User"), { target: { value: "u2" } });
    fireEvent.change(screen.getByLabelText("Reason for access"), { target: { value: REASON } });
    fireEvent.click(screen.getByRole("button", { name: "View calls" }));
    fireEvent.click(await screen.findByRole("link", { name: "Dental office" }));
    await screen.findByRole("heading", { name: "Call facts", level: 2 });
    // The section requests are issued from effects that run after the call facts commit, so wait
    // for them before the baseline; otherwise they could land in the post-back-link slice. No
    // recording request is expected: the fixture has record_effective false.
    await waitFor(() =>
      expect(requestedUrls(fetchMock)).toEqual(
        expect.arrayContaining([
          `/api/v1/admin/calls/call_7Q2K9/brief?reason=${encodeURIComponent(REASON)}`,
          `/api/v1/admin/calls/call_7Q2K9/events?reason=${encodeURIComponent(REASON)}`,
          `/api/v1/admin/calls/call_7Q2K9/transcript?reason=${encodeURIComponent(REASON)}`,
        ]),
      ),
    );

    const before = requestedUrls(fetchMock).length;
    fireEvent.click(screen.getByRole("link", { name: "Back to bob's calls" }));

    // The list is the same mounted view, so the reason is still in memory: no gate, no reason prompt.
    expect(await screen.findByRole("heading", { name: "Calls for bob", level: 2 })).toBeInTheDocument();
    expect(screen.queryByLabelText("Reason for access")).toBeNull();
    expect(window.location.pathname).toBe("/admin/content");

    // Exactly the intended refetch: the list section remounts when the call view closes, so it
    // loads its first page once, with the reason still in memory. No call-detail request follows.
    const after = requestedUrls(fetchMock).slice(before);
    expect(after).toEqual([`/api/v1/admin/users/u2/calls?reason=${encodeURIComponent(REASON)}&limit=20`]);
  });

  it("asks for the reason again only after a reload, not after the back link", async () => {
    window.history.replaceState(null, "", "/admin/content/calls/call_7Q2K9");
    stubRoutes({ "/api/users": jsonResponse(200, users) });
    render(<ContentAccessView callId={null} />);
    // A fresh mount (a reload) has no reason in memory, so the gate is shown.
    expect(await screen.findByRole("heading", { name: "Open a user's calls", level: 2 })).toBeInTheDocument();
  });
});

describe("reason storage (D3)", () => {
  // A distinctive reason, so any place it lands is easy to find.
  const SECRET_REASON = "Dispute XJ-90217 for the mailbox";

  function snapshotStorage(): string {
    const parts: string[] = [];
    for (const store of [window.sessionStorage, window.localStorage]) {
      for (let i = 0; i < store.length; i += 1) {
        const key = store.key(i) ?? "";
        parts.push(key, store.getItem(key) ?? "");
      }
    }
    return parts.join("\n");
  }

  it("never writes the reason to sessionStorage, localStorage, the URL or history", async () => {
    window.sessionStorage.clear();
    window.localStorage.clear();
    window.history.replaceState(null, "", "/admin/content");
    stubRoutes({
      "/api/users": jsonResponse(200, users),
      "/api/v1/admin/users/u2/calls": jsonResponse(200, listPage),
    });
    const pushSpy = vi.spyOn(window.history, "pushState");
    const replaceSpy = vi.spyOn(window.history, "replaceState");
    try {
      render(<ShellLikeContent />);
      await screen.findByRole("option", { name: "bob" });
      fireEvent.change(screen.getByLabelText("User"), { target: { value: "u2" } });
      fireEvent.change(screen.getByLabelText("Reason for access"), { target: { value: SECRET_REASON } });
      fireEvent.click(screen.getByRole("button", { name: "View calls" }));
      await screen.findByRole("heading", { name: "Calls for bob", level: 2 });

      expect(snapshotStorage()).not.toContain("XJ-90217");
      expect(window.location.href).not.toContain("XJ-90217");
      expect(window.location.href).not.toContain(encodeURIComponent(SECRET_REASON));
      expect(JSON.stringify(window.history.state ?? null)).not.toContain("XJ-90217");
      for (const spy of [pushSpy, replaceSpy]) {
        for (const call of spy.mock.calls) {
          expect(JSON.stringify(call)).not.toContain("XJ-90217");
        }
      }
    } finally {
      pushSpy.mockRestore();
      replaceSpy.mockRestore();
    }
  });

  it("keeps the reason out of storage after moving to a call and back", async () => {
    window.sessionStorage.clear();
    window.localStorage.clear();
    window.history.replaceState(null, "", "/admin/content");
    stubRoutes({
      "/api/users": jsonResponse(200, users),
      "/api/v1/admin/users/u2/calls": jsonResponse(200, listPage),
      "/api/v1/admin/calls/call_7Q2K9": jsonResponse(200, call),
      "/api/v1/admin/calls/call_7Q2K9/brief": jsonResponse(200, { call_id: "call_7Q2K9", available: false, version: 0, sha256: null, brief: null }),
      "/api/v1/admin/calls/call_7Q2K9/events": jsonResponse(200, { call_id: "call_7Q2K9", events: [], next_cursor: "" }),
      "/api/v1/admin/calls/call_7Q2K9/transcript": jsonResponse(200, { call_id: "call_7Q2K9", turns: [], quality_flags: [], finalized: true, next_cursor: "" }),
      "/api/v1/admin/calls/call_7Q2K9/recording": jsonResponse(200, { call_id: "call_7Q2K9", status: "partial", content_type: "audio/wav", duration_ms: 0, byte_count: 0, download_path: "/api/v1/calls/call_7Q2K9/recording/audio", sample_rate: 8000, channels: 2, channel_layout: [], quality_flags: [], partial: true, created_at: "2026-01-01T00:00:00Z", finalized_at: null }),
    });
    render(<ShellLikeContent />);
    await screen.findByRole("option", { name: "bob" });
    fireEvent.change(screen.getByLabelText("User"), { target: { value: "u2" } });
    fireEvent.change(screen.getByLabelText("Reason for access"), { target: { value: SECRET_REASON } });
    fireEvent.click(screen.getByRole("button", { name: "View calls" }));
    fireEvent.click(await screen.findByRole("link", { name: "Dental office" }));
    await screen.findByRole("heading", { name: "Call facts", level: 2 });
    expect(snapshotStorage()).not.toContain("XJ-90217");
    expect(window.location.href).not.toContain("XJ-90217");
  });
});

describe("ContentAccessView list", () => {
  it("shows the calls and reads a list error through the forbidden copy", async () => {
    stubRoutes({
      "/api/users": jsonResponse(200, users),
      "/api/v1/admin/users/u2/calls": jsonResponse(403, { error: { code: "forbidden" } }),
    });
    render(<ContentAccessView callId={null} />);
    await screen.findByRole("option", { name: "bob" });
    fillGate();
    fireEvent.click(screen.getByRole("button", { name: "View calls" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Only administrators can read call content.");
  });

  it("shows the empty copy for a user with no calls", async () => {
    stubRoutes({
      "/api/users": jsonResponse(200, users),
      "/api/v1/admin/users/u2/calls": jsonResponse(200, { calls: [], next_cursor: "" }),
    });
    render(<ContentAccessView callId={null} />);
    await screen.findByRole("option", { name: "bob" });
    fillGate();
    fireEvent.click(screen.getByRole("button", { name: "View calls" }));
    expect(await screen.findByText("bob has no calls.")).toBeInTheDocument();
  });

  it("loads more calls with the cursor and reports the last page", async () => {
    stubRoutes({
      "/api/users": jsonResponse(200, users),
      "/api/v1/admin/users/u2/calls": (url) =>
        url.searchParams.get("cursor") === "next"
          ? jsonResponse(200, { calls: [{ ...call, call_id: "call_2", recipient: "Second" }], next_cursor: "" })
          : jsonResponse(200, { calls: [call], next_cursor: "next" }),
    });
    render(<ContentAccessView callId={null} />);
    await screen.findByRole("option", { name: "bob" });
    fillGate();
    fireEvent.click(screen.getByRole("button", { name: "View calls" }));
    fireEvent.click(await screen.findByRole("button", { name: "Load more calls" }));
    expect(await screen.findByText("Second")).toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent("All matching calls are shown.");
  });

  it("opens a call in the content view without a page load, keeping the reason in memory", async () => {
    const fetchMock = stubRoutes({
      "/api/users": jsonResponse(200, users),
      "/api/v1/admin/users/u2/calls": jsonResponse(200, listPage),
      "/api/v1/admin/calls/call_7Q2K9": jsonResponse(200, call),
      "/api/v1/admin/calls/call_7Q2K9/brief": jsonResponse(200, { call_id: "call_7Q2K9", available: false, version: 0, sha256: null, brief: null }),
      "/api/v1/admin/calls/call_7Q2K9/events": jsonResponse(200, { call_id: "call_7Q2K9", events: [], next_cursor: "" }),
      "/api/v1/admin/calls/call_7Q2K9/transcript": jsonResponse(200, { call_id: "call_7Q2K9", turns: [], quality_flags: [], finalized: true, next_cursor: "" }),
      "/api/v1/admin/calls/call_7Q2K9/recording": jsonResponse(200, { call_id: "call_7Q2K9", status: "partial", content_type: "audio/wav", duration_ms: 0, byte_count: 0, download_path: "/api/v1/calls/call_7Q2K9/recording/audio", sample_rate: 8000, channels: 2, channel_layout: [], quality_flags: [], partial: true, created_at: "2026-01-01T00:00:00Z", finalized_at: null }),
    });
    window.history.replaceState(null, "", "/admin/content");
    render(<ShellLikeContent />);
    await screen.findByRole("option", { name: "bob" });
    fillGate();
    fireEvent.click(screen.getByRole("button", { name: "View calls" }));
    fireEvent.click(await screen.findByRole("link", { name: "Dental office" }));
    // The "Call details" h1 belongs to the shell; this view renders the call facts.
    expect(await screen.findByRole("heading", { name: "Call facts", level: 2 })).toBeInTheDocument();
    const urls = requestedUrls(fetchMock);
    expect(urls.some((url) => url.startsWith("/api/v1/admin/calls/call_7Q2K9?reason="))).toBe(true);
    expect(urls.some((url) => url.startsWith("/api/v1/calls/call_7Q2K9"))).toBe(false);
    expect(window.location.pathname).toBe("/admin/content/calls/call_7Q2K9");
  });
});

describe("adminCallDetailSource", () => {
  it("sends the reason to admin URLs and never uses the owner download_path", () => {
    const source = adminCallDetailSource(REASON, "bob");
    const recording = {
      call_id: "call_7Q2K9",
      download_path: "/api/v1/calls/call_7Q2K9/recording/audio",
    } as never;
    const audio = source.audioUrl(recording);
    expect(audio).toBe(adminRecordingAudioUrl("call_7Q2K9", REASON));
    expect(audio).toContain("/api/v1/admin/calls/call_7Q2K9/recording/audio");
    expect(audio).toContain(`reason=${encodeURIComponent(REASON)}`);
    expect(audio).not.toContain("/api/v1/calls/");
    expect(source.downloadUrl(recording)).toBe(`${audio}&download=1`);
  });

  it("keeps the owner source on download_path", () => {
    const recording = { call_id: "c", download_path: "/api/v1/calls/c/recording/audio" } as never;
    expect(ownerCallDetailSource.audioUrl(recording)).toBe("/api/v1/calls/c/recording/audio");
  });

  it("converts an AdminApiError into a CallsApiError with the same code", async () => {
    stubRoutes({ "/api/v1/admin/calls/call_7Q2K9": jsonResponse(404, { error: { code: "not_found" } }) });
    const source = adminCallDetailSource(REASON, "bob");
    const caught = await source.getCall("call_7Q2K9").catch((error: unknown) => error);
    expect(caught).toBeInstanceOf(CallsApiError);
    expect(caught).toMatchObject({ code: "not_found" });
  });

  it("maps an unknown admin code to internal", async () => {
    stubRoutes({ "/api/v1/admin/calls/call_7Q2K9": jsonResponse(409, { error: { code: "conflict" } }) });
    const source = adminCallDetailSource(REASON, "bob");
    const caught = await source.getCall("call_7Q2K9").catch((error: unknown) => error);
    expect(caught).toBeInstanceOf(CallsApiError);
    expect(caught).toMatchObject({ code: "internal" });
  });

  it("points the back link at the content list with the user's name", () => {
    const source = adminCallDetailSource(REASON, "bob");
    expect(source.back).toEqual({ href: "/admin/content", label: "Back to bob's calls" });
  });

  it("rejects a bad reason before building any request", () => {
    expect(() => adminCallDetailSource("ab", "bob")).toThrow(AdminApiError);
  });
});

describe("contentErrorMessage", () => {
  it("uses the spec sentence for forbidden and the shared copy for others", () => {
    expect(contentErrorMessage("forbidden")).toBe("Only administrators can read call content.");
    expect(contentErrorMessage("network")).toBe("The server could not be reached. Check your connection and try again.");
  });
});

describe("ContentAccessView detail", () => {
  it("shows a Change user control that returns to the gate and drops the list", async () => {
    stubRoutes({
      "/api/users": jsonResponse(200, users),
      "/api/v1/admin/users/u2/calls": jsonResponse(200, listPage),
    });
    render(<ContentAccessView callId={null} />);
    await screen.findByRole("option", { name: "bob" });
    fillGate();
    fireEvent.click(screen.getByRole("button", { name: "View calls" }));
    fireEvent.click(await screen.findByRole("button", { name: "Change user" }));
    expect(await screen.findByRole("heading", { name: "Open a user's calls", level: 2 })).toBeInTheDocument();
    expect(screen.getByLabelText("Reason for access")).toHaveValue("");
    expect(within(document.body).queryByText("Calls for bob")).toBeNull();
  });
});

// Used by the waitFor import so the module stays referenced when the test set grows.
void waitFor;
