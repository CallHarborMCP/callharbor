import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { AIProfileList } from "./AIProfileList";
import { NO_DEFAULT_WARNING, needsDefault } from "./profileForm";
import type { AIProfile } from "./profiles";

function json(status: number, body: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function profile(overrides: Partial<AIProfile> = {}): AIProfile {
  return {
    id: "ai_one",
    name: "Front desk",
    protocol: "realtime_ws",
    primary_transport: "websocket",
    endpoint_url: "wss://api.example.com/v1/realtime",
    model: "gpt-realtime",
    voice: "marin",
    instructions: "",
    has_api_key: true,
    header_names: [],
    handshake_timeout_seconds: 10,
    is_default: false,
    connectivity_status: "unknown",
    connectivity_reason: "",
    connectivity_checked_at: null,
    created_at: "2026-12-01T09:00:00.000Z",
    updated_at: "2026-12-01T09:00:00.000Z",
    ...overrides,
  };
}

/** Routes the list's requests by method and path. */
function routes(handlers: Record<string, () => Response>) {
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const key = `${init?.method ?? "GET"} ${String(input)}`;
    const handler = handlers[key];
    if (handler === undefined) {
      throw new Error(`unexpected request ${key}`);
    }
    return handler();
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

async function loadedList(profiles: AIProfile[]) {
  const fetchMock = routes({ "GET /api/v1/ai-profiles": () => json(200, { profiles }) });
  render(<AIProfileList csrfToken="csrf-list" />);
  await waitFor(() => expect(screen.queryByText("Loading AI profiles...")).toBeNull());
  return fetchMock;
}

function itemFor(name: string): HTMLElement {
  const item = screen.getByText(name, { selector: "p.ch-profile-name" }).closest("li");
  expect(item).not.toBeNull();
  return item as HTMLElement;
}

describe("AIProfileList", () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("shows a loading state until the profiles arrive", async () => {
    routes({ "GET /api/v1/ai-profiles": () => json(200, { profiles: [] }) });
    render(<AIProfileList csrfToken="csrf" />);
    expect(screen.getByText("Loading AI profiles...")).toBeInTheDocument();
    expect(await screen.findByText("You have no AI profiles yet.")).toBeInTheDocument();
  });

  it("shows an empty state with a create action", async () => {
    await loadedList([]);
    expect(screen.getByText("You have no AI profiles yet.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "New AI profile" })).toBeInTheDocument();
  });

  it("lists each profile with protocol, default, connectivity and last-checked text, and no secrets", async () => {
    await loadedList([
      profile({
        id: "ai_a",
        name: "Front desk",
        is_default: true,
        connectivity_status: "verified",
        connectivity_checked_at: "2026-12-01T10:00:00.000Z",
        header_names: ["X-Team"],
      }),
      profile({
        id: "ai_b",
        name: "Night line",
        protocol: "live_ws",
        model: "gpt-live",
        voice: "alloy",
        connectivity_status: "failed",
        connectivity_reason: "auth_rejected",
        connectivity_checked_at: "2026-12-01T11:00:00.000Z",
      }),
    ]);

    const front = itemFor("Front desk");
    expect(within(front).getByText("Realtime (WebSocket)")).toBeInTheDocument();
    expect(within(front).getByText("Default")).toBeInTheDocument();
    expect(within(front).getByText("Verified")).toBeInTheDocument();
    expect(within(front).getByText("gpt-realtime")).toBeInTheDocument();
    expect(within(front).getByText("marin")).toBeInTheDocument();
    expect(within(front).queryByRole("button", { name: "Set as default" })).toBeNull();

    const night = itemFor("Night line");
    expect(within(night).getByText("GPT-Live (WebSocket)")).toBeInTheDocument();
    expect(within(night).getByText("Failed")).toBeInTheDocument();
    expect(within(night).getByText("The provider rejected the API key.")).toBeInTheDocument();
    expect(within(night).getByRole("button", { name: "Set as default" })).toBeInTheDocument();

    expect(document.body.textContent).not.toMatch(/sk-|api_key|X-Team/);
  });

  it("shows a retry action when loading fails", async () => {
    let calls = 0;
    routes({
      "GET /api/v1/ai-profiles": () => {
        calls += 1;
        return calls === 1 ? json(503, { error: { code: "unavailable", message: "The server cannot complete this request right now. Ask the administrator to check the server settings." } }) : json(200, { profiles: [] });
      },
    });
    render(<AIProfileList csrfToken="csrf" />);

    expect(await screen.findByRole("alert")).toHaveTextContent(/Ask the administrator to check the server settings/);
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByText("You have no AI profiles yet.")).toBeInTheDocument();
  });

  it("validates a profile and shows the verified result in the list", async () => {
    const fetchMock = routes({
      "GET /api/v1/ai-profiles": () => json(200, { profiles: [profile({ id: "ai_a", name: "Front desk" })] }),
      "POST /api/v1/ai-profiles/ai_a/validate": () =>
        json(200, { profile_id: "ai_a", connectivity_status: "verified", connectivity_reason: "", checked_at: "2026-12-01T12:00:00.000Z" }),
    });
    render(<AIProfileList csrfToken="csrf-v" />);
    await screen.findByRole("list", { name: "AI profiles" });

    fireEvent.click(within(itemFor("Front desk")).getByRole("button", { name: "Validate connection" }));

    expect(await screen.findByRole("status")).toHaveTextContent("Front desk is verified.");
    expect(within(itemFor("Front desk")).getByText("Verified")).toBeInTheDocument();
    const validateCall = fetchMock.mock.calls.find(([path]) => String(path).endsWith("/validate"));
    expect((validateCall?.[1] as RequestInit).headers).toMatchObject({ "X-CSRF-Token": "csrf-v" });
  });

  it("shows the English reason when validation fails", async () => {
    routes({
      "GET /api/v1/ai-profiles": () => json(200, { profiles: [profile({ id: "ai_a", name: "Front desk" })] }),
      "POST /api/v1/ai-profiles/ai_a/validate": () =>
        json(200, { profile_id: "ai_a", connectivity_status: "failed", connectivity_reason: "protocol_mismatch", checked_at: "2026-12-01T12:00:00.000Z" }),
    });
    render(<AIProfileList csrfToken="csrf" />);
    await screen.findByRole("list", { name: "AI profiles" });

    fireEvent.click(within(itemFor("Front desk")).getByRole("button", { name: "Validate connection" }));

    expect(await screen.findByRole("status")).toHaveTextContent(/could not be verified.*different protocol/);
    expect(within(itemFor("Front desk")).getByText(/different protocol/)).toBeInTheDocument();
  });

  it("reloads the list when a validation result was stale", async () => {
    let listCalls = 0;
    routes({
      "GET /api/v1/ai-profiles": () => {
        listCalls += 1;
        return json(200, { profiles: [profile({ id: "ai_a", name: "Front desk" })] });
      },
      "POST /api/v1/ai-profiles/ai_a/validate": () => json(409, { error: { code: "conflict" } }),
    });
    render(<AIProfileList csrfToken="csrf" />);
    await screen.findByRole("list", { name: "AI profiles" });

    fireEvent.click(within(itemFor("Front desk")).getByRole("button", { name: "Validate connection" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(/changed during the check/);
    await waitFor(() => expect(listCalls).toBe(2));
  });

  it("sets a profile as the default and reloads", async () => {
    let listCalls = 0;
    routes({
      "GET /api/v1/ai-profiles": () => {
        listCalls += 1;
        return json(200, { profiles: [profile({ id: "ai_a", name: "Night line", is_default: listCalls > 1 })] });
      },
      "PUT /api/v1/ai-profiles/ai_a/default": () => json(200, profile({ id: "ai_a", name: "Night line", is_default: true })),
    });
    render(<AIProfileList csrfToken="csrf" />);
    await screen.findByRole("list", { name: "AI profiles" });

    fireEvent.click(within(itemFor("Night line")).getByRole("button", { name: "Set as default" }));

    expect(await screen.findByRole("status")).toHaveTextContent("Night line is now your default AI profile.");
    await waitFor(() => expect(within(itemFor("Night line")).getByText("Default")).toBeInTheDocument());
  });

  it("asks for confirmation before deleting, and keeps the profile when cancelled", async () => {
    const fetchMock = await loadedList([profile({ id: "ai_a", name: "Front desk" })]);

    fireEvent.click(within(itemFor("Front desk")).getByRole("button", { name: "Delete" }));
    const confirm = screen.getByRole("group", { name: "Confirm deleting Front desk" });
    expect(confirm).toHaveTextContent(/Its stored key and headers are removed/);

    fireEvent.click(within(confirm).getByRole("button", { name: "Keep profile" }));
    expect(screen.queryByRole("group", { name: "Confirm deleting Front desk" })).toBeNull();
    expect(fetchMock.mock.calls.some(([, init]) => (init as RequestInit | undefined)?.method === "DELETE")).toBe(false);
  });

  it("deletes a confirmed profile and removes it from the list", async () => {
    const fetchMock = routes({
      "GET /api/v1/ai-profiles": () => json(200, { profiles: [profile({ id: "ai_a", name: "Front desk" })] }),
      "DELETE /api/v1/ai-profiles/ai_a": () => new Response(null, { status: 204 }),
    });
    render(<AIProfileList csrfToken="csrf-d" />);
    await screen.findByRole("list", { name: "AI profiles" });

    fireEvent.click(within(itemFor("Front desk")).getByRole("button", { name: "Delete" }));
    fireEvent.click(screen.getByRole("button", { name: "Delete profile" }));

    expect(await screen.findByRole("status")).toHaveTextContent("Front desk was deleted.");
    expect(screen.getByText("You have no AI profiles yet.")).toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledWith("/api/v1/ai-profiles/ai_a", expect.objectContaining({ method: "DELETE" }));
  });

  it("explains a delete blocked by calls with the server's conflict message and the wait hint", async () => {
    routes({
      "GET /api/v1/ai-profiles": () => json(200, { profiles: [profile({ id: "ai_a", name: "Front desk" })] }),
      "DELETE /api/v1/ai-profiles/ai_a": () =>
        json(409, { error: { code: "conflict", message: "This profile is used by existing calls and cannot be deleted." } }),
    });
    render(<AIProfileList csrfToken="csrf" />);
    await screen.findByRole("list", { name: "AI profiles" });

    fireEvent.click(within(itemFor("Front desk")).getByRole("button", { name: "Delete" }));
    fireEvent.click(screen.getByRole("button", { name: "Delete profile" }));

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("This profile is used by existing calls and cannot be deleted.");
    expect(alert).toHaveTextContent("Wait until no call uses it");
    expect(itemFor("Front desk")).toBeInTheDocument();
  });

  it("opens the create form from the list and returns to the list on cancel", async () => {
    await loadedList([]);

    fireEvent.click(screen.getByRole("button", { name: "New AI profile" }));
    expect(screen.getByRole("heading", { name: "New AI profile" })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(await screen.findByText("You have no AI profiles yet.")).toBeInTheDocument();
  });

  it("opens the edit form for a profile", async () => {
    await loadedList([profile({ id: "ai_a", name: "Front desk" })]);

    fireEvent.click(within(itemFor("Front desk")).getByRole("button", { name: "Edit" }));
    expect(screen.getByRole("heading", { name: "Edit Front desk" })).toBeInTheDocument();
  });
});

describe("keyless AI profiles", () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("explains on the card that a profile with no stored API key is refused until a key is added", async () => {
    await loadedList([profile({ id: "ai_keyless", name: "Upgraded line", has_api_key: false })]);

    expect(within(itemFor("Upgraded line")).getByText("No API key is stored. Calls that use this profile are refused until you add a key.")).toBeInTheDocument();
  });

  it("does not show the keyless explanation on a profile that has a stored API key", async () => {
    await loadedList([profile({ id: "ai_keyed", name: "Front desk", has_api_key: true })]);

    expect(screen.queryByText(/No API key is stored/)).toBeNull();
  });

  it("keeps the Edit action on a keyless profile so a key can be added", async () => {
    await loadedList([profile({ id: "ai_keyless", name: "Upgraded line", has_api_key: false })]);

    expect(within(itemFor("Upgraded line")).getByRole("button", { name: "Edit" })).toBeEnabled();
  });
});

describe("no default AI profile warning", () => {
  it("applies only with two or more profiles and no default", () => {
    expect(needsDefault([])).toBe(false);
    expect(needsDefault([profile({ id: "ai_a" })])).toBe(false);
    expect(needsDefault([profile({ id: "ai_a" }), profile({ id: "ai_b" })])).toBe(true);
    expect(needsDefault([profile({ id: "ai_a", is_default: true }), profile({ id: "ai_b" })])).toBe(false);
  });

  it("shows the warning when two profiles have no default, and hides it once one is the default", async () => {
    routes({
      "GET /api/v1/ai-profiles": () => json(200, { profiles: [profile({ id: "ai_a", name: "A" }), profile({ id: "ai_b", name: "B" })] }),
    });
    const { unmount } = render(<AIProfileList csrfToken="csrf" />);
    await screen.findByRole("list", { name: "AI profiles" });
    expect(screen.getByRole("alert")).toHaveTextContent(NO_DEFAULT_WARNING);
    unmount();
    cleanup();

    routes({
      "GET /api/v1/ai-profiles": () =>
        json(200, { profiles: [profile({ id: "ai_a", name: "A", is_default: true }), profile({ id: "ai_b", name: "B" })] }),
    });
    render(<AIProfileList csrfToken="csrf" />);
    await screen.findByRole("list", { name: "AI profiles" });
    expect(screen.queryByText(NO_DEFAULT_WARNING)).not.toBeInTheDocument();
  });

  it("shows profiles shared by an administrator under Shared with you, read-only, with no actions or secrets", async () => {
    const shared = { ...profile({ id: "ai_shared", name: "Gateway", is_installation_default: true }), access: "granted" as const };
    await loadedList([profile({ id: "ai_own", name: "Front desk" }), shared]);

    const section = screen.getByRole("heading", { level: 2, name: "Shared with you" }).closest("section");
    expect(section).not.toBeNull();
    const card = within(section as HTMLElement).getByText("Gateway", { selector: "p.ch-profile-name" }).closest("li");
    expect(card).not.toBeNull();
    const scoped = within(card as HTMLElement);
    expect(scoped.getByText("Shared by administrator")).toBeInTheDocument();
    expect(scoped.getByText("Installation default")).toBeInTheDocument();
    expect(within(section as HTMLElement).getByText("An administrator shared this profile with you. Your calls can use it, but you cannot change it.")).toBeInTheDocument();
    expect(scoped.queryByRole("button")).toBeNull();
    expect(document.body.textContent).not.toMatch(/sk-|api_key|X-Team/);
    expect(itemFor("Front desk").querySelector("button")).not.toBeNull();
  });

  it("hides Shared with you entirely when nothing is shared", async () => {
    await loadedList([profile({ id: "ai_own", name: "Front desk" })]);
    expect(screen.queryByRole("heading", { name: "Shared with you" })).toBeNull();
  });

  it("counts only owned profiles for the no-default warning", async () => {
    // Two profiles with no default overall, but only one is owned, so the warning must not show.
    const shared = { ...profile({ id: "ai_shared", name: "Gateway" }), access: "granted" as const };
    routes({
      "GET /api/v1/ai-profiles": () => json(200, { profiles: [profile({ id: "ai_a", name: "A" }), shared] }),
    });
    render(<AIProfileList csrfToken="csrf" />);
    await screen.findByRole("list", { name: "AI profiles" });
    expect(screen.queryByText(NO_DEFAULT_WARNING)).not.toBeInTheDocument();
  });
});

describe("AIProfileList with a server-supplied protocol", () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  // The protocol is a server string used as a key into PROTOCOL_LABELS. An inherited key must not
  // render a function as the protocol badge.
  it.each(["constructor", "__proto__"])("shows the fixed unknown-protocol label for the inherited protocol %s", async (protocol) => {
    await loadedList([profile({ protocol: protocol as AIProfile["protocol"] })]);

    expect(itemFor("Front desk")).toHaveTextContent("Unknown protocol");
  });
});
