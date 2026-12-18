import { describe, expect, it } from "vitest";
import {
  buildWrite,
  byteLength,
  draftFromProfile,
  emptyDraft,
  hasDraftErrors,
  MAX_HEADER_VALUE,
  MAX_HEADERS,
  RESERVED_HEADERS,
  sendableTimeout,
  validateDraft,
  type ProfileDraft,
} from "./profileForm";
import type { AIProfile } from "./profiles";

const valid: ProfileDraft = {
  ...emptyDraft("live_ws"),
  name: "  Front desk  ",
  endpoint: " wss://api.example.com/v1/live/sessions ",
  model: " gpt-live ",
  voice: "alloy",
  instructions: "Be brief.",
  timeout: "10",
};

const stored: AIProfile = {
  id: "ai_stored",
  name: "Stored",
  protocol: "realtime_ws",
  primary_transport: "websocket",
  endpoint_url: "wss://api.example.com/v1/realtime",
  model: "gpt-realtime",
  voice: "marin",
  instructions: "Greet the caller.",
  has_api_key: true,
  credential_source: "api_key",
  model_source: "manual",
  header_names: ["X-Team"],
  handshake_timeout_seconds: 12,
  is_default: true,
  connectivity_status: "verified",
  connectivity_reason: "",
  connectivity_checked_at: "2026-12-01T10:00:00.000Z",
  created_at: "2026-12-01T09:00:00.000Z",
  updated_at: "2026-12-01T09:00:00.000Z",
};

