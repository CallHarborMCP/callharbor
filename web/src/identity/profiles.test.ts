import { afterEach, describe, expect, it, vi } from "vitest";
import {
  AIProfileError,
  connectivityBadge,
  connectivityReasonMessage,
  createAIProfile,
  deleteAIProfile,
  describeProfileError,
  listAIProfiles,
  setDefaultAIProfile,
  updateAIProfile,
  validateAIProfile,
  validateEndpoint,
  type AIProfileWrite,
} from "./profiles";

const write: AIProfileWrite = {
  name: "Front desk",
  protocol: "realtime_ws",
  endpoint_url: "wss://api.example.com/v1/realtime",
  model: "gpt-realtime",
  voice: "marin",
  instructions: "",
  handshake_timeout_seconds: 10,
};

function json(status: number, body: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function lastCall(fetchMock: ReturnType<typeof vi.fn>): [string, RequestInit] {
  const call = fetchMock.mock.calls.at(-1);
  return [String(call?.[0]), call?.[1] as RequestInit];
}

describe("AI profile API client", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("lists the caller's profiles and returns an empty list for a missing body", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(json(200, { profiles: [] })));
    await expect(listAIProfiles()).resolves.toEqual([]);

    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(json(200, null)));
    await expect(listAIProfiles()).resolves.toEqual([]);
  });

  it("creates with POST, the CSRF header and a body without an id", async () => {
    const fetchMock = vi.fn().mockResolvedValue(json(201, { id: "ai_x", name: "Front desk" }));
    vi.stubGlobal("fetch", fetchMock);

    const created = await createAIProfile("csrf-1", { ...write, api_key: "sk-test-key-1" });

    expect(created.id).toBe("ai_x");
    const [path, init] = lastCall(fetchMock);
    expect(path).toBe("/api/v1/ai-profiles");
    expect(init.method).toBe("POST");
    expect(init.credentials).toBe("same-origin");
    expect((init.headers as Record<string, string>)["X-CSRF-Token"]).toBe("csrf-1");
    expect((init.headers as Record<string, string>)["Content-Type"]).toBe("application/json");
    const body = JSON.parse(String(init.body)) as Record<string, unknown>;
    expect(body).not.toHaveProperty("id");
    expect(body.api_key).toBe("sk-test-key-1");
  });

  it("updates with PUT on the encoded id and omits fields that keep stored values", async () => {
    const fetchMock = vi.fn().mockResolvedValue(json(200, { id: "ai/odd id" }));
    vi.stubGlobal("fetch", fetchMock);

    await updateAIProfile("csrf-2", "ai/odd id", write);

    const [path, init] = lastCall(fetchMock);
    expect(path).toBe("/api/v1/ai-profiles/ai%2Fodd%20id");
    expect(init.method).toBe("PUT");
    const body = JSON.parse(String(init.body)) as Record<string, unknown>;
    expect(body).not.toHaveProperty("api_key");
    expect(body).not.toHaveProperty("headers");
  });

  it("sends DELETE, default and validate as CSRF-protected requests with no body", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(new Response(null, { status: 204 }))
      .mockResolvedValueOnce(json(200, { id: "ai_a" }))
      .mockResolvedValueOnce(json(200, { profile_id: "ai_a", connectivity_status: "verified", connectivity_reason: "", checked_at: "t" }));
    vi.stubGlobal("fetch", fetchMock);

    await deleteAIProfile("csrf-3", "ai_a");
    expect(lastCall(fetchMock)[1].method).toBe("DELETE");

    await setDefaultAIProfile("csrf-3", "ai_a");
    expect(lastCall(fetchMock)[0]).toBe("/api/v1/ai-profiles/ai_a/default");
    expect(lastCall(fetchMock)[1].method).toBe("PUT");

    const result = await validateAIProfile("csrf-3", "ai_a");
    expect(lastCall(fetchMock)[0]).toBe("/api/v1/ai-profiles/ai_a/validate");
    expect(result.connectivity_status).toBe("verified");
    for (const call of fetchMock.mock.calls) {
      expect((call[1] as RequestInit).headers).toMatchObject({ "X-CSRF-Token": "csrf-3" });
    }
  });

  it("surfaces the v1 error code and the server's fixed message", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(json(409, { error: { code: "conflict", message: "This profile is used by existing calls and cannot be deleted." } })),
    );
    const caught = await deleteAIProfile("csrf", "ai_a").catch((error: unknown) => error);
    expect(caught).toMatchObject({ code: "conflict" });
    expect(describeProfileError(caught)).toBe("This profile is used by existing calls and cannot be deleted.");
  });

  it("maps unreadable or unknown errors to internal", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(json(409, { error: { code: "in_use" } })));
    await expect(deleteAIProfile("csrf", "ai_a")).rejects.toMatchObject({ code: "in_use" });

    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response("<html>", { status: 500 })));
    await expect(listAIProfiles()).rejects.toMatchObject({ code: "internal" });
  });

  it("reports a network failure as network", async () => {
    vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new TypeError("offline")));
    await expect(listAIProfiles()).rejects.toBeInstanceOf(AIProfileError);
    await expect(listAIProfiles()).rejects.toMatchObject({ code: "network" });
  });
});

