import { afterEach, describe, expect, it, vi } from "vitest";
import { getDiagnostics } from "./diagnostics";

function jsonResponse(status: number, body: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const byStatus = { queued: 0, initiating: 0, ringing: 0, active: 1, ending: 0, ended: 4, failed: 2 };
const connectivity = { verified: 1, failed: 0, unknown: 2 };

const diagnostics = {
  version: "dev",
  started_at: "2026-01-01T00:00:00Z",
  uptime_seconds: 60,
  schema_version: 15,
  calls_enabled: true,
  master_key_loaded: true,
  oidc_provider_count: 0,
  ai_private_networks: ["10.0.0.0/8"],
  users: { total: 3, active: 2, admins_active: 1 },
  calls: {
    by_status: byStatus,
    active: 1,
    last_24h: { total: 5, failed: 1, failure_reasons: [{ reason: "timeout", count: 1 }] },
  },
  telephony_profiles: connectivity,
  ai_profiles: connectivity,
  storage: { database_bytes: 10, recordings_bytes: 20 },
  retention: { last_sweep: null },
};

describe("getDiagnostics", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("reads the diagnostics for the installation", async () => {
    const fetchMock = vi.fn().mockResolvedValue(jsonResponse(200, diagnostics));
    vi.stubGlobal("fetch", fetchMock);

    await expect(getDiagnostics()).resolves.toEqual(diagnostics);
    expect(fetchMock.mock.calls[0]?.[0]).toBe("/api/v1/admin/diagnostics");
  });

  it("rejects a response missing a required group", async () => {
    const partial: Record<string, unknown> = { ...diagnostics };
    delete partial.calls;
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(200, partial)));
    await expect(getDiagnostics()).rejects.toMatchObject({ code: "internal" });
  });

  it("rejects a call status count that is missing", async () => {
    const broken = { ...diagnostics, calls: { ...diagnostics.calls, by_status: { queued: 0 } } };
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(200, broken)));
    await expect(getDiagnostics()).rejects.toMatchObject({ code: "internal" });
  });

  it("accepts a finished retention pass as the last sweep", async () => {
    const sweep = { finished_at: "2026-11-30T03:00:00Z", recordings_deleted: 2, calls_purged: 1, audit_purged: false, errors: 0 };
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(200, { ...diagnostics, retention: { last_sweep: sweep } })));
    await expect(getDiagnostics()).resolves.toMatchObject({ retention: { last_sweep: sweep } });
  });

  it("rejects a last sweep whose audit_purged is a count rather than the server's boolean", async () => {
    const sweep = { finished_at: "2026-11-30T03:00:00Z", recordings_deleted: 2, calls_purged: 1, audit_purged: 4, errors: 0 };
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(200, { ...diagnostics, retention: { last_sweep: sweep } })));
    await expect(getDiagnostics()).rejects.toMatchObject({ code: "internal" });
  });

  it("rejects a last sweep that is not a retention pass", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(200, { ...diagnostics, retention: { last_sweep: { finished_at: 7 } } })));
    await expect(getDiagnostics()).rejects.toMatchObject({ code: "internal" });
  });

  it("maps forbidden to the forbidden code for non-admins", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(403, { error: { code: "forbidden", message: "x" } })));
    await expect(getDiagnostics()).rejects.toMatchObject({ code: "forbidden" });
  });
});
