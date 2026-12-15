import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { AuditView } from "./AuditView";
import { auditFieldsFromSearch, auditFiltersFromFields, auditRangeError, displayValue, EMPTY_AUDIT_FIELDS, searchFromAuditFields } from "./auditFilters";
import { stubRoutes, requestedUrls } from "../calls/detailFetchStub";

function jsonResponse(status: number, body: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const users = {
  users: [
    { id: "u1", username: "alice", role: "admin", active: true, oidc_linked: false },
    { id: "u2", username: "bob", role: "user", active: true, oidc_linked: false },
  ],
};

function event(id: number, overrides: Record<string, unknown> = {}) {
  return {
    id,
    occurred_at: "2026-11-30T14:05:00Z",
    actor_user_id: "u1",
    actor_username: "alice",
    actor_role: "admin",
    target_user_id: "u2",
    target_username: "bob",
    action: "user.sessions_revoked",
    resource_type: "user",
    resource_id: "u2",
    outcome: "success",
    detail: { sessions: 2 },
    ...overrides,
  };
}

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  window.history.replaceState(null, "", "/");
});

describe("audit URL state", () => {
  it("reads filters from the query, ignoring an unknown outcome", () => {
    const fields = auditFieldsFromSearch("actor=u1&outcome=denied&from=2026-11-30T14:05&bogus=1");
    expect(fields.actor).toBe("u1");
    expect(fields.outcome).toBe("denied");
    expect(fields.from).toBe("2026-11-30T14:05");
    expect(auditFieldsFromSearch("outcome=nope").outcome).toBe("");
  });

  it("writes only non-empty fields back to the query", () => {
    expect(searchFromAuditFields(EMPTY_AUDIT_FIELDS)).toBe("");
    expect(searchFromAuditFields({ ...EMPTY_AUDIT_FIELDS, action: "user.x", outcome: "failed" })).toBe("action=user.x&outcome=failed");
  });

  it("maps fields to API filters, trimming the action and omitting empty values", () => {
    const filters = auditFiltersFromFields({ ...EMPTY_AUDIT_FIELDS, actor: "u1", action: "  user.x  " });
    expect(filters.actorUserId).toBe("u1");
    expect(filters.action).toBe("user.x");
    expect(filters.targetUserId).toBeUndefined();
    expect(filters.limit).toBe(50);
  });

  it("reports a range where the end is before the start", () => {
    expect(auditRangeError({ ...EMPTY_AUDIT_FIELDS, from: "2026-11-30T15:00", to: "2026-11-30T14:00" })).toBe("The end time must be after the start time.");
    expect(auditRangeError({ ...EMPTY_AUDIT_FIELDS, from: "2026-11-30T14:00", to: "2026-11-30T15:00" })).toBeNull();
  });

  it("renders details as text, never as markup", () => {
    expect(displayValue("<b>x</b>")).toBe("<b>x</b>");
    expect(displayValue(null)).toBe("—");
    expect(displayValue({ a: 1 })).toBe('{"a":1}');
  });
});

