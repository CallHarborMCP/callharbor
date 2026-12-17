import { describe, expect, it } from "vitest";
import {
  adminCallPath,
  adminPath,
  callDetailPath,
  callsPath,
  parseRoute,
  sectionPath,
  settingsPath,
} from "./routes";

describe("parseRoute", () => {
  it("maps each top-level path to its section", () => {
    expect(parseRoute("/")).toEqual({ section: "dashboard" });
    expect(parseRoute("/calls")).toEqual({ section: "calls", callId: null });
    expect(parseRoute("/users")).toEqual({ section: "users" });
    expect(parseRoute("/profiles")).toEqual({ section: "profiles" });
    expect(parseRoute("/apps")).toEqual({ section: "apps" });
    expect(parseRoute("/settings")).toEqual({ section: "settings", page: "appearance" });
  });

  it("maps each settings sub-page path to its page", () => {
    expect(parseRoute("/settings/recording")).toEqual({ section: "settings", page: "recording" });
    expect(parseRoute("/settings/sign-in")).toEqual({ section: "settings", page: "sign-in" });
  });

  it("treats unknown and non-listed settings sub-pages as not-found", () => {
    expect(parseRoute("/settings/x")).toEqual({ section: "not-found" });
    expect(parseRoute("/settings/appearance")).toEqual({ section: "not-found" });
    expect(parseRoute("/settings/recording/extra")).toEqual({ section: "not-found" });
    expect(parseRoute("/settings/")).toEqual({ section: "settings", page: "appearance" });
  });

  it("maps each administration area path to its section", () => {
    for (const area of ["users", "policies", "sharing", "audit", "diagnostics", "content"] as const) {
      expect(parseRoute(`/admin/${area}`)).toEqual({ section: "admin", area, callId: null });
      expect(parseRoute(adminPath(area))).toEqual({ section: "admin", area, callId: null });
    }
  });

  it("reads the call id from the admin content detail path and decodes it", () => {
    expect(parseRoute("/admin/content/calls/call_7Q2K9")).toEqual({ section: "admin", area: "content", callId: "call_7Q2K9" });
    expect(parseRoute("/admin/content/calls/a%20b")).toEqual({ section: "admin", area: "content", callId: "a b" });
  });

  it("treats malformed admin content detail paths as not-found", () => {
    expect(parseRoute("/admin/content/calls/")).toEqual({ section: "not-found" });
    expect(parseRoute("/admin/content/calls/abc/extra")).toEqual({ section: "not-found" });
    expect(parseRoute("/admin/content/calls/%E0%A4%A")).toEqual({ section: "not-found" });
    expect(parseRoute("/admin/audit/calls/abc")).toEqual({ section: "not-found" });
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
    expect(parseRoute("/settings/")).toEqual({ section: "settings", page: "appearance" });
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
    expect(settingsPath("appearance")).toBe("/settings");
    expect(settingsPath("recording")).toBe("/settings/recording");
    expect(settingsPath("sign-in")).toBe("/settings/sign-in");
    expect(callsPath()).toBe("/calls");
    expect(callsPath("q=abc&status=ended")).toBe("/calls?q=abc&status=ended");
    expect(callDetailPath("call/1")).toBe("/calls/call%2F1");
    expect(adminCallPath("call/1")).toBe("/admin/content/calls/call%2F1");
  });
});
