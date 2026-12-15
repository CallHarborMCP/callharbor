import { afterEach, describe, expect, it, vi } from "vitest";
import { describePreferenceError, getRecordingPreference } from "./preferences";

const INTERNAL = "Something went wrong. Try again.";

function json(status: number, body: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

describe("describePreferenceError with server-supplied codes", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  // The code comes from the response body through a real request, so this covers the
  // path from the server's JSON to the message a user sees.
  it.each(["constructor", "__proto__"])("maps the inherited code %s from a real response to the internal message", async (code) => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(json(400, { error: { code } })));

    const caught = await getRecordingPreference().catch((error: unknown) => error);

    expect(describePreferenceError(caught)).toBe(INTERNAL);
  });

  it("keeps the listed message for a known code", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(json(400, { error: { code: "invalid_input" } })));

    const caught = await getRecordingPreference().catch((error: unknown) => error);

    expect(describePreferenceError(caught)).toMatch(/^The server refused these values/);
  });
});