describe("validateDraft", () => {
  it("accepts a complete draft", () => {
    expect(validateDraft(valid)).toEqual({});
    expect(hasDraftErrors(validateDraft(valid))).toBe(false);
  });

  it("requires a name, model and voice", () => {
    const errors = validateDraft({ ...valid, name: "  ", model: "", voice: " " });
    expect(errors.name).toMatch(/name/);
    expect(errors.model).toMatch(/model/);
    expect(errors.voice).toMatch(/voice/);
    expect(hasDraftErrors(errors)).toBe(true);
  });

  it("rejects an endpoint that is not wss or loopback ws", () => {
    expect(validateDraft({ ...valid, endpoint: "ws://example.com/x" }).endpoint).toMatch(/loopback/);
    expect(validateDraft({ ...valid, endpoint: "https://example.com/x" }).endpoint).toMatch(/wss/);
    expect(validateDraft({ ...valid, endpoint: "not a url" }).endpoint).toMatch(/valid/);
  });

  it("bounds the handshake timeout to whole seconds from 2 to 30", () => {
    for (const bad of ["", "1", "31", "2.5", "abc"]) {
      expect(validateDraft({ ...valid, timeout: bad }).timeout, bad).toMatch(/2 to 30/);
    }
    expect(validateDraft({ ...valid, timeout: "2" }).timeout).toBeUndefined();
    expect(validateDraft({ ...valid, timeout: "30" }).timeout).toBeUndefined();
  });

  it("counts instructions in bytes, not characters", () => {
    const multibyte = "é".repeat(4097); // 8194 bytes
    expect(byteLength(multibyte)).toBe(8194);
    expect(validateDraft({ ...valid, instructions: multibyte }).instructions).toMatch(/8192 bytes/);
    expect(validateDraft({ ...valid, instructions: "é".repeat(4096) }).instructions).toBeUndefined();
  });

  it("mirrors the server length limits for name, model and voice, counting code points", () => {
    // 128 code points is the limit. 128 emoji is 256 UTF-16 units, so counting units would wrongly refuse it.
    const emoji128 = "😀".repeat(128);
    expect(validateDraft({ ...valid, name: emoji128 }).name).toBeUndefined();
    expect(validateDraft({ ...valid, name: `${emoji128}x` }).name).toMatch(/at most 128 characters/);
    expect(validateDraft({ ...valid, model: "m".repeat(256) }).model).toBeUndefined();
    expect(validateDraft({ ...valid, model: "m".repeat(257) }).model).toMatch(/at most 256 characters/);
    expect(validateDraft({ ...valid, voice: "v".repeat(128) }).voice).toBeUndefined();
    expect(validateDraft({ ...valid, voice: "v".repeat(129) }).voice).toMatch(/at most 128 characters/);
  });

  it("bounds the endpoint to 8 through 2048 code points, after the scheme check", () => {
    // wss://a.b is 8 characters, the smallest the server accepts.
    expect(validateDraft({ ...valid, endpoint: "wss://a.b" }).endpoint).toBeUndefined();
    const long = `wss://example.test/${"a".repeat(2048 - "wss://example.test/".length)}`;
    expect(long.length).toBe(2048);
    expect(validateDraft({ ...valid, endpoint: long }).endpoint).toBeUndefined();
    expect(validateDraft({ ...valid, endpoint: `${long}a` }).endpoint).toMatch(/between 8 and 2048/);
    // The scheme rule still wins for a short non-wss address.
    expect(validateDraft({ ...valid, endpoint: "ws://a.b" }).endpoint).toMatch(/loopback/);
  });

  it("counts the trimmed name and model, since those are the values sent", () => {
    expect(validateDraft({ ...valid, name: `  ${"n".repeat(128)}  ` }).name).toBeUndefined();
  });

  it("refuses reserved headers case-insensitively, naming the header in canonical form", () => {
    const headers = (rows: { name: string; value: string }[]) => validateDraft({ ...valid, headers: rows }).headers;
    expect(headers([{ name: "authorization", value: "Bearer x" }])).toBe("Authorization is set by CallHarbor from the API key; remove this header.");
    expect(headers([{ name: "AUTHORIZATION", value: "x" }])).toMatch(/^Authorization is set by CallHarbor/);
    expect(headers([{ name: "host", value: "evil.example" }])).toBe("Host is reserved by CallHarbor and cannot be set here; remove this header.");
    expect(headers([{ name: "sec-websocket-key", value: "k" }])).toBe("Sec-Websocket-Key is reserved by CallHarbor and cannot be set here; remove this header.");
    expect(headers([{ name: "Transfer-Encoding", value: "chunked" }])).toMatch(/Transfer-Encoding is reserved/);
    expect(headers([{ name: "Upgrade", value: "h2c" }])).toMatch(/Upgrade is reserved/);
  });

  it("lists every reserved header the server lists, and allows the headers that are not reserved", () => {
    const reserved = ["Authorization", "Connection", "Content-Length", "Host", "Sec-Websocket-Accept", "Sec-Websocket-Extensions", "Sec-Websocket-Key", "Sec-Websocket-Protocol", "Sec-Websocket-Version", "Te", "Trailer", "Transfer-Encoding", "Upgrade"];
    expect(RESERVED_HEADERS.size).toBe(reserved.length);
    for (const name of reserved) {
      expect(validateDraft({ ...valid, headers: [{ name, value: "x" }] }).headers, name).toBeDefined();
    }
    // Custom headers the provider may need stay allowed, including a name that only contains a reserved word.
    expect(validateDraft({ ...valid, headers: [{ name: "X-Authorization-Hint", value: "x" }] }).headers).toBeUndefined();
    expect(validateDraft({ ...valid, headers: [{ name: "OpenAI-Beta", value: "realtime=v1" }] }).headers).toBeUndefined();
  });

  it("refuses more than 16 headers, and a value over 1024 bytes", () => {
    const sixteen = Array.from({ length: MAX_HEADERS }, (_, index) => ({ name: `X-H${index}`, value: "v" }));
    expect(validateDraft({ ...valid, headers: sixteen }).headers).toBeUndefined();
    expect(validateDraft({ ...valid, headers: [...sixteen, { name: "X-H16", value: "v" }] }).headers).toMatch(/at most 16 custom headers/);
    expect(validateDraft({ ...valid, headers: [{ name: "X-Big", value: "a".repeat(MAX_HEADER_VALUE) }] }).headers).toBeUndefined();
    expect(validateDraft({ ...valid, headers: [{ name: "X-Big", value: "a".repeat(MAX_HEADER_VALUE + 1) }] }).headers).toMatch(/X-Big" must be at most 1024 bytes/);
    // The limit counts bytes, so a multi-byte value is refused at 1024 bytes even with fewer characters.
    expect(validateDraft({ ...valid, headers: [{ name: "X-Big", value: "é".repeat(513) }] }).headers).toMatch(/at most 1024 bytes/);
  });

  it("refuses duplicate, empty, malformed and multi-line header names or values", () => {
    const headers = (rows: { name: string; value: string }[]) => validateDraft({ ...valid, headers: rows }).headers;
    expect(headers([{ name: "", value: "x" }])).toMatch(/needs a name/);
    expect(headers([{ name: "bad name", value: "x" }])).toMatch(/not allowed/);
    expect(headers([{ name: "X-A", value: "1" }, { name: "x-a", value: "2" }])).toMatch(/more than once/);
    expect(headers([{ name: "X-A", value: "line\nbreak" }])).toMatch(/line break/);
    expect(headers([{ name: "X-Team", value: "ok" }])).toBeUndefined();
  });

  it("skips header checks when the stored header set is kept", () => {
    expect(validateDraft({ ...valid, headers: null }).headers).toBeUndefined();
  });
});

describe("buildWrite", () => {
  it("trims text fields, sends the timeout as a number and never sends an id", () => {
    const write = buildWrite(valid);
    expect(write).toEqual({
      name: "Front desk",
      protocol: "live_ws",
      endpoint_url: "wss://api.example.com/v1/live/sessions",
      model: "gpt-live",
      voice: "alloy",
      instructions: "Be brief.",
      handshake_timeout_seconds: 10,
      headers: {},
      credential_source: "api_key",
      model_source: "manual",
    });
    expect(write).not.toHaveProperty("id");
    expect(write).not.toHaveProperty("api_key");
    expect(write).not.toHaveProperty("api_secret_id");
  });

  it("sends a typed key as api_key and trims it", () => {
    expect(buildWrite({ ...valid, apiKey: "  sk-live-123  " }).api_key).toBe("sk-live-123");
  });

  it("omits api_key when the field is blank, so a stored key is kept", () => {
    expect(buildWrite({ ...valid, apiKey: "   " })).not.toHaveProperty("api_key");
  });

  it("sends api_secret_id null when the stored key is removed, and drops any typed key", () => {
    const write = buildWrite({ ...valid, removeKey: true, apiKey: "sk-ignored" });
    expect(write.api_secret_id).toBeNull();
    expect(write).not.toHaveProperty("api_key");
  });

  it("never sends a handshake timeout outside 2..30, and sends 10 when the text is unusable", () => {
    expect(sendableTimeout("2")).toBe(2);
    expect(sendableTimeout("30")).toBe(30);
    expect(sendableTimeout("0")).toBe(10);
    expect(sendableTimeout("1")).toBe(10);
    expect(sendableTimeout("31")).toBe(10);
    expect(sendableTimeout("2.5")).toBe(10);
    expect(sendableTimeout("")).toBe(10);
    expect(buildWrite({ ...valid, timeout: "0" }).handshake_timeout_seconds).toBe(10);
    expect(buildWrite({ ...valid, timeout: "30" }).handshake_timeout_seconds).toBe(30);
  });

  it("builds a headers object from named rows, and omits it when kept", () => {
    const write = buildWrite({ ...valid, headers: [{ name: " X-Team ", value: "ops" }, { name: "X-Env", value: "" }] });
    expect(write.headers).toEqual({ "X-Team": "ops", "X-Env": "" });
    expect(buildWrite({ ...valid, headers: null })).not.toHaveProperty("headers");
  });

  it("starts an edit from the stored profile without any secret or header value", () => {
    const draft = draftFromProfile(stored);
    expect(draft).toMatchObject({ name: "Stored", protocol: "realtime_ws", timeout: "12", apiKey: "", removeKey: false, headers: null });
    expect(JSON.stringify(draft)).not.toMatch(/sk-|secret/i);
    expect(buildWrite(draft)).not.toHaveProperty("api_key");
  });

  it("writes a ChatGPT profile as live_ws with no key fields, even when a key was typed earlier", () => {
    const write = buildWrite({
      ...valid,
      protocol: "realtime_ws",
      credentialSource: "chatgpt",
      modelSource: "discovered",
      apiKey: "sk-typed-then-switched",
      removeKey: true,
    });
    expect(write).toMatchObject({ protocol: "live_ws", credential_source: "chatgpt", model_source: "discovered" });
    expect(write).not.toHaveProperty("api_key");
    expect(write).not.toHaveProperty("api_secret_id");
    expect(JSON.stringify(write)).not.toContain("sk-typed-then-switched");
  });

  it("sends an API key profile's credential_source and keeps the stored key rules", () => {
    const write = buildWrite({ ...valid, credentialSource: "api_key", modelSource: "manual", apiKey: "sk-live-9" });
    expect(write).toMatchObject({ credential_source: "api_key", model_source: "manual", api_key: "sk-live-9" });
  });
});
