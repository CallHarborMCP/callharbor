import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { SharingView } from "./SharingView";

function jsonResponse(status: number, body: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const alice = { id: "user-1", username: "alice", role: "user", active: true, created_at: "x", updated_at: "x" };
const bob = { id: "user-2", username: "bob", role: "user", active: false, created_at: "x", updated_at: "x" };

const aiProfile = {
  id: "ai_1",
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
  access: "owner",
};

const telnyxProfile = {
  id: "tp_1",
  name: "Main line",
  caller_number: "+14155550100",
  connection_id: "conn-42",
  connectivity_status: "verified",
  connectivity_reason: "",
  connectivity_checked_at: null,
  created_at: "2026-12-01T09:00:00.000Z",
  updated_at: "2026-12-01T09:00:00.000Z",
  access: "owner",
};

const grant = { user_id: "user-1", granted_by: "root", created_at: "2026-12-01T10:00:00Z" };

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
    "GET /api/users": () => jsonResponse(200, { users: [alice, bob] }),
    "GET /api/v1/ai-profiles": () => jsonResponse(200, { profiles: [aiProfile] }),
    "GET /api/v1/telephony-profiles": () => jsonResponse(200, { telephony_profiles: [telnyxProfile] }),
    "GET /api/v1/admin/ai-profile-default": () => jsonResponse(200, { profile_id: null, updated_at: null }),
    "GET /api/v1/ai-profiles/ai_1/grants": () => jsonResponse(200, { grants: [] }),
    "GET /api/v1/telephony-profiles/tp_1/grants": () => jsonResponse(200, { grants: [] }),
    ...overrides,
  };
}

async function openSharing(profileName: string) {
  const card = (await screen.findByText(profileName, { selector: "p.ch-profile-name" })).closest("li");
  expect(card).not.toBeNull();
  fireEvent.click(within(card as HTMLElement).getByRole("button", { name: "Share with users" }));
  return card as HTMLElement;
}

