import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { DashboardView } from "./DashboardView";

function jsonResponse(status: number, body: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const zeroOutcomes = { success: 0, partial: 0, failed: 0, unknown: 0, pending: 0 };
const zeroStatuses = { queued: 0, initiating: 0, ringing: 0, active: 0, ending: 0, ended: 0, failed: 0 };

function stats(overrides: Record<string, unknown> = {}) {
  return {
    days: 7,
    since: "2026-11-24T00:00:00Z",
    total_calls: 12,
    technical_status: { ...zeroStatuses, ended: 9, failed: 3 },
    connected_calls: 7,
    task_outcome: { ...zeroOutcomes, success: 3, partial: 1, failed: 2, unknown: 1, pending: 5 },
    cost: {
      confirmed: [
        { currency: "USD", amount: "1.25", calls: 3 },
        { currency: "EUR", amount: "0.90", calls: 1 },
      ],
      estimated: [{ currency: "USD", amount: "0.40", calls: 2 }],
      unavailable_calls: 6,
    },
    ...overrides,
  };
}

const call = {
  call_id: "call_7Q2K9",
  telephony_profile_id: "tp",
  ai_profile_id: "ap",
  to_number: "+14155550111",
  recipient: "Dental office",
  technical_status: "ended",
  task_outcome: "success",
  details: {
    max_duration_seconds: 300,
    record_requested: false,
    record_effective: false,
    task_assessment: null,
    cost: { status: "known", amount: "1.25", currency: "USD", source: "provider" },
  },
  transcript_available: false,
  recording_available: false,
  created_at: "2026-11-30T14:05:00Z",
  updated_at: "2026-11-30T14:08:00Z",
  ended_at: "2026-11-30T14:07:41Z",
  answered_at: "2026-11-30T14:05:09Z",
  duration_seconds: 152,
};

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("DashboardView", () => {
  it("shows connected calls separately from task success", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.startsWith("/api/v1/call-stats")) return jsonResponse(200, stats());
        return jsonResponse(200, { calls: [], next_cursor: "" });
      }),
    );
    render(<DashboardView />);

    expect(await screen.findByText("Reached the recipient — not the same as task success")).toBeInTheDocument();
    const connected = screen.getByText("Connected calls").closest(".ch-stat") as HTMLElement;
    expect(within(connected).getByText("7")).toBeInTheDocument();
  });

  it("shows the success rate over assessed calls only", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.startsWith("/api/v1/call-stats")) return jsonResponse(200, stats());
        return jsonResponse(200, { calls: [], next_cursor: "" });
      }),
    );
    render(<DashboardView />);

    // 3 successes of 7 assessed (pending excluded) is 43%.
    expect(await screen.findByText("43%")).toBeInTheDocument();
    expect(screen.getByText("3 of 7 assessed calls")).toBeInTheDocument();
  });

  it("shows a dash when no calls have been assessed", async () => {
    const none = stats({ task_outcome: { ...zeroOutcomes, pending: 4 } });
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.startsWith("/api/v1/call-stats")) return jsonResponse(200, none);
        return jsonResponse(200, { calls: [], next_cursor: "" });
      }),
    );
    render(<DashboardView />);

    expect(await screen.findByText("—")).toBeInTheDocument();
    expect(screen.getByText("No assessed calls yet")).toBeInTheDocument();
  });

  it("keeps confirmed and estimated costs in separate groups per currency", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.startsWith("/api/v1/call-stats")) return jsonResponse(200, stats());
        return jsonResponse(200, { calls: [], next_cursor: "" });
      }),
    );
    render(<DashboardView />);

    const confirmed = (await screen.findByRole("heading", { name: "Confirmed (provider-reported)" })).parentElement as HTMLElement;
    expect(within(confirmed).getByText("USD")).toBeInTheDocument();
    expect(within(confirmed).getByText("1.25")).toBeInTheDocument();
    expect(within(confirmed).getByText("EUR")).toBeInTheDocument();
    expect(within(confirmed).queryByText("0.40")).not.toBeInTheDocument();

    const estimated = screen.getByRole("heading", { name: "Estimated" }).parentElement as HTMLElement;
    expect(within(estimated).getByText("0.40")).toBeInTheDocument();
    expect(within(estimated).queryByText("1.25")).not.toBeInTheDocument();

    expect(screen.getByText("6 calls without cost data")).toBeInTheDocument();
    // No cross-currency or confirmed-plus-estimated total is ever rendered.
    const costSection = screen.getByRole("heading", { name: "Cost" }).closest("section") as HTMLElement;
    expect(within(costSection).queryByText(/total/i)).not.toBeInTheDocument();
  });

  it("uses the singular for one call without cost data", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.startsWith("/api/v1/call-stats")) {
          return jsonResponse(200, stats({ cost: { confirmed: [], estimated: [], unavailable_calls: 1 } }));
        }
        return jsonResponse(200, { calls: [], next_cursor: "" });
      }),
    );
    render(<DashboardView />);

    expect(await screen.findByText("1 call without cost data")).toBeInTheDocument();
  });

  it("requests the selected window and marks it pressed", async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.startsWith("/api/v1/call-stats")) return jsonResponse(200, stats());
      return jsonResponse(200, { calls: [], next_cursor: "" });
    });
    vi.stubGlobal("fetch", fetchMock);
    render(<DashboardView />);
    await screen.findByText("Total calls");

    expect(screen.getByRole("button", { name: "Last 7 days" })).toHaveAttribute("aria-pressed", "true");
    fireEvent.click(screen.getByRole("button", { name: "Last 30 days" }));
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith("/api/v1/call-stats?days=30", expect.anything()));
    expect(screen.getByRole("button", { name: "Last 30 days" })).toHaveAttribute("aria-pressed", "true");

    fireEvent.click(screen.getByRole("button", { name: "All time" }));
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith("/api/v1/call-stats", expect.anything()));
  });

  it("lists only technical states that have calls, inside a collapsed technical status section", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.startsWith("/api/v1/call-stats")) return jsonResponse(200, stats());
        return jsonResponse(200, { calls: [], next_cursor: "" });
      }),
    );
    render(<DashboardView />);

    const heading = await screen.findByRole("heading", { name: "Technical status" });
    const details = heading.closest("details") as HTMLDetailsElement;
    expect(details.open).toBe(false);
    // The fixture has only ended (9) and failed (3) calls, so the zero states are not listed.
    expect(within(details).getByText("Ended")).toBeInTheDocument();
    expect(within(details).getByText("Failed")).toBeInTheDocument();
    expect(within(details).queryByText("Queued")).not.toBeInTheDocument();
    expect(within(details).queryByText("Ringing")).not.toBeInTheDocument();
  });

  it("hides the breakdown panels when the window has no calls, and keeps the recent list", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.startsWith("/api/v1/call-stats")) {
          return jsonResponse(200, stats({ total_calls: 0, connected_calls: 0, task_outcome: zeroOutcomes, technical_status: zeroStatuses, cost: { confirmed: [], estimated: [], unavailable_calls: 0 } }));
        }
        return jsonResponse(200, { calls: [], next_cursor: "" });
      }),
    );
    render(<DashboardView />);

    expect(await screen.findByText("No calls yet. Calls placed through MCP or the API appear here.")).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Task outcomes" })).not.toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Technical status" })).not.toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Cost" })).not.toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Recent calls" })).toBeInTheDocument();
  });

  it("shows the empty state for a new account", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.startsWith("/api/v1/call-stats")) {
          return jsonResponse(200, stats({ total_calls: 0, connected_calls: 0, task_outcome: zeroOutcomes, cost: { confirmed: [], estimated: [], unavailable_calls: 0 } }));
        }
        return jsonResponse(200, { calls: [], next_cursor: "" });
      }),
    );
    render(<DashboardView />);

    expect(await screen.findByText("No calls yet. Calls placed through MCP or the API appear here.")).toBeInTheDocument();
  });

  it("lists the five most recent calls with a link to each and to all calls", async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.startsWith("/api/v1/call-stats")) return jsonResponse(200, stats());
      return jsonResponse(200, { calls: [call], next_cursor: "" });
    });
    vi.stubGlobal("fetch", fetchMock);
    render(<DashboardView />);

    const link = await screen.findByRole("link", { name: /Dental office/ });
    expect(link).toHaveAttribute("href", "/calls/call_7Q2K9");
    expect(fetchMock).toHaveBeenCalledWith("/api/v1/calls?limit=5", expect.anything());
    expect(screen.getByRole("link", { name: "View all calls" })).toHaveAttribute("href", "/calls");
  });

  it("shows the stats error with a retry that reloads them", async () => {
    let attempt = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.startsWith("/api/v1/call-stats")) {
          attempt += 1;
          return attempt === 1 ? jsonResponse(500, { error: { code: "internal" } }) : jsonResponse(200, stats());
        }
        return jsonResponse(200, { calls: [], next_cursor: "" });
      }),
    );
    render(<DashboardView />);

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Something went wrong. Try again.");
    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));

    expect(await screen.findByText("Total calls")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("shows a recent-calls error with retry", async () => {
    let attempt = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.startsWith("/api/v1/call-stats")) return jsonResponse(200, stats());
        attempt += 1;
        return attempt === 1 ? new Response("gateway", { status: 502 }) : jsonResponse(200, { calls: [call], next_cursor: "" });
      }),
    );
    render(<DashboardView />);

    const alert = await screen.findByRole("alert");
    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));

    expect(await screen.findByRole("link", { name: /Dental office/ })).toBeInTheDocument();
  });
});
