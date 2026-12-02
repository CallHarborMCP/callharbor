import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { PoliciesView } from "./PoliciesView";
import { formFromOverrides, overridesFromForm, parsePrefixes } from "./policyForm";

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
  max_cost_amount: "5.00",
  cost_currency: "USD",
  estimate_rate_per_minute: null,
  allow_prefixes: [],
  deny_prefixes: [],
  ring_timeout_seconds: 30,
};

const defaults = {
  defaults: { max_concurrent_calls: null, max_calls_per_hour: null, max_duration_seconds: null, max_cost_amount: null, allow_prefixes: [], deny_prefixes: [] },
  installation,
  updated_at: "2026-01-01T00:00:00Z",
  updated_by: "root",
};

const storage = {
  database_bytes: 2048,
  recordings_bytes: 3145728,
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

const endpoint = { access: "all_users", allowed_networks: ["10.0.0.0/8"], updated_at: null, updated_by: null };

const users = [{ id: "user-1", username: "alice", role: "user", active: true, created_at: "x", updated_at: "x" }];

/** Routes requests by method and path; unknown requests fail loudly. */
function routeAll(handlers: Record<string, () => Response>) {
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const key = `${init?.method ?? "GET"} ${String(input).split("?")[0]}`;
    const handler = handlers[key];
    if (handler === undefined) throw new Error(`unexpected request ${key}`);
    return handler();
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

function baseRoutes(overrides: Record<string, () => Response> = {}) {
  return {
    "GET /api/v1/admin/call-policy-defaults": () => jsonResponse(200, defaults),
    "GET /api/v1/storage": () => jsonResponse(200, storage),
    "GET /api/v1/admin/ai-endpoint-policy": () => jsonResponse(200, endpoint),
    "GET /api/users": () => jsonResponse(200, { users }),
    ...overrides,
  };
}

describe("PoliciesView", () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("shows a loading state for the guardrails before the defaults arrive", async () => {
    routeAll(baseRoutes());
    render(<PoliciesView csrfToken="csrf" />);
    expect(screen.getByText("Loading call guardrails…")).toHaveAttribute("aria-busy", "true");
    expect(await screen.findByLabelText("Concurrent calls per user")).toBeInTheDocument();
  });

  it("shows each installation cap beside its field, and empty fields as inherit", async () => {
    routeAll(baseRoutes());
    render(<PoliciesView csrfToken="csrf" />);

    expect(await screen.findByText("Installation limit: 2")).toBeInTheDocument();
    expect(screen.getByText("Installation limit: 20")).toBeInTheDocument();
    expect(screen.getByText("Installation limit: 600 seconds")).toBeInTheDocument();
    expect(screen.getByText("Installation limit: 5.00 USD")).toBeInTheDocument();
    expect(screen.getByLabelText("Concurrent calls per user")).toHaveValue(null);
    expect(screen.getByText("All users together can run at most 10 calls at once.")).toBeInTheDocument();
  });

  it("saves guardrails with empty fields sent as null and shows a success status", async () => {
    const fetchMock = routeAll(
      baseRoutes({
        "PUT /api/v1/admin/call-policy-defaults": () => jsonResponse(200, { ...defaults, defaults: { ...defaults.defaults, max_calls_per_hour: 5 } }),
      }),
    );
    render(<PoliciesView csrfToken="csrf-p" />);

    fireEvent.change(await screen.findByLabelText("Calls per user per hour"), { target: { value: "5" } });
    fireEvent.click(screen.getByRole("button", { name: "Save guardrails" }));

    expect(await screen.findByText("Global call guardrails saved.")).toBeInTheDocument();
    const put = fetchMock.mock.calls.find(([, init]) => init?.method === "PUT");
    expect(put?.[1]).toMatchObject({ headers: expect.objectContaining({ "X-CSRF-Token": "csrf-p" }) });
    const body = JSON.parse(String((put?.[1] as RequestInit).body));
    expect(body).toMatchObject({ max_calls_per_hour: 5, max_concurrent_calls: null, max_cost_amount: null });
  });

  it("blocks an out-of-range guardrail with a client message and sends nothing", async () => {
    const fetchMock = routeAll(baseRoutes());
    render(<PoliciesView csrfToken="csrf" />);

    fireEvent.change(await screen.findByLabelText("Concurrent calls per user"), { target: { value: "5000" } });
    fireEvent.click(screen.getByRole("button", { name: "Save guardrails" }));

    expect(await screen.findByText("Enter a number from 1 to 1,000.")).toBeInTheDocument();
    expect(screen.getByLabelText("Concurrent calls per user")).toHaveAttribute("aria-invalid", "true");
    expect(fetchMock.mock.calls.some(([, init]) => init?.method === "PUT")).toBe(false);
  });

  it("shows a try-again action and a retry when the guardrails cannot be loaded", async () => {
    let calls = 0;
    routeAll(
      baseRoutes({
        "GET /api/v1/admin/call-policy-defaults": () => {
          calls += 1;
          return calls === 1 ? jsonResponse(503, { error: { code: "unavailable" } }) : jsonResponse(200, defaults);
        },
      }),
    );
    render(<PoliciesView csrfToken="csrf" />);

    expect(await screen.findByRole("alert")).toHaveTextContent("This feature cannot complete right now.");
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByLabelText("Concurrent calls per user")).toBeInTheDocument();
  });

  it("shows the forbidden message and no form when the server refuses the guardrails", async () => {
    routeAll(baseRoutes({ "GET /api/v1/admin/call-policy-defaults": () => jsonResponse(403, { error: { code: "forbidden" } }) }));
    render(<PoliciesView csrfToken="csrf" />);

    expect(await screen.findByRole("alert")).toHaveTextContent("You are not allowed to do that. Reload the page and try again.");
    expect(screen.queryByLabelText("Concurrent calls per user")).toBeNull();
  });

  it("shows storage figures, the retention defaults, and the last pass when one has finished", async () => {
    routeAll(
      baseRoutes({
        "GET /api/v1/storage": () =>
          jsonResponse(200, {
            ...storage,
            last_sweep: {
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
              errors: 0,
            },
          }),
      }),
    );
    render(<PoliciesView csrfToken="csrf" />);

    expect(await screen.findByText("3.0 MB")).toBeInTheDocument();
    // Recordings and transcripts share these values, so both rows show the same text.
    expect(screen.getAllByText("30 days by default, up to 90")).toHaveLength(2);
    expect(screen.getByText("Audit log purged")).toBeInTheDocument();
    expect(screen.queryByText("No retention pass has finished yet.")).not.toBeInTheDocument();
  });

  it("says when no retention pass has finished yet", async () => {
    routeAll(baseRoutes());
    render(<PoliciesView csrfToken="csrf" />);
    expect(await screen.findByText("No retention pass has finished yet.")).toBeInTheDocument();
  });

  it("shows a storage error with a retry, and never a path", async () => {
    routeAll(baseRoutes({ "GET /api/v1/storage": () => jsonResponse(500, { error: { code: "internal" } }) }));
    render(<PoliciesView csrfToken="csrf" />);

    expect(await screen.findByText("Storage usage could not be loaded.")).toBeInTheDocument();
    expect(document.body.textContent).not.toMatch(/\/var\/|\/home\//);
  });

  it("asks for confirmation before narrowing private endpoints, focuses the safe button, and cancels on Escape", async () => {
    const fetchMock = routeAll(baseRoutes());
    render(<PoliciesView csrfToken="csrf" />);

    const administrators = await screen.findByRole("radio", { name: /Administrators only/ });
    fireEvent.click(administrators);
    fireEvent.click(screen.getByRole("button", { name: "Save endpoint access" }));

    const group = await screen.findByRole("group", { name: "Switch private endpoint access to administrators only" });
    expect(within(group).getByRole("button", { name: "Keep current setting" })).toHaveFocus();
    expect(within(group).getByText(/refused the next time/)).toBeInTheDocument();
    expect(fetchMock.mock.calls.some(([, init]) => init?.method === "PUT")).toBe(false);

    fireEvent.keyDown(group, { key: "Escape" });
    expect(screen.queryByRole("group", { name: "Switch private endpoint access to administrators only" })).toBeNull();
    expect(screen.getByRole("radio", { name: /All users/ })).toBeChecked();
  });

  it("sends the narrowing only after the administrator confirms it", async () => {
    const fetchMock = routeAll(
      baseRoutes({
        "PUT /api/v1/admin/ai-endpoint-policy": () => jsonResponse(200, { ...endpoint, access: "administrators" }),
      }),
    );
    render(<PoliciesView csrfToken="csrf-e" />);

    fireEvent.click(await screen.findByRole("radio", { name: /Administrators only/ }));
    fireEvent.click(screen.getByRole("button", { name: "Save endpoint access" }));
    fireEvent.click(await screen.findByRole("button", { name: "Switch to administrators only" }));

    expect(await screen.findByText("Private endpoint access set to Administrators only.")).toBeInTheDocument();
    const put = fetchMock.mock.calls.find(([, init]) => init?.method === "PUT");
    expect(put?.[1]).toMatchObject({ headers: expect.objectContaining({ "X-CSRF-Token": "csrf-e" }) });
  });

  it("widens private endpoints without a confirmation", async () => {
    routeAll(
      baseRoutes({
        "GET /api/v1/admin/ai-endpoint-policy": () => jsonResponse(200, { ...endpoint, access: "administrators" }),
        "PUT /api/v1/admin/ai-endpoint-policy": () => jsonResponse(200, endpoint),
      }),
    );
    render(<PoliciesView csrfToken="csrf" />);

    fireEvent.click(await screen.findByRole("radio", { name: /All users/ }));
    fireEvent.click(screen.getByRole("button", { name: "Save endpoint access" }));

    expect(await screen.findByText("Private endpoint access set to All users.")).toBeInTheDocument();
    expect(screen.queryByRole("group", { name: "Switch private endpoint access to administrators only" })).toBeNull();
  });

  it("shows the operator allowlist read-only with its entries in code", async () => {
    routeAll(baseRoutes());
    render(<PoliciesView csrfToken="csrf" />);
    const list = await screen.findByRole("list", { name: "Operator allowlist" });
    expect(within(list).getByText("10.0.0.0/8").tagName).toBe("CODE");
    expect(screen.getByText("The operator's allowlist sets the outer limit. It cannot be widened here.")).toBeInTheDocument();
  });

  it("loads a user's call policy with effective values after a user is chosen", async () => {
    routeAll(
      baseRoutes({
        "GET /api/v1/users/user-1/call-policy": () =>
          jsonResponse(200, {
            user_id: "user-1",
            overrides: { max_concurrent_calls: 1 },
            effective: { max_concurrent_calls: 1, max_calls_per_hour: 20, max_duration_seconds: 600, max_cost_amount: null, allow_prefixes: [], deny_prefixes: [] },
          }),
      }),
    );
    render(<PoliciesView csrfToken="csrf" />);

    fireEvent.change(await screen.findByRole("combobox", { name: "User" }), { target: { value: "user-1" } });
    expect(await screen.findByText("Set for this user: 1")).toBeInTheDocument();
    expect(screen.getByText("From installation: 20")).toBeInTheDocument();
    expect(screen.getByRole("heading", { level: 3, name: "Call policy for alice" })).toBeInTheDocument();
  });
});

describe("policy form helpers", () => {
  it("turns an empty numeric field into null and keeps non-empty values", () => {
    const result = overridesFromForm({
      max_concurrent_calls: "",
      max_calls_per_hour: "12",
      max_duration_seconds: " ",
      max_cost_amount: "",
      allow_prefixes: "",
      deny_prefixes: "",
    });
    expect(result).toEqual({
      body: {
        max_concurrent_calls: null,
        max_calls_per_hour: 12,
        max_duration_seconds: null,
        max_cost_amount: null,
        allow_prefixes: [],
        deny_prefixes: [],
      },
    });
  });

  it("rejects non-integer, out-of-range and malformed values with the field named", () => {
    const result = overridesFromForm({
      max_concurrent_calls: "1.5",
      max_calls_per_hour: "0",
      max_duration_seconds: "1e3",
      max_cost_amount: "1.2345678",
      allow_prefixes: "+1415\nnope",
      deny_prefixes: "",
    });
    expect("problems" in result).toBe(true);
    if (!("problems" in result)) return;
    const fields = result.problems.map((problem) => problem.field);
    expect(fields).toEqual(expect.arrayContaining(["max_concurrent_calls", "max_calls_per_hour", "max_duration_seconds", "max_cost_amount", "allow_prefixes"]));
  });

  it("reads prefixes one per line and drops blank lines", () => {
    expect(parsePrefixes("+1415\r\n\n +1650 \n")).toEqual(["+1415", "+1650"]);
  });

  it("maps server overrides to form text, with null as empty", () => {
    expect(formFromOverrides({ max_calls_per_hour: 7, deny_prefixes: ["+1900", "+1976"] })).toEqual({
      max_concurrent_calls: "",
      max_calls_per_hour: "7",
      max_duration_seconds: "",
      max_cost_amount: "",
      allow_prefixes: "",
      deny_prefixes: "+1900\n+1976",
    });
  });
});