describe("SharingView", () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("shows a loading state before the sharing data arrives", async () => {
    routeAll(baseRoutes());
    render(<SharingView csrfToken="csrf" />);
    expect(screen.getByText("Loading sharing…")).toHaveAttribute("aria-busy", "true");
    expect(await screen.findByRole("heading", { level: 2, name: "Installation default AI profile" })).toBeInTheDocument();
  });

  it("shows the forbidden message and no sharing controls when the server refuses the profiles", async () => {
    routeAll(baseRoutes({ "GET /api/v1/ai-profiles": () => jsonResponse(403, { error: { code: "forbidden" } }) }));
    render(<SharingView csrfToken="csrf" />);

    expect(await screen.findByRole("alert")).toHaveTextContent("You are not allowed to do that. Reload the page and try again.");
    expect(screen.queryByRole("combobox", { name: "Installation default AI profile" })).toBeNull();
  });

  it("shows a retry when the sharing data cannot be loaded", async () => {
    let calls = 0;
    routeAll(
      baseRoutes({
        "GET /api/users": () => {
          calls += 1;
          return calls === 1 ? jsonResponse(500, { error: { code: "internal" } }) : jsonResponse(200, { users: [alice] });
        },
      }),
    );
    render(<SharingView csrfToken="csrf" />);
    expect(await screen.findByRole("alert")).toHaveTextContent("Something went wrong. Try again.");
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByRole("heading", { level: 2, name: "Your AI profiles" })).toBeInTheDocument();
  });

  it("sets the installation default AI profile and reports the name", async () => {
    const fetchMock = routeAll(
      baseRoutes({
        "PUT /api/v1/admin/ai-profile-default": () => jsonResponse(200, { profile_id: "ai_1", updated_at: "x" }),
      }),
    );
    render(<SharingView csrfToken="csrf-s" />);

    fireEvent.change(await screen.findByRole("combobox", { name: "Installation default AI profile" }), { target: { value: "ai_1" } });
    fireEvent.click(screen.getByRole("button", { name: "Save default" }));

    expect(await screen.findByText("Installation default set to Front desk.")).toBeInTheDocument();
    const put = fetchMock.mock.calls.find(([, init]) => init?.method === "PUT");
    expect(put?.[1]).toMatchObject({ headers: expect.objectContaining({ "X-CSRF-Token": "csrf-s" }) });
  });

  it("offers only active users who are not yet granted in the share select", async () => {
    routeAll(baseRoutes());
    render(<SharingView csrfToken="csrf" />);

    const card = await openSharing("Front desk");
    const select = await within(card).findByRole("combobox", { name: "User to share with" });
    const options = within(select).getAllByRole("option").map((option) => option.textContent);
    // bob is deactivated, so the server would refuse a grant to him; he is not offered.
    expect(options).toEqual(["Choose a user", "alice"]);
  });

  it("says every active user already has access when all of them are granted", async () => {
    routeAll(baseRoutes({ "GET /api/v1/ai-profiles/ai_1/grants": () => jsonResponse(200, { grants: [grant] }) }));
    render(<SharingView csrfToken="csrf" />);

    const card = await openSharing("Front desk");
    expect(await within(card).findByText("Every active user already has access.")).toBeInTheDocument();
    expect(within(card).queryByRole("combobox", { name: "User to share with" })).toBeNull();
  });

  it("shares a profile with a user and reports the grant", async () => {
    let granted = false;
    const fetchMock = routeAll(
      baseRoutes({
        "GET /api/v1/ai-profiles/ai_1/grants": () => jsonResponse(200, { grants: granted ? [grant] : [] }),
        "PUT /api/v1/ai-profiles/ai_1/grants/user-1": () => {
          granted = true;
          return new Response(null, { status: 204 });
        },
      }),
    );
    render(<SharingView csrfToken="csrf-g" />);

    const card = await openSharing("Front desk");
    fireEvent.change(await within(card).findByRole("combobox", { name: "User to share with" }), { target: { value: "user-1" } });
    fireEvent.click(within(card).getByRole("button", { name: "Share with user" }));

    expect(await screen.findByText("Front desk is now shared with alice.")).toBeInTheDocument();
    const put = fetchMock.mock.calls.find(([, init]) => init?.method === "PUT");
    expect(put?.[1]).toMatchObject({ headers: expect.objectContaining({ "X-CSRF-Token": "csrf-g" }) });
  });

  it("asks before stopping a share, focuses Keep sharing, and keeps the grant on Escape", async () => {
    const fetchMock = routeAll(baseRoutes({ "GET /api/v1/ai-profiles/ai_1/grants": () => jsonResponse(200, { grants: [grant] }) }));
    render(<SharingView csrfToken="csrf" />);

    const card = await openSharing("Front desk");
    fireEvent.click(await within(card).findByRole("button", { name: "Stop sharing with alice" }));

    const group = within(card).getByRole("group", { name: "Stop sharing Front desk with alice" });
    expect(within(group).getByRole("button", { name: "Keep sharing" })).toHaveFocus();
    expect(within(group).getByText(/Calls already in progress are not affected/)).toBeInTheDocument();

    fireEvent.keyDown(group, { key: "Escape" });
    expect(within(card).queryByRole("group", { name: "Stop sharing Front desk with alice" })).toBeNull();
    expect(fetchMock.mock.calls.some(([, init]) => init?.method === "DELETE")).toBe(false);
  });

  it("stops sharing after confirmation and reports it", async () => {
    let revoked = false;
    const fetchMock = routeAll(
      baseRoutes({
        "GET /api/v1/ai-profiles/ai_1/grants": () => jsonResponse(200, { grants: revoked ? [] : [grant] }),
        "DELETE /api/v1/ai-profiles/ai_1/grants/user-1": () => {
          revoked = true;
          return new Response(null, { status: 204 });
        },
      }),
    );
    render(<SharingView csrfToken="csrf-d" />);

    const card = await openSharing("Front desk");
    fireEvent.click(await within(card).findByRole("button", { name: "Stop sharing with alice" }));
    fireEvent.click(within(card).getByRole("button", { name: "Stop sharing" }));

    expect(await screen.findByText("Front desk is no longer shared with alice.")).toBeInTheDocument();
    const del = fetchMock.mock.calls.find(([, init]) => init?.method === "DELETE");
    expect(del?.[1]).toMatchObject({ headers: expect.objectContaining({ "X-CSRF-Token": "csrf-d" }) });
  });

  it("shows the sharing error message when a grant change fails", async () => {
    routeAll(
      baseRoutes({
        "GET /api/v1/ai-profiles/ai_1/grants": () => jsonResponse(200, { grants: [] }),
        "PUT /api/v1/ai-profiles/ai_1/grants/user-1": () => jsonResponse(409, { error: { code: "conflict" } }),
      }),
    );
    render(<SharingView csrfToken="csrf" />);

    const card = await openSharing("Front desk");
    fireEvent.change(await within(card).findByRole("combobox", { name: "User to share with" }), { target: { value: "user-1" } });
    fireEvent.click(within(card).getByRole("button", { name: "Share with user" }));

    expect(await within(card).findByRole("alert")).toHaveTextContent("Sharing could not be changed. Try again.");
  });

  it("uses the Telnyx copy and never shows a key on Telnyx profiles", async () => {
    routeAll(baseRoutes({ "GET /api/v1/telephony-profiles/tp_1/grants": () => jsonResponse(200, { grants: [] }) }));
    render(<SharingView csrfToken="csrf" />);

    const card = await openSharing("Main line");
    expect(within(card).getByText("Keys are never shown here.")).toBeInTheDocument();
    expect(document.body.textContent).not.toMatch(/KEY_|api_key|webhook_public_key/);
  });

  it("explains an empty profile list and points to AI profiles", async () => {
    routeAll(
      baseRoutes({
        "GET /api/v1/ai-profiles": () => jsonResponse(200, { profiles: [] }),
        "GET /api/v1/telephony-profiles": () => jsonResponse(200, { telephony_profiles: [] }),
      }),
    );
    render(<SharingView csrfToken="csrf" />);
    expect(await screen.findByText("You have no AI profiles to share. Create one on AI profiles first.")).toBeInTheDocument();
    expect(screen.getByText("You have no Telnyx profiles to share. Create one on AI profiles first.")).toBeInTheDocument();
  });
});
