import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { CallsView } from "./CallsView";

function jsonResponse(status: number, body: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function makeCall(id: string, overrides: Record<string, unknown> = {}) {
  return {
    call_id: id,
    telephony_profile_id: "tp",
    ai_profile_id: "ap",
    to_number: "+14155550111",
    recipient: `Recipient ${id}`,
    technical_status: "ended",
    task_outcome: "success",
    details: {
      max_duration_seconds: 300,
      record_requested: false,
      record_effective: false,
      task_assessment: null,
      cost: { status: "estimated", amount: "0.40", currency: "USD", source: "estimate" },
    },
    transcript_available: false,
    recording_available: false,
    created_at: "2026-11-30T14:05:00Z",
    updated_at: "2026-11-30T14:08:00Z",
    ended_at: "2026-11-30T14:07:41Z",
    answered_at: "2026-11-30T14:05:09Z",
    duration_seconds: 152,
    ...overrides,
  };
}

/** Records every list request so tests can inspect the query sent. */
function stubList(responder: (url: URL) => Response | Promise<Response>) {
  const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
    const url = new URL(String(input), "http://localhost");
    return responder(url);
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

function listRequests(fetchMock: ReturnType<typeof vi.fn>): URL[] {
  return fetchMock.mock.calls.map(([input]) => new URL(String(input), "http://localhost"));
}

beforeEach(() => {
  window.history.replaceState(null, "", "/calls");
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  window.history.replaceState(null, "", "/");
});

describe("CallsView", () => {
  it("lists calls with recipient, number, status, outcome and cost, each linking to detail", async () => {
    stubList(() => jsonResponse(200, { calls: [makeCall("call_1")], next_cursor: "" }));
    render(<CallsView search="" />);

    const link = await screen.findByRole("link", { name: "Recipient call_1" });
    expect(link).toHaveAttribute("href", "/calls/call_1");
    const row = link.closest("tr") as HTMLElement;
    expect(within(row).getByText("+14155550111")).toBeInTheDocument();
    expect(within(row).getByText("Ended")).toBeInTheDocument();
    expect(within(row).getByText("Success")).toBeInTheDocument();
    expect(within(row).getByText("Estimated USD 0.40")).toBeInTheDocument();
  });

  it("renders one table with a caption and column headers, and no duplicate card list", async () => {
    stubList(() => jsonResponse(200, { calls: [makeCall("call_1")], next_cursor: "" }));
    render(<CallsView search="" />);

    await screen.findByRole("table", { name: "Your calls, newest first" });
    expect(screen.getAllByRole("columnheader").map((h) => h.textContent)).toEqual([
      "Recipient",
      "Started",
      "Duration",
      "Status",
      "Outcome",
      "Cost",
    ]);
    expect(screen.getAllByRole("columnheader")[0]).toHaveAttribute("scope", "col");
    // The number sits under the recipient link, and Started is a date line then a time line.
    const row = screen.getAllByRole("row")[1] as HTMLElement;
    expect(within(row).getByText("+14155550111")).toHaveClass("ch-row-number");
    const started = row.querySelector("time");
    expect(started?.querySelector(".ch-started-date")?.textContent).toMatch(/Nov 30, 2026/);
    expect(started?.querySelector(".ch-started-time")?.textContent).toMatch(/\d{1,2}:\d{2}/);
    // The date and time are separate lines on screen, but their text reads with a space between them.
    expect(started?.textContent).toMatch(/^Nov 30, 2026 \d{1,2}:\d{2}/);
    expect(document.querySelector(".ch-cards")).toBeNull();
  });

  it("uses a card list instead of the table on phone widths", async () => {
    vi.stubGlobal(
      "matchMedia",
      vi.fn((query: string) => ({
        matches: query === "(max-width: 768px)",
        media: query,
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
      })),
    );
    stubList(() => jsonResponse(200, { calls: [makeCall("call_1")], next_cursor: "" }));
    render(<CallsView search="" />);

    await screen.findByRole("link", { name: /Recipient call_1/ });
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    expect(document.querySelector(".ch-cards")).not.toBeNull();
  });

  it("shows 'No recipient recorded' and a time element for missing data", async () => {
    stubList(() => jsonResponse(200, { calls: [makeCall("call_2", { recipient: null })], next_cursor: "" }));
    render(<CallsView search="" />);

    const link = await screen.findByRole("link", { name: "No recipient recorded" });
    const time = within(link.closest("tr") as HTMLElement).getByText(/Nov 30, 2026/).closest("time");
    expect(time).not.toBeNull();
    expect(time).toHaveAttribute("datetime", "2026-11-30T14:05:00.000Z");
    expect(time).toHaveAttribute("title", expect.stringMatching(/Nov 30, 2026/));
  });

  it("reads filters from the URL and sends them to the server", async () => {
    const fetchMock = stubList(() => jsonResponse(200, { calls: [], next_cursor: "" }));
    render(<CallsView search="q=dental&status=failed&outcome=pending" />);

    await waitFor(() => expect(fetchMock).toHaveBeenCalled());
    const [request] = listRequests(fetchMock);
    expect(request.searchParams.get("q")).toBe("dental");
    expect(request.searchParams.get("status")).toBe("failed");
    expect(request.searchParams.get("outcome")).toBe("pending");
    expect(request.searchParams.get("limit")).toBe("20");
    expect(screen.getByLabelText("Search by recipient or number")).toHaveValue("dental");
    expect(screen.getByLabelText("Status")).toHaveValue("failed");
    expect(screen.getByLabelText("Outcome")).toHaveValue("pending");
  });

  it("drops invalid filter values from the URL instead of sending them", async () => {
    const fetchMock = stubList(() => jsonResponse(200, { calls: [], next_cursor: "" }));
    render(<CallsView search="status=bogus&outcome=won" />);

    await waitFor(() => expect(fetchMock).toHaveBeenCalled());
    const [request] = listRequests(fetchMock);
    expect(request.searchParams.has("status")).toBe(false);
    expect(request.searchParams.has("outcome")).toBe(false);
    expect(screen.getByLabelText("Status")).toHaveValue("");
  });

  it("submits the search on Enter and writes it to the URL without adding history", async () => {
    const fetchMock = stubList(() => jsonResponse(200, { calls: [], next_cursor: "" }));
    const replaceSpy = vi.spyOn(window.history, "replaceState");
    render(<CallsView search="" />);
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));

    const input = screen.getByLabelText("Search by recipient or number");
    fireEvent.change(input, { target: { value: "  +1 415  " } });
    fireEvent.submit(input.closest("form") as HTMLFormElement);

    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2));
    expect(listRequests(fetchMock)[1].searchParams.get("q")).toBe("+1 415");
    expect(replaceSpy).toHaveBeenLastCalledWith(null, "", "/calls?q=%2B1+415");
    replaceSpy.mockRestore();
  });

  it("caps the search input at 100 characters and describes the limit on the input", async () => {
    stubList(() => jsonResponse(200, { calls: [], next_cursor: "" }));
    render(<CallsView search="" />);

    const input = screen.getByLabelText("Search by recipient or number");
    expect(input).toHaveAttribute("maxLength", "100");
    expect(input).toHaveAccessibleDescription("Up to 100 characters. Spaces and dashes in numbers are ignored.");
  });

  it("omits the cost from a card when the cost is unavailable, and shows it when known", async () => {
    stubList(() =>
      jsonResponse(200, {
        calls: [
          makeCall("call_known", { details: { ...makeCall("x").details, cost: { status: "known", amount: "0.0112", currency: "USD", source: "provider" } } }),
          makeCall("call_none", { details: { ...makeCall("y").details, cost: { status: "unavailable", amount: null, currency: null, source: null } } }),
        ],
        next_cursor: "",
      }),
    );
    vi.stubGlobal(
      "matchMedia",
      vi.fn((query: string) => ({ matches: query === "(max-width: 768px)", media: query, addEventListener: vi.fn(), removeEventListener: vi.fn() })),
    );
    render(<CallsView search="" />);

    const known = (await screen.findByRole("link", { name: /Recipient call_known/ })).closest("li") as HTMLElement;
    expect(within(known).getByText("Confirmed USD 0.0112")).toBeInTheDocument();
    const none = screen.getByRole("link", { name: /Recipient call_none/ }).closest("li") as HTMLElement;
    expect(within(none).queryByText("Unavailable")).not.toBeInTheDocument();
  });

  it("applies status and outcome selections immediately", async () => {
    const fetchMock = stubList(() => jsonResponse(200, { calls: [], next_cursor: "" }));
    render(<CallsView search="" />);
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));

    fireEvent.change(screen.getByLabelText("Status"), { target: { value: "ringing" } });
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2));
    expect(listRequests(fetchMock)[1].searchParams.get("status")).toBe("ringing");

    fireEvent.change(screen.getByLabelText("Outcome"), { target: { value: "partial" } });
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(3));
    expect(listRequests(fetchMock)[2].searchParams.get("outcome")).toBe("partial");
    expect(window.location.search).toBe("?status=ringing&outcome=partial");
  });

  it("clears every filter from the button and the URL", async () => {
    const fetchMock = stubList(() => jsonResponse(200, { calls: [], next_cursor: "" }));
    render(<CallsView search="q=abc&status=ended" />);
    await waitFor(() => expect(fetchMock).toHaveBeenCalled());

    fireEvent.click(screen.getByRole("button", { name: "Clear filters" }));

    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2));
    expect(window.location.search).toBe("");
    expect(listRequests(fetchMock)[1].searchParams.toString()).toBe("limit=20");
    expect(window.location.search).toBe("");
    expect(screen.getByLabelText("Search by recipient or number")).toHaveValue("");
  });

  it("shows the empty state with no filters", async () => {
    stubList(() => jsonResponse(200, { calls: [], next_cursor: "" }));
    render(<CallsView search="" />);

    expect(await screen.findByText("No calls yet.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Clear filters" })).not.toBeInTheDocument();
  });

  it("shows the filtered empty state with a way to clear filters", async () => {
    stubList(() => jsonResponse(200, { calls: [], next_cursor: "" }));
    render(<CallsView search="status=failed" />);

    expect(await screen.findByText("No calls match these filters.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Show all calls" })).toBeInTheDocument();
  });

  it("loads the next page with the cursor and appends it", async () => {
    const fetchMock = stubList((url) => {
      if (url.searchParams.get("cursor") === "c1") {
        return jsonResponse(200, { calls: [makeCall("call_b")], next_cursor: "" });
      }
      return jsonResponse(200, { calls: [makeCall("call_a")], next_cursor: "c1" });
    });
    render(<CallsView search="" />);

    await screen.findByRole("link", { name: "Recipient call_a" });
    fireEvent.click(screen.getByRole("button", { name: "Load more" }));

    expect(await screen.findByRole("link", { name: "Recipient call_b" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Recipient call_a" })).toBeInTheDocument();
    expect(listRequests(fetchMock)[1].searchParams.get("cursor")).toBe("c1");
    expect(screen.queryByRole("button", { name: "Load more" })).not.toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent("1 more call loaded");
  });

  it("keeps the applied filters on load-more requests", async () => {
    const fetchMock = stubList((url) => {
      if (url.searchParams.get("cursor")) return jsonResponse(200, { calls: [], next_cursor: "" });
      return jsonResponse(200, { calls: [makeCall("call_a")], next_cursor: "c1" });
    });
    render(<CallsView search="status=ended&outcome=success" />);

    await screen.findByRole("link", { name: "Recipient call_a" });
    fireEvent.click(screen.getByRole("button", { name: "Load more" }));

    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2));
    const next = listRequests(fetchMock)[1];
    expect(next.searchParams.get("status")).toBe("ended");
    expect(next.searchParams.get("outcome")).toBe("success");
  });

  it("drops a Load more that resolves after the filters changed, and keeps the new list's cursor", async () => {
    // The old Load more stays pending until the test resolves it by hand.
    let resolveOldLoadMore: ((response: Response) => void) | null = null;
    const fetchMock = stubList((url) => {
      const status = url.searchParams.get("status");
      if (url.searchParams.get("cursor") === "old") {
        return new Promise<Response>((resolve) => {
          resolveOldLoadMore = resolve;
        });
      }
      if (status === "failed") {
        return jsonResponse(200, { calls: [makeCall("call_new")], next_cursor: "new-cursor" });
      }
      return jsonResponse(200, { calls: [makeCall("call_old")], next_cursor: "old" });
    });
    render(<CallsView search="" />);

    await screen.findByRole("link", { name: "Recipient call_old" });
    fireEvent.click(screen.getByRole("button", { name: "Load more" }));
    await waitFor(() => expect(resolveOldLoadMore).not.toBeNull());

    // Change the filter while the old Load more is still pending.
    fireEvent.change(screen.getByLabelText("Status"), { target: { value: "failed" } });
    expect(await screen.findByRole("link", { name: "Recipient call_new" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Load more" })).toBeInTheDocument();

    // The old response arrives now. It must not append a row or replace the cursor.
    await act(async () => {
      resolveOldLoadMore?.(jsonResponse(200, { calls: [makeCall("call_stale")], next_cursor: "stale-cursor" }));
      await Promise.resolve();
    });

    expect(screen.queryByRole("link", { name: "Recipient call_stale" })).not.toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Recipient call_old" })).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Recipient call_new" })).toBeInTheDocument();

    // The Load more button now uses the new list's cursor, not the stale one.
    fireEvent.click(screen.getByRole("button", { name: "Load more" }));
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(4));
    expect(listRequests(fetchMock)[3].searchParams.get("cursor")).toBe("new-cursor");
    expect(listRequests(fetchMock)[3].searchParams.get("status")).toBe("failed");
  });

  it("announces the count of loaded calls in a polite live region", async () => {
    stubList(() => jsonResponse(200, { calls: [makeCall("call_a"), makeCall("call_b")], next_cursor: "" }));
    render(<CallsView search="" />);

    await screen.findByRole("link", { name: "Recipient call_a" });
    await waitFor(() => expect(document.querySelector('[aria-live="polite"]')).toHaveTextContent("Showing 2 calls"));
  });

  it("shows a load-more error without losing the calls already shown", async () => {
    let attempt = 0;
    stubList(() => {
      attempt += 1;
      if (attempt === 1) return jsonResponse(200, { calls: [makeCall("call_a")], next_cursor: "c1" });
      return jsonResponse(500, { error: { code: "internal" } });
    });
    render(<CallsView search="" />);

    await screen.findByRole("link", { name: "Recipient call_a" });
    fireEvent.click(screen.getByRole("button", { name: "Load more" }));

    await waitFor(() =>
      expect(document.querySelector('[aria-live="polite"]')).toHaveTextContent("Something went wrong. Try again."),
    );
    expect(screen.getByRole("link", { name: "Recipient call_a" })).toBeInTheDocument();
  });

  it("shows an error with a retry that reloads the list", async () => {
    let attempt = 0;
    stubList(() => {
      attempt += 1;
      return attempt === 1
        ? jsonResponse(500, { error: { code: "internal" } })
        : jsonResponse(200, { calls: [makeCall("call_a")], next_cursor: "" });
    });
    render(<CallsView search="" />);

    const alert = await screen.findByRole("alert");
    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));

    expect(await screen.findByRole("link", { name: "Recipient call_a" })).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("shows the invalid_input message from the server", async () => {
    stubList(() => jsonResponse(400, { error: { code: "invalid_input" } }));
    render(<CallsView search="" />);

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "These filters could not be used. Clear the filters and try again.",
    );
  });

  it("shows a loading state while the first page is pending", () => {
    stubList(() => new Promise<Response>(() => {}));
    render(<CallsView search="" />);

    expect(screen.getByText("Loading calls…")).toHaveAttribute("aria-busy", "true");
  });
});
