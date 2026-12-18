import { afterEach, describe, expect, it, vi } from "vitest";
import {
  ChatGPTError,
  describeChatGPTError,
  disconnectChatGPT,
  finishChatGPTSignIn,
  getChatGPTConnection,
  listChatGPTModels,
  startChatGPTAuthorization,
  UNCONFIRMED_REVOCATION_MESSAGE,
} from "./chatgpt";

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

describe("ChatGPT connection API client", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("reads the connection with GET and no CSRF header", async () => {
    const fetchMock = vi.fn().mockResolvedValue(json(200, { status: "connected", email: "a@example.com", connected_at: null, access_expires_at: null, plan_usage_enabled: true }));
    vi.stubGlobal("fetch", fetchMock);

    const connection = await getChatGPTConnection();

    expect(connection.status).toBe("connected");
    const [path, init] = lastCall(fetchMock);
    expect(path).toBe("/api/v1/chatgpt-connection");
    expect(init.method).toBe("GET");
    expect(init.headers).not.toHaveProperty("X-CSRF-Token");
  });

  it("starts an attempt with POST, the CSRF header and an empty JSON body", async () => {
    const attempt = { authorization_url: "https://auth.openai.com/authorize?state=x", redirect_uri: "http://127.0.0.1:1455/auth/callback", expires_at: "2026-12-18T10:10:00Z" };
    const fetchMock = vi.fn().mockResolvedValue(json(201, attempt));
    vi.stubGlobal("fetch", fetchMock);

    await expect(startChatGPTAuthorization("csrf-a")).resolves.toEqual(attempt);

    const [path, init] = lastCall(fetchMock);
    expect(path).toBe("/api/v1/chatgpt-connection/authorize");
    expect(init.method).toBe("POST");
    expect(init.headers).toMatchObject({ "X-CSRF-Token": "csrf-a", "Content-Type": "application/json" });
    expect(JSON.parse(String(init.body))).toEqual({});
  });

  it("sends the pasted callback address as callback_url with CSRF", async () => {
    const fetchMock = vi.fn().mockResolvedValue(json(200, { status: "connected", email: null, connected_at: null, access_expires_at: null, plan_usage_enabled: true }));
    vi.stubGlobal("fetch", fetchMock);
    const address = "http://127.0.0.1:1455/auth/callback?code=c&state=s";

    await finishChatGPTSignIn("csrf-b", address);

    const [path, init] = lastCall(fetchMock);
    expect(path).toBe("/api/v1/chatgpt-connection/callback");
    expect(init.method).toBe("POST");
    expect((init.headers as Record<string, string>)["X-CSRF-Token"]).toBe("csrf-b");
    expect(JSON.parse(String(init.body))).toEqual({ callback_url: address });
  });

  it("disconnects with DELETE and CSRF, and returns the remote revocation outcome", async () => {
    const connection = { status: "disconnected", email: null, connected_at: null, access_expires_at: null, plan_usage_enabled: false };
    const fetchMock = vi.fn().mockResolvedValue(json(200, { connection, remote_revocation: "unconfirmed" }));
    vi.stubGlobal("fetch", fetchMock);

    const result = await disconnectChatGPT("csrf-c");

    expect(result.remote_revocation).toBe("unconfirmed");
    const [path, init] = lastCall(fetchMock);
    expect(path).toBe("/api/v1/chatgpt-connection");
    expect(init.method).toBe("DELETE");
    expect((init.headers as Record<string, string>)["X-CSRF-Token"]).toBe("csrf-c");
  });

  it("lists models with GET and returns them in the server's order", async () => {
    const body = {
      models: [
        { id: "gpt-b", display_name: "Second" },
        { id: "gpt-a", display_name: "First" },
      ],
      fetched_at: "2026-12-18T10:00:00Z",
      voice_capability: "unverified",
    };
    const fetchMock = vi.fn().mockResolvedValue(json(200, body));
    vi.stubGlobal("fetch", fetchMock);

    const list = await listChatGPTModels();

    expect(list.models.map((model) => model.id)).toEqual(["gpt-b", "gpt-a"]);
    expect(list.voice_capability).toBe("unverified");
    const [path, init] = lastCall(fetchMock);
    expect(path).toBe("/api/v1/chatgpt-connection/models");
    expect(init.method).toBe("GET");
  });

  it("maps a network failure to the network code, never a provider message", async () => {
    vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new TypeError("offline")));

    const caught = await getChatGPTConnection().catch((error: unknown) => error);

    expect(caught).toBeInstanceOf(ChatGPTError);
    expect((caught as ChatGPTError).code).toBe("network");
    expect(describeChatGPTError(caught)).toMatch(/could not be reached/);
  });

  it("carries the server's known error code through, and ignores its message text", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(json(400, { error: { code: "invalid_input", message: "provider said: invalid_grant for user@example.com" } })),
    );

    const caught = await finishChatGPTSignIn("csrf", "http://127.0.0.1:1455/auth/callback?state=x").catch((error: unknown) => error);

    expect((caught as ChatGPTError).code).toBe("invalid_input");
    expect(describeChatGPTError(caught)).toBe("That sign-in could not be completed. Start again.");
    expect(describeChatGPTError(caught)).not.toMatch(/invalid_grant|example\.com/);
  });

  it("maps an unknown code to the status it implies, and an unknown status to internal", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(json(409, { error: { code: "something_new" } })));
    const conflict = await listChatGPTModels().catch((error: unknown) => error);
    expect((conflict as ChatGPTError).code).toBe("conflict");
    expect(describeChatGPTError(conflict)).toMatch(/This is a different ChatGPT account\. Disconnect first to switch accounts\./);

    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(json(500, { error: { code: "internal" } })));
    const internal = await listChatGPTModels().catch((error: unknown) => error);
    expect((internal as ChatGPTError).code).toBe("internal");
  });

  it("maps 429 and 503 to their friendly messages", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(json(429, { error: { code: "rate_limited" } })));
    const limited = await startChatGPTAuthorization("csrf").catch((error: unknown) => error);
    expect(describeChatGPTError(limited)).toMatch(/Too many sign-in attempts/);

    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(json(503, { error: { code: "unavailable" } })));
    const unavailable = await listChatGPTModels().catch((error: unknown) => error);
    expect(describeChatGPTError(unavailable)).toMatch(/could not be reached right now/);
  });

  it("exposes the fixed unconfirmed-revocation guidance", () => {
    expect(UNCONFIRMED_REVOCATION_MESSAGE).toMatch(/ChatGPT Settings/);
  });
});