describe("AuditView", () => {
  it("shows the loading state, then events with their actor, target and outcome", async () => {
    const fetchMock = stubRoutes({
      "/api/users": jsonResponse(200, users),
      "/api/v1/audit-events": jsonResponse(200, { items: [event(1)], next_cursor: null }),
    });
    render(<AuditView search="" />);
    expect(screen.getByRole("status")).toHaveTextContent("Loading audit events");
    expect(await screen.findByText("user.sessions_revoked")).toBeInTheDocument();
    const region = screen.getByRole("region", { name: "Audit events. Scroll sideways to see more." });
    expect(within(region).getByText("alice")).toBeInTheDocument();
    expect(within(region).getByText("Success")).toBeInTheDocument();
    expect(requestedUrls(fetchMock).some((url) => url.startsWith("/api/v1/audit-events"))).toBe(true);
  });

  // Resource ids are opaque, so each one sits in monospace, as the action column does. The
  // type stays as text before it, and an empty resource keeps the dash.
  it("puts the resource id in monospace after its type, and shows a dash when there is none", async () => {
    stubRoutes({
      "/api/users": jsonResponse(200, users),
      "/api/v1/audit-events": jsonResponse(200, {
        items: [
          event(1, { resource_type: "user", resource_id: "usr_abc123" }),
          event(2, { resource_type: "", resource_id: "", action: "system.start", target_user_id: "", target_username: "" }),
        ],
        next_cursor: null,
      }),
    });
    render(<AuditView search="" />);
    await screen.findByText("system.start");
    const region = screen.getByRole("region", { name: "Audit events. Scroll sideways to see more." });
    const withId = within(region).getByText("usr_abc123");
    expect(withId.tagName).toBe("CODE");
    expect(withId).toHaveClass("ch-resource-id");
    expect(withId.parentElement).toHaveTextContent("user usr_abc123");
    const rows = within(region).getAllByRole("row");
    expect(within(rows[2]).getAllByRole("cell")[4]).toHaveTextContent(/^—$/);
  });

  // Random ids are base64url, so they can contain "-". The dash is a line-break point, so the id must
  // render whole, in one code element, with the break class that keeps its height length-driven.
  it("gives a resource id that contains a dash the ch-resource-id class in one code element", async () => {
    stubRoutes({
      "/api/users": jsonResponse(200, users),
      "/api/v1/audit-events": jsonResponse(200, {
        items: [event(1, { resource_type: "user", resource_id: "usr_0123-456789abcdef" })],
        next_cursor: null,
      }),
    });
    render(<AuditView search="" />);
    const id = await screen.findByText("usr_0123-456789abcdef");
    expect(id.tagName).toBe("CODE");
    expect(id).toHaveClass("ch-resource-id");
  });

  it("shows the resource id in monospace on the phone card, with its type", async () => {
    const original = window.matchMedia;
    window.matchMedia = ((query: string) => ({
      matches: query === "(max-width: 768px)",
      media: query,
      onchange: null,
      addEventListener: () => {},
      removeEventListener: () => {},
      addListener: () => {},
      removeListener: () => {},
      dispatchEvent: () => false,
    })) as unknown as typeof window.matchMedia;
    try {
      stubRoutes({
        "/api/users": jsonResponse(200, users),
        "/api/v1/audit-events": jsonResponse(200, { items: [event(1, { resource_type: "user", resource_id: "usr_abc123" })], next_cursor: null }),
      });
      render(<AuditView search="" />);
      const list = await screen.findByRole("list", { name: "Audit events" });
      const id = within(list).getByText("usr_abc123");
      expect(id.tagName).toBe("CODE");
      expect(id.parentElement).toHaveTextContent("user usr_abc123");
    } finally {
      window.matchMedia = original;
    }
  });

  it("shows the empty state when no event matches", async () => {
    stubRoutes({
      "/api/users": jsonResponse(200, users),
      "/api/v1/audit-events": jsonResponse(200, { items: [], next_cursor: null }),
    });
    render(<AuditView search="" />);
    expect(await screen.findByText("No audit events match these filters.")).toBeInTheDocument();
  });

  it("shows the error state with Try again, and retries", async () => {
    let calls = 0;
    stubRoutes({
      "/api/users": jsonResponse(200, users),
      "/api/v1/audit-events": () => {
        calls += 1;
        return calls === 1 ? jsonResponse(500, { error: { code: "internal" } }) : jsonResponse(200, { items: [event(2)], next_cursor: null });
      },
    });
    render(<AuditView search="" />);
    expect(await screen.findByRole("alert")).toHaveTextContent("The audit log could not be loaded.");
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByText("user.sessions_revoked")).toBeInTheDocument();
  });

  it("shows a forbidden error from the server", async () => {
    stubRoutes({
      "/api/users": jsonResponse(200, users),
      "/api/v1/audit-events": jsonResponse(403, { error: { code: "forbidden" } }),
    });
    render(<AuditView search="" />);
    expect(await screen.findByRole("alert")).toHaveTextContent("You are not allowed to do that.");
  });

  it("puts a server invalid_input refusal on the range field when a time filter is set", async () => {
    // The client accepts this range (start before end), so the refusal must come from the server.
    stubRoutes({
      "/api/users": jsonResponse(200, users),
      "/api/v1/audit-events": jsonResponse(400, { error: { code: "invalid_input" } }),
    });
    render(<AuditView search="from=2026-11-30T14:00&to=2026-11-30T15:00" />);
    const to = await screen.findByLabelText("To");
    expect(to).toHaveAttribute("aria-invalid", "true");
    expect(to).toHaveAccessibleDescription(/Check the start and end times/);
    expect(screen.getByRole("alert")).toHaveTextContent("The server rejected the request.");
  });

  it("puts a server invalid_input refusal on the action field when only an action is set", async () => {
    stubRoutes({
      "/api/users": jsonResponse(200, users),
      "/api/v1/audit-events": jsonResponse(400, { error: { code: "invalid_input" } }),
    });
    render(<AuditView search="action=user.x" />);
    const action = await screen.findByLabelText("Action");
    expect(action).toHaveAttribute("aria-invalid", "true");
    expect(action).toHaveAccessibleDescription(/The action name must be 128 characters or fewer/);
  });

  it("clears the server field error once a valid search succeeds", async () => {
    let calls = 0;
    stubRoutes({
      "/api/users": jsonResponse(200, users),
      "/api/v1/audit-events": () => {
        calls += 1;
        return calls === 1 ? jsonResponse(400, { error: { code: "invalid_input" } }) : jsonResponse(200, { items: [], next_cursor: null });
      },
    });
    render(<AuditView search="action=user.x" />);
    await screen.findByLabelText("Action");
    expect(screen.getByLabelText("Action")).toHaveAttribute("aria-invalid", "true");
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByText("No audit events match these filters.")).toBeInTheDocument();
    expect(screen.getByLabelText("Action")).not.toHaveAttribute("aria-invalid");
  });

  it("loads more events with the cursor, keeps earlier rows, and reports the last page", async () => {
    stubRoutes({
      "/api/users": jsonResponse(200, users),
      "/api/v1/audit-events": (url) =>
        url.searchParams.get("cursor") === "next"
          ? jsonResponse(200, { items: [event(2, { action: "second.event" })], next_cursor: null })
          : jsonResponse(200, { items: [event(1)], next_cursor: "next" }),
    });
    render(<AuditView search="" />);
    fireEvent.click(await screen.findByRole("button", { name: "Load more events" }));
    expect(await screen.findByText("second.event")).toBeInTheDocument();
    expect(screen.getByText("user.sessions_revoked")).toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent("All matching events are shown.");
  });

  it("keeps earlier rows and shows a load-more error", async () => {
    stubRoutes({
      "/api/users": jsonResponse(200, users),
      "/api/v1/audit-events": (url) =>
        url.searchParams.get("cursor") === "next" ? jsonResponse(500, { error: { code: "internal" } }) : jsonResponse(200, { items: [event(1)], next_cursor: "next" }),
    });
    render(<AuditView search="" />);
    fireEvent.click(await screen.findByRole("button", { name: "Load more events" }));
    expect(await screen.findByText("More events could not be loaded.")).toBeInTheDocument();
    expect(screen.getByText("user.sessions_revoked")).toBeInTheDocument();
  });

  it("applies a filter into the URL query, so back and forward can restore it", async () => {
    stubRoutes({
      "/api/users": jsonResponse(200, users),
      "/api/v1/audit-events": jsonResponse(200, { items: [], next_cursor: null }),
    });
    render(<AuditView search="" />);
    await screen.findByText("No audit events match these filters.");
    fireEvent.change(screen.getByLabelText("Outcome"), { target: { value: "denied" } });
    fireEvent.click(screen.getByRole("button", { name: "Apply filters" }));
    await waitFor(() => expect(window.location.search).toBe("?outcome=denied"));
  });

  it("shows a field error and does not query when the end time is before the start", async () => {
    const fetchMock = stubRoutes({
      "/api/users": jsonResponse(200, users),
      "/api/v1/audit-events": jsonResponse(200, { items: [], next_cursor: null }),
    });
    render(<AuditView search="" />);
    await screen.findByText("No audit events match these filters.");
    fireEvent.change(screen.getByLabelText("From"), { target: { value: "2026-11-30T15:00" } });
    fireEvent.change(screen.getByLabelText("To"), { target: { value: "2026-11-30T14:00" } });
    fireEvent.click(screen.getByRole("button", { name: "Apply filters" }));
    expect(await screen.findByText("The end time must be after the start time.")).toBeInTheDocument();
    expect(screen.getByLabelText("To")).toHaveAttribute("aria-invalid", "true");
    const auditCalls = requestedUrls(fetchMock).filter((url) => url.startsWith("/api/v1/audit-events")).length;
    expect(auditCalls).toBe(1);
  });

  it("shows detail rows as key/value text when the disclosure opens", async () => {
    stubRoutes({
      "/api/users": jsonResponse(200, users),
      "/api/v1/audit-events": jsonResponse(200, { items: [event(1, { detail: { reason: "<img src=x>" } })], next_cursor: null }),
    });
    render(<AuditView search="" />);
    await screen.findByText("user.sessions_revoked");
    const toggle = screen.getByRole("button", { name: "Show details" });
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByText("<img src=x>")).toBeInTheDocument();
    expect(document.querySelector("img")).toBeNull();
  });

  it("shows 'System' for system actors and 'Unknown user' for a blank name", async () => {
    stubRoutes({
      "/api/users": jsonResponse(200, users),
      "/api/v1/audit-events": jsonResponse(200, {
        items: [event(1, { actor_role: "system", actor_username: "" }), event(2, { actor_role: "user", actor_username: "", action: "other" })],
        next_cursor: null,
      }),
    });
    render(<AuditView search="" />);
    await screen.findByText("other");
    const region = screen.getByRole("region", { name: "Audit events. Scroll sideways to see more." });
    expect(within(region).getByText("System")).toBeInTheDocument();
    expect(within(region).getByText("Unknown user")).toBeInTheDocument();
  });
});

describe("AuditView with a server-supplied outcome", () => {
  // The outcome is a server string used as a key into OUTCOME_LABELS. An inherited key must not
  // render a function as the badge text.
  it.each(["constructor", "__proto__"])("shows the fixed Unknown badge for the inherited outcome %s", async (outcome) => {
    stubRoutes({
      "/api/users": jsonResponse(200, users),
      "/api/v1/audit-events": jsonResponse(200, { items: [event(1, { outcome })], next_cursor: null }),
    });
    const { container } = render(<AuditView search="" />);

    await waitFor(() => expect(container.querySelector(".ch-badge")).not.toBeNull());
    const badge = container.querySelector(".ch-badge");
    expect(badge?.textContent).toBe("Unknown");
  });
});
