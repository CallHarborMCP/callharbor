import { afterEach, describe, expect, it, vi } from "vitest";
import { deleteTelephonyProfile, describeTelephonyError, telephonyReasonMessage, TelephonyError } from "./telephonyProfiles";

const INVALID = "The server rejected the profile. Check the name, caller number, connection ID and keys.";
const INTERNAL = "Something went wrong. Try again.";

function json(status: number, body: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

describe("describeTelephonyError with server-supplied keys", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  // Invalid-input detail is a server string used as a key into INVALID_INPUT_COPY.
  it("gives the generic invalid-input message for an inherited invalid-input detail", () => {
    expect(describeTelephonyError(new TelephonyError("invalid_input", "constructor"))).toBe(INVALID);
    expect(describeTelephonyError(new TelephonyError("invalid_input", "__proto__"))).toBe(INVALID);
  });

  it("gives the internal message for an inherited error code", () => {
    expect(describeTelephonyError(new TelephonyError("constructor"))).toBe(INTERNAL);
    expect(describeTelephonyError(new TelephonyError("__proto__"))).toBe(INTERNAL);
  });

  it("keeps the specific copy for a listed invalid-input detail", () => {
    expect(describeTelephonyError(new TelephonyError("invalid_input", "name"))).toBe(`${INVALID} Enter a profile name of at most 128 bytes.`);
  });

  it("tells the user to set webhook API v2 for the unsupported-version reason", () => {
    expect(telephonyReasonMessage("webhook_api_version_unsupported")).toMatch(/webhook API version must be v2/);
    expect(telephonyReasonMessage("constructor")).toMatch(/^Check the connection ID/);
  });

  it("maps an inherited code from a real delete response to the internal message", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(json(400, { error: { code: "constructor" } })));

    const caught = await deleteTelephonyProfile("csrf", "tp_a").catch((error: unknown) => error);

    expect(describeTelephonyError(caught)).toBe(INTERNAL);
  });
});
