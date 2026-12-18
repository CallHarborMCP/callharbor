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

const chatgptProfile = {
  id: "ai_chat",
  name: "Codex line",
  protocol: "live_ws",
  primary_transport: "websocket",
  endpoint_url: "wss://api.openai.com/v1/live/sessions",
  model: "gpt-live-first",
  voice: "alloy",
  instructions: "",
  has_api_key: false,
  credential_source: "chatgpt",
  model_source: "discovered",
  header_names: [],
  handshake_timeout_seconds: 10,
  is_default: false,
  connectivity_status: "unknown",
  connectivity_reason: "",
  connectivity_checked_at: null,
  created_at: "2026-12-18T09:00:00.000Z",
  updated_at: "2026-12-18T09:00:00.000Z",
  access: "owner",
};

const keyProfile = {
  ...chatgptProfile,
  id: "ai_key",
  name: "Front desk",
  protocol: "realtime_ws",
  endpoint_url: "wss://api.example.com/v1/realtime",
  model: "gpt-realtime",
  voice: "marin",
  has_api_key: true,
  credential_source: "api_key",
  model_source: "manual",
};

/** Routes by method and path; any other request fails loudly. */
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
    "GET /api/users": () => jsonResponse(200, { users: [alice] }),
    "GET /api/v1/ai-profiles": () => jsonResponse(200, { profiles: [keyProfile, chatgptProfile] }),
    "GET /api/v1/telephony-profiles": () => jsonResponse(200, { telephony_profiles: [] }),
    "GET /api/v1/admin/ai-profile-default": () => jsonResponse(200, { profile_id: null, updated_at: null }),
    "GET /api/v1/ai-profiles/ai_key/grants": () => jsonResponse(200, { grants: [] }),
    ...overrides,
  };
}

function cardFor(name: string): HTMLElement {
  const card = screen.getByText(name, { selector: "p.ch-profile-name" }).closest("li");
  expect(card).not.toBeNull();
  return card as HTMLElement;
}

describe("SharingView with a ChatGPT-account profile", () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("explains that a ChatGPT-account profile cannot be shared and offers no share control", async () => {
    routeAll(baseRoutes());
    render(<SharingView csrfToken="csrf" />);
    await screen.findByRole("heading", { level: 2, name: "Your AI profiles" });

    const card = cardFor("Codex line");
    expect(within(card).getByText("ChatGPT-account profiles cannot be shared or used as the installation default.")).toBeInTheDocument();
    expect(within(card).queryByRole("button", { name: "Share with users" })).toBeNull();
  });

  it("keeps the share control on an API key profile", async () => {
    routeAll(baseRoutes());
    render(<SharingView csrfToken="csrf" />);
    await screen.findByRole("heading", { level: 2, name: "Your AI profiles" });

    expect(within(cardFor("Front desk")).getByRole("button", { name: "Share with users" })).toBeInTheDocument();
  });

  it("disables a ChatGPT-account profile in the installation default choice, with the reason in its label", async () => {
    routeAll(baseRoutes());
    render(<SharingView csrfToken="csrf" />);

    const select = await screen.findByRole("combobox", { name: "Installation default AI profile" });
    const option = within(select).getByRole("option", { name: "Codex line (ChatGPT account)" });
    expect(option).toBeDisabled();
    expect(within(select).getByRole("option", { name: "Front desk" })).not.toBeDisabled();
  });

  it("shows the fixed explanation when the server refuses the default with 400, not the server's text", async () => {
    routeAll(
      baseRoutes({
        "GET /api/v1/admin/ai-profile-default": () => jsonResponse(200, { profile_id: null, updated_at: null }),
        "PUT /api/v1/admin/ai-profile-default": () =>
          jsonResponse(400, { error: { code: "invalid_input", message: "credential_source chatgpt cannot be default" } }),
      }),
    );
    render(<SharingView csrfToken="csrf" />);

    const select = await screen.findByRole("combobox", { name: "Installation default AI profile" });
    // The picker disables ChatGPT-account options, so this uses an API key profile. The mocked server still
    // refuses the save with 400, which must show the fixed explanation.
    fireEvent.change(select, { target: { value: "ai_key" } });
    fireEvent.click(screen.getByRole("button", { name: "Save default" }));

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("ChatGPT-account profiles cannot be shared or used as the installation default.");
    expect(alert).not.toHaveTextContent("credential_source");
  });

  it("shows the fixed explanation when a grant is refused with 400, and not the server's text", async () => {
    routeAll(
      baseRoutes({
        "GET /api/v1/ai-profiles/ai_key/grants": () => jsonResponse(200, { grants: [] }),
        "PUT /api/v1/ai-profiles/ai_key/grants/user-1": () =>
          jsonResponse(400, { error: { code: "invalid_input", message: "grants are refused for this profile" } }),
      }),
    );
    render(<SharingView csrfToken="csrf" />);

    await screen.findByText("Front desk", { selector: "p.ch-profile-name" });
    const card = cardFor("Front desk");
    fireEvent.click(await within(card).findByRole("button", { name: "Share with users" }));
    fireEvent.change(await within(card).findByRole("combobox", { name: "User to share with" }), { target: { value: "user-1" } });
    fireEvent.click(within(card).getByRole("button", { name: "Share with user" }));

    const alert = await within(card).findByRole("alert");
    expect(alert).toHaveTextContent("ChatGPT-account profiles cannot be shared or used as the installation default.");
    expect(alert).not.toHaveTextContent("grants are refused");
  });

  it("keeps the generic sharing copy for a grant failure that is not a 400", async () => {
    routeAll(
      baseRoutes({
        "GET /api/v1/ai-profiles/ai_key/grants": () => jsonResponse(200, { grants: [] }),
        "PUT /api/v1/ai-profiles/ai_key/grants/user-1": () => jsonResponse(409, { error: { code: "conflict" } }),
      }),
    );
    render(<SharingView csrfToken="csrf" />);

    await screen.findByText("Front desk", { selector: "p.ch-profile-name" });
    const card = cardFor("Front desk");
    fireEvent.click(await within(card).findByRole("button", { name: "Share with users" }));
    fireEvent.change(await within(card).findByRole("combobox", { name: "User to share with" }), { target: { value: "user-1" } });
    fireEvent.click(within(card).getByRole("button", { name: "Share with user" }));

    expect(await within(card).findByRole("alert")).toHaveTextContent("Sharing could not be changed. Try again.");
  });
});
