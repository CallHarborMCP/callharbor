import { describe, expect, it } from "vitest";
import { ownValue } from "./ownKey";

const table: Readonly<Record<string, string>> = { ok: "Fine" };

describe("ownValue", () => {
  it("returns the value of an own key", () => {
    expect(ownValue(table, "ok")).toBe("Fine");
  });

  it("returns undefined for a key that is not in the table", () => {
    expect(ownValue(table, "missing")).toBeUndefined();
  });

  // Server-supplied codes are untrusted keys. Keys inherited from Object.prototype must not
  // come back as values: a function or object here would break the message or React rendering.
  it("returns undefined for keys inherited from Object.prototype", () => {
    for (const key of ["constructor", "__proto__", "toString", "hasOwnProperty", "valueOf"]) {
      expect(ownValue(table, key)).toBeUndefined();
    }
  });
});
