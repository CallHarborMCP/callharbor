import { describe, expect, it } from "vitest";
import { errorCodeOf, sectionErrorMessage } from "./sectionHooks";
import { CallsApiError } from "./api";

describe("errorCodeOf", () => {
  it("keeps the code of a CallsApiError", () => {
    expect(errorCodeOf(new CallsApiError("unavailable"))).toBe("unavailable");
  });

  it("reports anything else as internal", () => {
    expect(errorCodeOf(new TypeError("boom"))).toBe("internal");
  });
});

describe("sectionErrorMessage", () => {
  it("gives network and session problems their own wording", () => {
    expect(sectionErrorMessage("network")).toMatch(/could not be reached/);
    expect(sectionErrorMessage("unauthenticated")).toMatch(/Sign in again/);
  });

  it("uses one generic message for every other code", () => {
    expect(sectionErrorMessage("internal")).toBe("Something went wrong. Try again.");
    expect(sectionErrorMessage("anything_else")).toBe("Something went wrong. Try again.");
  });
});