describe("error and status messages", () => {
  it("shows the server's busy message for a rate-limited validation", () => {
    const busy = "The server is busy checking connections. Try again shortly.";
    expect(describeProfileError(new AIProfileError("rate_limited", busy))).toBe(busy);
  });

  it("gives every server code an English message and falls back for unknown codes", () => {
    expect(describeProfileError(new AIProfileError("unavailable"))).toMatch(/server settings/);
    expect(describeProfileError(new AIProfileError("forbidden"))).toMatch(/Reload the page/);
    expect(describeProfileError(new AIProfileError("rate_limited"))).toMatch(/Another connection check/);
    expect(describeProfileError(new AIProfileError("unknown_thing"))).toMatch(/Something went wrong/);
    expect(describeProfileError(new Error("x"))).toMatch(/Something went wrong/);
  });

  it("shows the server's fixed message when it sent one, and never a retired code", () => {
    expect(describeProfileError(new AIProfileError("invalid_input", "The AI profile is not valid. Check the fields and try again."))).toBe(
      "The AI profile is not valid. Check the fields and try again.",
    );
    // A retired code is not in the v1 vocabulary, so it reads as internal.
    expect(describeProfileError(new AIProfileError("in_use"))).toMatch(/Something went wrong/);
    expect(describeProfileError(new AIProfileError("secrets_unavailable"))).toMatch(/Something went wrong/);
  });

  it("explains each validation reason in English and never returns provider text", () => {
    const reasons = [
      "no_api_key",
      "secrets_unavailable",
      "endpoint_blocked",
      "unreachable",
      "timeout",
      "auth_rejected",
      "not_websocket",
      "protocol_mismatch",
      "capability_mismatch",
      "provider_rejected",
    ];
    for (const reason of reasons) {
      expect(connectivityReasonMessage(reason)).not.toMatch(/^connectivity|^\s*$/);
    }
    expect(connectivityReasonMessage("provider_rejected")).toMatch(/startup/);
    expect(connectivityReasonMessage("not_websocket")).toMatch(/WebSocket/);
    expect(connectivityReasonMessage("mystery")).toBe("The connection check failed.");
  });

  it("explains the ChatGPT account reasons in English", () => {
    expect(connectivityReasonMessage("chatgpt_not_connected")).toBe("Connect your ChatGPT account first.");
    expect(connectivityReasonMessage("chatgpt_reauth_required")).toBe("Sign in with ChatGPT again.");
  });

  it("labels each connectivity state", () => {
    expect(connectivityBadge("verified")).toBe("Verified");
    expect(connectivityBadge("failed")).toBe("Failed");
    expect(connectivityBadge("unknown")).toBe("Not checked");
  });
});

describe("validateEndpoint", () => {
  it("accepts wss and loopback ws, and rejects other ws and schemes", () => {
    expect(validateEndpoint("wss://api.example.com/v1/realtime")).toBeNull();
    expect(validateEndpoint("ws://127.0.0.1:4180/v1/realtime")).toBeNull();
    expect(validateEndpoint("ws://localhost:4180/v1/live/sessions")).toBeNull();
    expect(validateEndpoint("ws://example.com/x")).toMatch(/loopback/);
    expect(validateEndpoint("https://example.com/x")).toMatch(/wss/);
    expect(validateEndpoint("not a url")).toMatch(/valid/);
  });
});

describe("server-supplied codes never reach inherited keys", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  // The server code reaches the message table through a real response, not a hand-built error.
  it.each(["constructor", "__proto__"])("maps the inherited code %s from a real response to the internal message", async (code) => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(json(400, { error: { code } })));

    const caught = await listAIProfiles().catch((error: unknown) => error);

    expect(describeProfileError(caught)).toBe("Something went wrong. Try again.");
  });

  it.each(["constructor", "__proto__"])("gives the generic reason for an inherited connectivity reason %s", (reason) => {
    expect(connectivityReasonMessage(reason)).toBe("The connection check failed.");
  });
});
