import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { DiagnosticsView } from "./DiagnosticsView";
import { uptimeLabel } from "./diagnosticsFormat";
import { stubRoutes } from "../calls/detailFetchStub";

function jsonResponse(status: number, body: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const byStatus = { queued: 0, initiating: 0, ringing: 0, active: 1, ending: 0, ended: 4, failed: 2 };
const connectivity = { verified: 1, failed: 0, unknown: 2 };

const diagnostics = {
  version: "1.2.3",
  started_at: "2026-11-01T00:00:00Z",
  uptime_seconds: 90061,
  schema_version: 15,
  calls_enabled: false,
  master_key_loaded: true,
  oidc_provider_count: 1,
  ai_private_networks: ["10.0.0.0/8"],
  users: { total: 3, active: 2, admins_active: 1 },
  calls: {
    by_status: byStatus,
    active: 1,
    last_24h: { total: 5, failed: 1, failure_reasons: [{ reason: "timeout", count: 1 }] },
  },
  telephony_profiles: connectivity,
  ai_profiles: connectivity,
  storage: { database_bytes: 2048, recordings_bytes: 3145728 },
  retention: { last_sweep: null },
};

const finishedSweep = { finished_at: "2026-11-30T03:00:00Z", recordings_deleted: 2, calls_purged: 1, audit_purged: true, errors: 0 };

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("uptimeLabel", () => {
  it("shows days, hours and minutes, dropping seconds", () => {
    expect(uptimeLabel(90061)).toBe("1 day, 1 hour, 1 minute");
    expect(uptimeLabel(59)).toBe("0 minutes");
    expect(uptimeLabel(7200)).toBe("2 hours, 0 minutes");
  });
});

describe("DiagnosticsView", () => {
  it("shows the loading state, then the summary cards and the panels", async () => {
    stubRoutes({ "/api/v1/admin/diagnostics": jsonResponse(200, diagnostics) });
    render(<DiagnosticsView />);
    expect(screen.getByRole("status")).toHaveTextContent("Loading diagnostics");
    expect(await screen.findByText("Active users")).toBeInTheDocument();
    expect(screen.getByText("Outbound calls").nextElementSibling).toHaveTextContent(
      "Disabled. Needs a public URL and the master key.",
    );
    expect(screen.getByText("10.0.0.0/8")).toBeInTheDocument();
    expect(screen.getByText("1 day, 1 hour, 1 minute")).toBeInTheDocument();
    expect(screen.getByText("Counts and states only. No call content, secrets or file paths are shown.")).toBeInTheDocument();
  });

  it("shows the no-sweep copy when no retention pass has finished", async () => {
    stubRoutes({ "/api/v1/admin/diagnostics": jsonResponse(200, diagnostics) });
    render(<DiagnosticsView />);
    expect(await screen.findByText("No retention pass has finished yet.")).toBeInTheDocument();
  });

  it("shows the last sweep counts when a pass has finished", async () => {
    stubRoutes({ "/api/v1/admin/diagnostics": jsonResponse(200, { ...diagnostics, retention: { last_sweep: finishedSweep } }) });
    render(<DiagnosticsView />);
    expect(await screen.findByText("Audit log purged")).toBeInTheDocument();
    expect(screen.getByText("Recordings deleted").nextElementSibling).toHaveTextContent("2");
  });

  it("shows the first-load error with Try again, and retries", async () => {
    let calls = 0;
    stubRoutes({
      "/api/v1/admin/diagnostics": () => {
        calls += 1;
        return calls === 1 ? jsonResponse(500, { error: { code: "internal" } }) : jsonResponse(200, diagnostics);
      },
    });
    render(<DiagnosticsView />);
    expect(await screen.findByRole("alert")).toHaveTextContent("Diagnostics could not be loaded.");
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByText("Active users")).toBeInTheDocument();
  });

  it("keeps the values on screen when a refresh fails, and says so", async () => {
    let calls = 0;
    stubRoutes({
      "/api/v1/admin/diagnostics": () => {
        calls += 1;
        return calls === 1 ? jsonResponse(200, diagnostics) : jsonResponse(500, { error: { code: "internal" } });
      },
    });
    render(<DiagnosticsView />);
    await screen.findByText("Active users");
    fireEvent.click(screen.getByRole("button", { name: "Refresh diagnostics" }));
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toMatch(/^Refresh failed\. Showing values from .+\.$/);
    expect(screen.getByText("Active users")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Version", level: 2 })).toBeInTheDocument();
  });

  it("clears the refresh failure after a successful refresh", async () => {
    let calls = 0;
    stubRoutes({
      "/api/v1/admin/diagnostics": () => {
        calls += 1;
        return calls === 2 ? jsonResponse(500, { error: { code: "internal" } }) : jsonResponse(200, diagnostics);
      },
    });
    render(<DiagnosticsView />);
    await screen.findByText("Active users");
    fireEvent.click(screen.getByRole("button", { name: "Refresh diagnostics" }));
    await screen.findByRole("alert");
    fireEvent.click(screen.getByRole("button", { name: "Refresh diagnostics" }));
    await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
  });

  it("shows failure reasons when there are some, and the empty note when there are none", async () => {
    stubRoutes({ "/api/v1/admin/diagnostics": jsonResponse(200, diagnostics) });
    const { unmount } = render(<DiagnosticsView />);
    expect(await screen.findByText("timeout")).toBeInTheDocument();
    unmount();
    cleanup();
    stubRoutes({
      "/api/v1/admin/diagnostics": jsonResponse(200, {
        ...diagnostics,
        calls: { ...diagnostics.calls, last_24h: { total: 0, failed: 0, failure_reasons: [] } },
      }),
    });
    render(<DiagnosticsView />);
    expect(await screen.findByText("No failed calls in the last 24 hours.")).toBeInTheDocument();
  });

  it("points storage at Policies rather than repeating the figures", async () => {
    stubRoutes({ "/api/v1/admin/diagnostics": jsonResponse(200, diagnostics) });
    render(<DiagnosticsView />);
    const link = await screen.findByRole("link", { name: "Policies" });
    expect(link).toHaveAttribute("href", "/admin/policies");
  });
});
