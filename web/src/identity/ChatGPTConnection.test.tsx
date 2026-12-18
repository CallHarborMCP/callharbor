import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { ChatGPTConnection } from "./ChatGPTConnection";

function json(status: number, body: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const notConnected = { status: "not_connected", email: null, connected_at: null, access_expires_at: null, plan_usage_enabled: false };
const connected = { status: "connected", email: "owner@example.com", connected_at: "2026-12-18T09:00:00Z", access_expires_at: null, plan_usage_enabled: true };
const attempt = {
  authorization_url: "https://auth.openai.com/oauth/authorize?state=abc",
  redirect_uri: "http://127.0.0.1:1455/auth/callback",
  expires_at: "2026-12-18T10:10:00.000Z",
};

/** Routes by method and path. A handler may be a function that returns the next response. */
function routes(handlers: Record<string, () => Response>) {
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const key = `${init?.method ?? "GET"} ${String(input)}`;
    const handler = handlers[key];
    if (handler === undefined) throw new Error(`unexpected request ${key}`);
    return handler();
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

async function renderWith(state: object, extra: Record<string, () => Response> = {}) {
  const fetchMock = routes({ "GET /api/v1/chatgpt-connection": () => json(200, state), ...extra });
  render(<ChatGPTConnection csrfToken="csrf-chatgpt" />);
  await screen.findByRole("heading", { name: "ChatGPT account" });
  await waitFor(() => expect(screen.queryByText("Loading ChatGPT account...")).toBeNull());
  return fetchMock;
}

describe("ChatGPTConnection", () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("offers Continue with ChatGPT when not connected and says what it is for", async () => {
    await renderWith(notConnected);

    expect(screen.getByRole("button", { name: "Continue with ChatGPT" })).toBeInTheDocument();
    expect(screen.getByText(/Not connected/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Disconnect" })).toBeNull();
  });

  it("shows the email, a Usage link and Disconnect when connected, and no credential text", async () => {
    await renderWith(connected);

    expect(screen.getByText("owner@example.com")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Usage" })).toHaveAttribute("href", "https://chatgpt.com/settings/usage");
    expect(screen.getByRole("button", { name: "Disconnect" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Continue with ChatGPT" })).toBeNull();
    expect(document.body.textContent).not.toMatch(/token|refresh|eyJ/i);
  });

  it("states that voice support through a ChatGPT plan is not verified", async () => {
    await renderWith(notConnected);
    expect(screen.getByText(/OpenAI has not verified that voice calls work through a ChatGPT plan/)).toBeInTheDocument();
  });

  it("opens the authorization URL in a new tab with noopener,noreferrer and reveals the paste-back step", async () => {
    const open = vi.spyOn(window, "open").mockReturnValue(null);
    const fetchMock = await renderWith(notConnected, {
      "POST /api/v1/chatgpt-connection/authorize": () => json(201, attempt),
    });

    fireEvent.click(screen.getByRole("button", { name: "Continue with ChatGPT" }));

    await screen.findByRole("heading", { name: "Finish signing in" });
    expect(open).toHaveBeenCalledWith(attempt.authorization_url, "_blank", "noopener,noreferrer");
    const post = fetchMock.mock.calls.find(([, init]) => (init as RequestInit | undefined)?.method === "POST");
    expect((post?.[1] as RequestInit).headers).toMatchObject({ "X-CSRF-Token": "csrf-chatgpt" });
    expect(screen.getByText(/That page will not load\. This is expected\./)).toBeInTheDocument();
    expect(screen.getByLabelText("Callback address")).toHaveAccessibleDescription(/stops being valid/);
  });

  it("shows the attempt's expiry in the paste-back step", async () => {
    vi.spyOn(window, "open").mockReturnValue(null);
    await renderWith(notConnected, { "POST /api/v1/chatgpt-connection/authorize": () => json(201, attempt) });

    fireEvent.click(screen.getByRole("button", { name: "Continue with ChatGPT" }));

    const field = await screen.findByLabelText("Callback address");
    expect(field.getAttribute("aria-describedby")).toMatch(/-expiry/);
    expect(document.getElementById(field.getAttribute("aria-describedby") as string)).toHaveTextContent(/stops being valid at/);
  });

  it("completes sign-in: authorize, paste the callback, then shows the connected account", async () => {
    vi.spyOn(window, "open").mockReturnValue(null);
    const callbackAddress = "http://127.0.0.1:1455/auth/callback?code=c1&state=abc";
    let state: object = notConnected;
    const fetchMock = routes({
      "GET /api/v1/chatgpt-connection": () => json(200, state),
      "POST /api/v1/chatgpt-connection/authorize": () => json(201, attempt),
      "POST /api/v1/chatgpt-connection/callback": () => {
        state = connected;
        return json(200, connected);
      },
    });
    render(<ChatGPTConnection csrfToken="csrf-flow" />);
    fireEvent.click(await screen.findByRole("button", { name: "Continue with ChatGPT" }));

    fireEvent.change(await screen.findByLabelText("Callback address"), { target: { value: `  ${callbackAddress}  ` } });
    fireEvent.click(screen.getByRole("button", { name: "Finish sign-in" }));

    expect(await screen.findByRole("status")).toHaveTextContent("Connected as owner@example.com.");
    expect(screen.getByText("owner@example.com")).toBeInTheDocument();
    expect(screen.queryByLabelText("Callback address")).toBeNull();
    const callback = fetchMock.mock.calls.find(([path]) => String(path).endsWith("/callback"));
    expect(JSON.parse(String((callback?.[1] as RequestInit).body))).toEqual({ callback_url: callbackAddress });
    expect((callback?.[1] as RequestInit).headers).toMatchObject({ "X-CSRF-Token": "csrf-flow" });
  });

  it("refuses an empty callback address without sending a request", async () => {
    vi.spyOn(window, "open").mockReturnValue(null);
    const fetchMock = await renderWith(notConnected, { "POST /api/v1/chatgpt-connection/authorize": () => json(201, attempt) });
    fireEvent.click(screen.getByRole("button", { name: "Continue with ChatGPT" }));
    fireEvent.click(await screen.findByRole("button", { name: "Finish sign-in" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Paste the full address");
    expect(fetchMock.mock.calls.some(([path]) => String(path).endsWith("/callback"))).toBe(false);
  });

  it("maps a 400 callback error to the fixed restart message and ends the attempt", async () => {
    vi.spyOn(window, "open").mockReturnValue(null);
    await renderWith(notConnected, {
      "POST /api/v1/chatgpt-connection/authorize": () => json(201, attempt),
      "POST /api/v1/chatgpt-connection/callback": () => json(400, { error: { code: "invalid_input", message: "state expired" } }),
    });
    fireEvent.click(screen.getByRole("button", { name: "Continue with ChatGPT" }));
    fireEvent.change(await screen.findByLabelText("Callback address"), { target: { value: "http://127.0.0.1:1455/auth/callback?state=old" } });
    fireEvent.click(screen.getByRole("button", { name: "Finish sign-in" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("That sign-in could not be completed. Start again.");
    expect(screen.queryByText(/state expired/)).toBeNull();
    expect(screen.queryByLabelText("Callback address")).toBeNull();
    expect(screen.getByRole("button", { name: "Continue with ChatGPT" })).toBeInTheDocument();
  });

  it("explains a 409 conflict about a different ChatGPT account", async () => {
    vi.spyOn(window, "open").mockReturnValue(null);
    await renderWith(notConnected, {
      "POST /api/v1/chatgpt-connection/authorize": () => json(201, attempt),
      "POST /api/v1/chatgpt-connection/callback": () => json(409, { error: { code: "conflict" } }),
    });
    fireEvent.click(screen.getByRole("button", { name: "Continue with ChatGPT" }));
    fireEvent.change(await screen.findByLabelText("Callback address"), { target: { value: "http://127.0.0.1:1455/auth/callback?state=s" } });
    fireEvent.click(screen.getByRole("button", { name: "Finish sign-in" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(/This is a different ChatGPT account\. Disconnect first to switch accounts\./);
  });

  it("ends the attempt on a 503 and returns to Continue with ChatGPT, because the server already consumed it", async () => {
    vi.spyOn(window, "open").mockReturnValue(null);
    await renderWith(notConnected, {
      "POST /api/v1/chatgpt-connection/authorize": () => json(201, attempt),
      "POST /api/v1/chatgpt-connection/callback": () => json(503, { error: { code: "unavailable" } }),
    });
    fireEvent.click(screen.getByRole("button", { name: "Continue with ChatGPT" }));
    fireEvent.change(await screen.findByLabelText("Callback address"), { target: { value: "http://127.0.0.1:1455/auth/callback?state=s" } });
    fireEvent.click(screen.getByRole("button", { name: "Finish sign-in" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(/could not be reached right now/);
    expect(screen.queryByLabelText("Callback address")).toBeNull();
    expect(screen.getByRole("button", { name: "Continue with ChatGPT" })).toBeInTheDocument();
  });

  it("keeps the typed address and the attempt when no response arrived, so the user can retry", async () => {
    vi.spyOn(window, "open").mockReturnValue(null);
    const address = "http://127.0.0.1:1455/auth/callback?state=s";
    await renderWith(notConnected, {
      "POST /api/v1/chatgpt-connection/authorize": () => json(201, attempt),
      "POST /api/v1/chatgpt-connection/callback": () => {
        throw new TypeError("network down");
      },
    });
    fireEvent.click(screen.getByRole("button", { name: "Continue with ChatGPT" }));
    fireEvent.change(await screen.findByLabelText("Callback address"), { target: { value: address } });
    fireEvent.click(screen.getByRole("button", { name: "Finish sign-in" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(/could not be reached/);
    expect((screen.getByLabelText("Callback address") as HTMLInputElement).value).toBe(address);
  });

  it("shows the plan-usage-disabled copy with the approved wording", async () => {
    await renderWith({ ...connected, status: "plan_usage_disabled" });
    expect(screen.getByText("Your ChatGPT sign-in did not grant plan usage. Reconnect and allow CallHarbor to use your ChatGPT plan.")).toBeInTheDocument();
  });

  it("shows the rate-limit message when too many attempts are pending", async () => {
    vi.spyOn(window, "open").mockReturnValue(null);
    await renderWith(notConnected, { "POST /api/v1/chatgpt-connection/authorize": () => json(429, { error: { code: "rate_limited" } }) });

    fireEvent.click(screen.getByRole("button", { name: "Continue with ChatGPT" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(/Too many sign-in attempts/);
    expect(screen.queryByLabelText("Callback address")).toBeNull();
  });

  it("asks before disconnecting and keeps the connection when cancelled", async () => {
    const fetchMock = await renderWith(connected);

    fireEvent.click(screen.getByRole("button", { name: "Disconnect" }));
    const confirm = screen.getByRole("group", { name: "Confirm disconnecting ChatGPT" });
    fireEvent.click(within(confirm).getByRole("button", { name: "Keep connected" }));

    expect(screen.queryByRole("group", { name: "Confirm disconnecting ChatGPT" })).toBeNull();
    expect(fetchMock.mock.calls.some(([, init]) => (init as RequestInit | undefined)?.method === "DELETE")).toBe(false);
  });

  it("disconnects after confirmation and reports a confirmed revocation", async () => {
    const disconnected = { status: "disconnected", email: null, connected_at: null, access_expires_at: null, plan_usage_enabled: false };
    const fetchMock = await renderWith(connected, {
      "DELETE /api/v1/chatgpt-connection": () => json(200, { connection: disconnected, remote_revocation: "confirmed" }),
    });

    fireEvent.click(screen.getByRole("button", { name: "Disconnect" }));
    fireEvent.click(screen.getByRole("button", { name: "Disconnect ChatGPT" }));

    expect(await screen.findByRole("status")).toHaveTextContent(/Disconnected/);
    expect(screen.getByRole("button", { name: "Continue with ChatGPT" })).toBeInTheDocument();
    const del = fetchMock.mock.calls.find(([, init]) => (init as RequestInit | undefined)?.method === "DELETE");
    expect((del?.[1] as RequestInit).headers).toMatchObject({ "X-CSRF-Token": "csrf-chatgpt" });
  });

  it("tells the user to disconnect the app in ChatGPT when remote revocation is unconfirmed", async () => {
    const disconnected = { status: "disconnected", email: null, connected_at: null, access_expires_at: null, plan_usage_enabled: false };
    await renderWith(connected, {
      "DELETE /api/v1/chatgpt-connection": () => json(200, { connection: disconnected, remote_revocation: "unconfirmed" }),
    });

    fireEvent.click(screen.getByRole("button", { name: "Disconnect" }));
    fireEvent.click(screen.getByRole("button", { name: "Disconnect ChatGPT" }));

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent(/did not confirm/);
    expect(alert).toHaveTextContent(/ChatGPT Settings/);
  });

  it("offers Reconnect, and no Disconnect, when the sign-in has expired", async () => {
    await renderWith({ ...connected, status: "reauth_required" });

    expect(screen.getByRole("button", { name: "Reconnect" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Continue with ChatGPT" })).toBeNull();
    expect(screen.getByText(/sign-in has expired/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Disconnect" })).toBeInTheDocument();
  });

  it("shows a retry when the status cannot be loaded", async () => {
    let calls = 0;
    routes({
      "GET /api/v1/chatgpt-connection": () => {
        calls += 1;
        return calls === 1 ? json(503, { error: { code: "unavailable" } }) : json(200, notConnected);
      },
    });
    render(<ChatGPTConnection csrfToken="csrf" />);

    expect(await screen.findByRole("alert")).toHaveTextContent(/could not be reached right now/);
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByRole("button", { name: "Continue with ChatGPT" })).toBeInTheDocument();
  });
});
