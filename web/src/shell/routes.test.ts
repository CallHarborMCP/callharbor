import { describe, expect, it } from "vitest";
import { adminPath, callDetailPath, callsPath, parseRoute, sectionPath } from "./routes";

describe("parseRoute", () => {
  it("maps each top-level path to its section", () => {
    expect(parseRoute("/")).toEqual({ section: "dashboard" });
    expect(parseRoute("/calls")).toEqual({ section: "calls", callId: null });
    expect(parseRoute("/users")).toEqual({ section: "users" });
    expect(parseRoute("/profiles")).toEqual({ section: "profiles" });
    expect(parseRoute("/apps")).toEqual({ section: "apps" });
    expect(parseRoute("/settings")).toEqual({ section: "settings" });
  });

  it("maps each administration area path to its section", () => {
    for (const area of ["users", "policies", "sharing", "audit", "diagnostics", "content"] as const) {
      expect(parseRoute(`/admin/${area}`)).toEqual({ section: "admin", area });
      expect(parseRoute(adminPath(area))).toEqual({ section: "admin", area });
    }
  });

  it("treats unknown administration areas and bare /admin as not-found", () => {
    expect(parseRoute("/admin")).toEqual({ section: "not-found" });
    expect(parseRoute("/admin/")).toEqual({ section: "not-found" });
    expect(parseRoute("/admin/secrets")).toEqual({ section: "not-found" });
    expect(parseRoute("/admin/users/extra")).toEqual({ section: "not-found" });
  });

  it("reads the call id from the detail path and decodes it", () => {
    expect(parseRoute("/calls/call_7Q2K9")).toEqual({ section: "calls", callId: "call_7Q2K9" });
    expect(parseRoute("/calls/a%20b")).toEqual({ section: "calls", callId: "a b" });
  });

  it("ignores a trailing slash", () => {
    expect(parseRoute("/calls/")).toEqual({ section: "calls", callId: null });
    expect(parseRoute("/settings/")).toEqual({ section: "settings" });
  });

  it("treats unknown and malformed paths as not-found", () => {
    expect(parseRoute("/callsx")).toEqual({ section: "not-found" });
    expect(parseRoute("/calls/abc/extra")).toEqual({ section: "not-found" });
    expect(parseRoute("/calls/%E0%A4%A")).toEqual({ section: "not-found" });
  });
});

describe("path builders", () => {
  it("builds section and call paths", () => {
    expect(sectionPath("users")).toBe("/users");
    expect(sectionPath("dashboard")).toBe("/");
    expect(callsPath()).toBe("/calls");
    expect(callsPath("q=abc&status=ended")).toBe("/calls?q=abc&status=ended");
    expect(callDetailPath("call/1")).toBe("/calls/call%2F1");
  });
});
