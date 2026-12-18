import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { CallDetailView } from "./CallDetailView";

function jsonResponse(status: number, body: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const found = {
  call_id: "call_7Q2K9",
  telephony_profile_id: "tp",
  ai_profile_id: "ap",
  to_number: "+14155550111",
  recipient: "Dental office",
  technical_status: "ended",
  task_outcome: "partial",
  details: {
    outcome_reason_code: "hangup",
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

describe("CallDetailView", () => {
  it("shows the call facts, technical status, task outcome and cost label", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(200, found)));
    render(<CallDetailView callId="call_7Q2K9" />);

    const facts = await screen.findByRole("region", { name: "Call facts" });
    expect(within(facts).getByRole("heading", { level: 2, name: "Call facts" })).toBeInTheDocument();
    expect(within(facts).getByText("Dental office")).toBeInTheDocument();
    expect(within(facts).getByText("+14155550111")).toBeInTheDocument();
    expect(within(facts).getByText("2 min 32 s")).toBeInTheDocument();
    expect(within(facts).getByText("Partial success", { selector: ".ch-badge" })).toBeInTheDocument();
    expect(within(facts).getByText("Confirmed USD 1.25")).toBeInTheDocument();
    expect(within(facts).getByText("Ended", { selector: ".ch-badge" })).toBeInTheDocument();
    // Raw codes are not in the summary. They are in Technical details.
    expect(within(facts).queryByText("hangup")).toBeNull();
    const technical = screen.getByRole("region", { name: "Technical details" });
    expect(within(technical).getByText("hangup")).toBeInTheDocument();
    expect(within(technical).getByText(/Call ended normally/)).toBeInTheDocument();
  });

  it("names the page and links back to the calls list", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(200, found)));
    render(<CallDetailView callId="call_7Q2K9" />);

    expect(await screen.findByRole("link", { name: "Back to calls" })).toHaveAttribute("href", "/calls");
  });

  it("shows 'Call not found' for a missing or foreign call", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(404, { error: { code: "not_found" } })));
    render(<CallDetailView callId="someone-elses" />);

    expect(await screen.findByText("Call not found.")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("shows an alert with retry on a server error and reloads the call", async () => {
    let attempt = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => {
        attempt += 1;
        return attempt === 1 ? jsonResponse(500, { error: { code: "internal" } }) : jsonResponse(200, found);
      }),
    );
    render(<CallDetailView callId="call_7Q2K9" />);

    const alert = await screen.findByRole("alert");
    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));

    expect(await screen.findByRole("region", { name: "Call facts" })).toBeInTheDocument();
  });

  it("shows the no-assessment outcome as Pending assessment", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(jsonResponse(200, { ...found, task_outcome: null, details: { ...found.details, outcome_reason_code: undefined } })),
    );
    render(<CallDetailView callId="call_7Q2K9" />);

    const facts = await screen.findByRole("region", { name: "Call facts" });
    expect(within(facts).getByText("Pending assessment")).toBeInTheDocument();
  });
});
