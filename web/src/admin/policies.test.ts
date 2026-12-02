import { afterEach, describe, expect, it, vi } from "vitest";
import { AdminApiError } from "./adminClient";
import {
  getAIEndpointPolicy,
  getAIProfileDefault,
  getCallPolicyDefaults,
  getStorage,
  getUserCallPolicy,
  putAIEndpointPolicy,
  putAIProfileDefault,
  putCallPolicyDefaults,
  putUserCallPolicy,
} from "./policies";

function jsonResponse(status: number, body: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const installation = {
  max_concurrent_calls_total: 10,
  user_max_concurrent_calls: 2,
  user_max_calls_per_hour: 20,
  max_duration_seconds: 600,
  max_cost_amount: null,
  cost_currency: "USD",
  estimate_rate_per_minute: null,
  allow_prefixes: [],
  deny_prefixes: [],
  ring_timeout_seconds: 30,
};

const defaults = { defaults: { deny_prefixes: ["+1900"] }, installation, updated_at: "2026-01-01T00:00:00Z", updated_by: "admin" };

const userPolicy = {
  user_id: "u1",
  overrides: { max_concurrent_calls: 1 },
  effective: {
    max_concurrent_calls: 1,
    max_calls_per_hour: 20,
    max_duration_seconds: 600,
    allow_prefixes: [],
    deny_prefixes: [],
  },
};

const storage = {
  database_bytes: 100,
  recordings_bytes: 200,
  recording_files: 3,
  recordings_by_status: { recording: 0, complete: 2, partial: 0, failed: 1, deleted: 0 },
  retention_policy: {
    recording_default_days: 30,
    recording_max_days: 90,
    transcript_default_days: 30,
    transcript_max_days: 90,
    audit_retention_days: 365,
    backup_retention_days: 14,
    sweep_interval_seconds: 3600,
  },
  last_sweep: null,
};

describe("policy API", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("reads the last retention pass summary when one has finished", async () => {
    const sweep = {
      finished_at: "2026-12-01T03:00:00Z",
      recordings_deleted: 4,
      recordings_skipped: 0,
      calls_purged: 2,
      call_content_purged: 0,
      audit_purged: true,
      sessions_purged: 0,
      receipts_purged: 0,
      throttles_purged: 0,
      orphan_files_removed: 0,
      probes_removed: 0,
      staging_dirs_removed: 0,
      errors: 1,
    };
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(200, { ...storage, last_sweep: sweep })));
    const usage = await getStorage();
    expect(usage.last_sweep).toMatchObject({ recordings_deleted: 4, audit_purged: true, errors: 1 });
  });

  it("rejects a malformed retention pass summary instead of rendering it", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(200, { ...storage, last_sweep: { finished_at: 12 } })));
    await expect(getStorage()).rejects.toMatchObject({ code: "internal" });
  });

  it("reads and writes the installation call policy defaults with CSRF on the write", async () => {
    const fetchMock = vi.fn().mockResolvedValueOnce(jsonResponse(200, defaults)).mockResolvedValueOnce(jsonResponse(200, defaults));
    vi.stubGlobal("fetch", fetchMock);

    await expect(getCallPolicyDefaults()).resolves.toEqual(defaults);
    await expect(putCallPolicyDefaults("tok", { deny_prefixes: ["+1900"] })).resolves.toEqual(defaults);
    expect(fetchMock.mock.calls[0]?.[0]).toBe("/api/v1/admin/call-policy-defaults");
    expect(fetchMock.mock.calls[1]?.[1]).toMatchObject({ method: "PUT", body: JSON.stringify({ deny_prefixes: ["+1900"] }) });
    expect(fetchMock.mock.calls[1]?.[1]?.headers).toMatchObject({ "X-CSRF-Token": "tok" });
  });

  it("rejects a defaults body that does not match the contract", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(200, { defaults: {} })));
    await expect(getCallPolicyDefaults()).rejects.toMatchObject({ code: "internal" });
  });

  it("encodes the user id in the per-user call policy path", async () => {
    const fetchMock = vi.fn().mockResolvedValue(jsonResponse(200, userPolicy));
    vi.stubGlobal("fetch", fetchMock);

    await expect(getUserCallPolicy("a/b")).resolves.toEqual(userPolicy);
    expect(fetchMock.mock.calls[0]?.[0]).toBe("/api/v1/users/a%2Fb/call-policy");
  });

  it("writes a per-user override with CSRF", async () => {
    const fetchMock = vi.fn().mockResolvedValue(jsonResponse(200, userPolicy));
    vi.stubGlobal("fetch", fetchMock);

    await putUserCallPolicy("tok", "u1", { max_concurrent_calls: 1 });
    expect(fetchMock.mock.calls[0]?.[1]).toMatchObject({
      method: "PUT",
      body: JSON.stringify({ max_concurrent_calls: 1 }),
      headers: expect.objectContaining({ "X-CSRF-Token": "tok" }),
    });
  });

  it("maps a forbidden write to the forbidden code", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(403, { error: { code: "forbidden", message: "no" } })));
    await expect(putCallPolicyDefaults("tok", {})).rejects.toMatchObject({ code: "forbidden" });
  });

  it("maps invalid input from the server", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(400, { error: { code: "invalid_input", message: "bad" } })));
    await expect(putUserCallPolicy("tok", "u1", { max_concurrent_calls: 0 })).rejects.toBeInstanceOf(AdminApiError);
  });

  it("reads storage usage and rejects a malformed body", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(jsonResponse(200, storage)).mockResolvedValueOnce(jsonResponse(200, { database_bytes: 1 })));
    await expect(getStorage()).resolves.toEqual(storage);
    await expect(getStorage()).rejects.toMatchObject({ code: "internal" });
  });

  it("reads and writes the AI endpoint policy access mode only", async () => {
    const policy = { access: "administrators", allowed_networks: ["10.0.0.0/8"], updated_at: null, updated_by: null };
    const fetchMock = vi.fn().mockResolvedValueOnce(jsonResponse(200, policy)).mockResolvedValueOnce(jsonResponse(200, { ...policy, access: "all_users" }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(getAIEndpointPolicy()).resolves.toEqual(policy);
    await expect(putAIEndpointPolicy("tok", "all_users")).resolves.toMatchObject({ access: "all_users" });
    expect(fetchMock.mock.calls[1]?.[1]).toMatchObject({ method: "PUT", body: JSON.stringify({ access: "all_users" }) });
  });

  it("rejects an endpoint policy with an unknown access value", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(200, { access: "everyone", allowed_networks: [] })));
    await expect(getAIEndpointPolicy()).rejects.toMatchObject({ code: "internal" });
  });

  it("reads and sets the installation default AI profile, including clearing it", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(jsonResponse(200, { profile_id: "p1", updated_at: null }))
      .mockResolvedValueOnce(jsonResponse(200, { profile_id: null, updated_at: null }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(getAIProfileDefault()).resolves.toEqual({ profile_id: "p1", updated_at: null });
    await expect(putAIProfileDefault("tok", null)).resolves.toEqual({ profile_id: null, updated_at: null });
    expect(fetchMock.mock.calls[1]?.[1]).toMatchObject({ body: JSON.stringify({ profile_id: null }) });
  });

  it("returns not_found when the default profile is missing", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(404, { error: { code: "not_found", message: "x" } })));
    await expect(putAIProfileDefault("tok", "gone")).rejects.toMatchObject({ code: "not_found" });
  });
});
