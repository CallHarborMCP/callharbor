import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { AIProfileForm } from "./AIProfileForm";
import type { AIProfile } from "./profiles";

function json(status: number, body: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const models = {
  models: [
    { id: "gpt-live-first", display_name: "Live First" },
    { id: "gpt-live-second", display_name: "Live Second" },
  ],
  fetched_at: "2026-12-18T10:00:00Z",
  voice_capability: "unverified",
};

const storedChatGPT: AIProfile = {
  id: "ai_chat",
  name: "Codex line",
  protocol: "live_ws",
  primary_transport: "websocket",
  endpoint_url: "wss://api.openai.com/v1/live/sessions",
  model: "gpt-live-second",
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
};

/** Routes by method and path. Model list requests are counted, so refresh can be checked. */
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

function fill(label: string, value: string) {
  fireEvent.change(screen.getByLabelText(label), { target: { value } });
}

function bodyOf(fetchMock: ReturnType<typeof vi.fn>, method: string): Record<string, unknown> {
  const call = fetchMock.mock.calls.find(([, init]) => (init as RequestInit | undefined)?.method === method);
  return JSON.parse(String((call?.[1] as RequestInit).body)) as Record<string, unknown>;
}

describe("AIProfileForm with a ChatGPT account", () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("forces GPT-Live, disables the protocol selector, and hides the API key fields when ChatGPT is chosen", async () => {
    routes({ "GET /api/v1/chatgpt-connection/models": () => json(200, models) });
    render(<AIProfileForm csrfToken="csrf" profile={null} onSaved={() => {}} onCancel={() => {}} />);

    expect(screen.getByLabelText("API key")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("radio", { name: /ChatGPT account/ }));

    const protocol = screen.getByLabelText("Protocol") as HTMLSelectElement;
    expect(protocol.value).toBe("live_ws");
    expect(protocol).toBeDisabled();
    expect(protocol).toHaveAccessibleDescription(/fixed for this credential choice/);
    expect(screen.queryByLabelText("API key")).toBeNull();
    expect(screen.getByLabelText("Endpoint URL")).toHaveValue("wss://api.openai.com/v1/live/sessions");
    await screen.findByRole("option", { name: "Live First" });
  });

  it("keeps a typed endpoint when ChatGPT is chosen, and restores the API key field when switched back", async () => {
    routes({ "GET /api/v1/chatgpt-connection/models": () => json(200, models) });
    render(<AIProfileForm csrfToken="csrf" profile={null} onSaved={() => {}} onCancel={() => {}} />);
    fill("Endpoint URL", "wss://gateway.example.com/live");

    fireEvent.click(screen.getByRole("radio", { name: /ChatGPT account/ }));
    expect(screen.getByLabelText("Endpoint URL")).toHaveValue("wss://gateway.example.com/live");

    fireEvent.click(screen.getByRole("radio", { name: /^API key/ }));
    expect(screen.getByLabelText("API key")).toBeInTheDocument();
    expect(screen.getByLabelText("Protocol")).not.toBeDisabled();
  });

  it("shows the API key fields again when a ChatGPT profile is switched back to API key on edit", async () => {
    routes({ "GET /api/v1/chatgpt-connection/models": () => json(200, models) });
    render(<AIProfileForm csrfToken="csrf" profile={storedChatGPT} onSaved={() => {}} onCancel={() => {}} />);
    expect(screen.queryByLabelText("API key")).toBeNull();

    fireEvent.click(screen.getByRole("radio", { name: /^API key/ }));

    expect(screen.getByLabelText("API key")).toBeInTheDocument();
    expect(screen.getByLabelText("Protocol")).not.toBeDisabled();
    // The stored ChatGPT profile has no stored key, so no remove control appears.
    expect(screen.queryByRole("button", { name: "Remove stored key" })).toBeNull();
  });

  it("writes a ChatGPT profile with credential_source chatgpt, live_ws, no key fields and model_source discovered", async () => {
    const fetchMock = routes({
      "GET /api/v1/chatgpt-connection/models": () => json(200, models),
      "POST /api/v1/ai-profiles": () => json(201, { ...storedChatGPT, id: "ai_new" }),
    });
    const onSaved = vi.fn();
    render(<AIProfileForm csrfToken="csrf-w" profile={null} onSaved={onSaved} onCancel={() => {}} />);

    fill("Name", "Codex line");
    fireEvent.click(screen.getByRole("radio", { name: /ChatGPT account/ }));
    fill("Voice", "alloy");
    fireEvent.change(await screen.findByLabelText("Model"), { target: { value: "gpt-live-first" } });
    fireEvent.click(screen.getByRole("button", { name: "Create profile" }));

    await waitFor(() => expect(onSaved).toHaveBeenCalled());
    const body = bodyOf(fetchMock, "POST");
    expect(body).toMatchObject({
      name: "Codex line",
      protocol: "live_ws",
      credential_source: "chatgpt",
      model: "gpt-live-first",
      model_source: "discovered",
      endpoint_url: "wss://api.openai.com/v1/live/sessions",
    });
    expect(body).not.toHaveProperty("api_key");
    expect(body).not.toHaveProperty("api_secret_id");
  });

  it("does not send an API key typed before choosing ChatGPT", async () => {
    const fetchMock = routes({
      "GET /api/v1/chatgpt-connection/models": () => json(200, models),
      "POST /api/v1/ai-profiles": () => json(201, storedChatGPT),
    });
    render(<AIProfileForm csrfToken="csrf" profile={null} onSaved={() => {}} onCancel={() => {}} />);
    fill("Name", "Codex line");
    fill("API key", "sk-typed-before-switch");
    fireEvent.click(screen.getByRole("radio", { name: /ChatGPT account/ }));
    fireEvent.change(await screen.findByLabelText("Model"), { target: { value: "gpt-live-first" } });
    fill("Voice", "alloy");
    fireEvent.click(screen.getByRole("button", { name: "Create profile" }));

    await waitFor(() => expect(fetchMock.mock.calls.some(([, init]) => (init as RequestInit | undefined)?.method === "POST")).toBe(true));
    const body = bodyOf(fetchMock, "POST");
    expect(body).not.toHaveProperty("api_key");
    expect(JSON.stringify(body)).not.toContain("sk-typed-before-switch");
  });

  it("lists discovered models in server order, with display names as labels and ids as values", async () => {
    routes({ "GET /api/v1/chatgpt-connection/models": () => json(200, models) });
    render(<AIProfileForm csrfToken="csrf" profile={null} onSaved={() => {}} onCancel={() => {}} />);
    fireEvent.click(screen.getByRole("radio", { name: /ChatGPT account/ }));

    const select = (await screen.findByLabelText("Model")) as HTMLSelectElement;
    await screen.findByRole("option", { name: "Live First" });
    const options = Array.from(select.options).map((option) => [option.textContent, option.value]);
    expect(options).toEqual([
      ["Choose a model", ""],
      ["Live First", "gpt-live-first"],
      ["Live Second", "gpt-live-second"],
      ["Enter a model ID manually", "enter manually"],
    ]);
  });

  it("marks a picked model as listed and says voice support is unverified", async () => {
    routes({ "GET /api/v1/chatgpt-connection/models": () => json(200, models) });
    render(<AIProfileForm csrfToken="csrf" profile={null} onSaved={() => {}} onCancel={() => {}} />);
    fireEvent.click(screen.getByRole("radio", { name: /ChatGPT account/ }));

    fireEvent.change(await screen.findByLabelText("Model"), { target: { value: "gpt-live-first" } });

    expect(screen.getByText(/Listed by your ChatGPT account\. Voice support is not verified until you validate the profile\./)).toBeInTheDocument();
  });

  it("switches to a typed model ID, records it as manual, and shows the unverified note", async () => {
    const fetchMock = routes({
      "GET /api/v1/chatgpt-connection/models": () => json(200, models),
      "POST /api/v1/ai-profiles": () => json(201, storedChatGPT),
    });
    render(<AIProfileForm csrfToken="csrf" profile={null} onSaved={() => {}} onCancel={() => {}} />);
    fill("Name", "Codex line");
    fireEvent.click(screen.getByRole("radio", { name: /ChatGPT account/ }));
    fill("Voice", "alloy");

    fireEvent.change(await screen.findByLabelText("Model"), { target: { value: "enter manually" } });
    fireEvent.change(screen.getByLabelText("Model ID"), { target: { value: "gpt-custom-live" } });

    expect(screen.getByText("Not in your account's list; availability is unverified.")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Create profile" }));
    await waitFor(() => expect(fetchMock.mock.calls.some(([, init]) => (init as RequestInit | undefined)?.method === "POST")).toBe(true));
    expect(bodyOf(fetchMock, "POST")).toMatchObject({ model: "gpt-custom-live", model_source: "manual" });
  });

  it("refreshes the model list on request and keeps the current choice", async () => {
    let listCalls = 0;
    routes({
      "GET /api/v1/chatgpt-connection/models": () => {
        listCalls += 1;
        return json(200, listCalls === 1 ? models : { ...models, models: [...models.models, { id: "gpt-live-new", display_name: "Live New" }] });
      },
    });
    render(<AIProfileForm csrfToken="csrf" profile={null} onSaved={() => {}} onCancel={() => {}} />);
    fireEvent.click(screen.getByRole("radio", { name: /ChatGPT account/ }));
    await screen.findByRole("option", { name: "Live First" });

    fireEvent.click(screen.getByRole("button", { name: "Refresh models" }));

    expect(await screen.findByRole("option", { name: "Live New" })).toBeInTheDocument();
    expect(listCalls).toBe(2);
    expect(await screen.findByText("3 models listed.")).toBeInTheDocument();
  });

  it("keeps a stored model that is missing from the current list, marked as not in the current list", async () => {
    routes({ "GET /api/v1/chatgpt-connection/models": () => json(200, { ...models, models: [models.models[0]] }) });
    render(<AIProfileForm csrfToken="csrf" profile={storedChatGPT} onSaved={() => {}} onCancel={() => {}} />);

    const select = (await screen.findByLabelText("Model")) as HTMLSelectElement;
    await screen.findByRole("option", { name: "gpt-live-second (not in current list)" });
    expect(select.value).toBe("gpt-live-second");
    expect(screen.getByText("Not in your account's list; availability is unverified.")).toBeInTheDocument();
  });

  it("keeps the stored credential and model source when editing a ChatGPT profile", async () => {
    const fetchMock = routes({
      "GET /api/v1/chatgpt-connection/models": () => json(200, models),
      "PUT /api/v1/ai-profiles/ai_chat": () => json(200, storedChatGPT),
    });
    render(<AIProfileForm csrfToken="csrf" profile={storedChatGPT} onSaved={() => {}} onCancel={() => {}} />);
    expect(screen.getByRole("radio", { name: /ChatGPT account/ })).toBeChecked();
    expect(screen.getByLabelText("Protocol")).toBeDisabled();

    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));

    await waitFor(() => expect(fetchMock.mock.calls.some(([, init]) => (init as RequestInit | undefined)?.method === "PUT")).toBe(true));
    expect(bodyOf(fetchMock, "PUT")).toMatchObject({ credential_source: "chatgpt", model_source: "discovered", model: "gpt-live-second" });
  });

  it("on a 409 from the models list, reads the connection status and shows the connect hint when not connected", async () => {
    const fetchMock = routes({
      "GET /api/v1/chatgpt-connection/models": () => json(409, { error: { code: "conflict", message: "provider text must not appear" } }),
      "GET /api/v1/chatgpt-connection": () => json(200, { status: "not_connected", email: null, connected_at: null, access_expires_at: null, plan_usage_enabled: false }),
    });
    render(<AIProfileForm csrfToken="csrf" profile={null} onSaved={() => {}} onCancel={() => {}} />);
    fireEvent.click(screen.getByRole("radio", { name: /ChatGPT account/ }));

    expect(await screen.findByText(/Connect your ChatGPT account to choose a model/)).toBeInTheDocument();
    expect(screen.queryByText(/provider text must not appear/)).toBeNull();
    expect(fetchMock.mock.calls.some(([input]) => String(input) === "/api/v1/chatgpt-connection")).toBe(true);
    expect(screen.getByRole("button", { name: "Go to ChatGPT account" })).toBeInTheDocument();
    // A manual model is still possible without a connection.
    fireEvent.change(screen.getByLabelText("Model"), { target: { value: "enter manually" } });
    expect(screen.getByLabelText("Model ID")).toBeInTheDocument();
  });

  it("on a 409 from the models list, shows the sign-in-again hint when the sign-in has expired", async () => {
    routes({
      "GET /api/v1/chatgpt-connection/models": () => json(409, { error: { code: "conflict" } }),
      "GET /api/v1/chatgpt-connection": () => json(200, { status: "reauth_required", email: "owner@example.com", connected_at: null, access_expires_at: null, plan_usage_enabled: true }),
    });
    render(<AIProfileForm csrfToken="csrf" profile={null} onSaved={() => {}} onCancel={() => {}} />);
    fireEvent.click(screen.getByRole("radio", { name: /ChatGPT account/ }));

    expect(await screen.findByText(/Sign in with ChatGPT again to choose a model/)).toBeInTheDocument();
    expect(screen.queryByText(/Connect your ChatGPT account to choose a model/)).toBeNull();
  });

  it("sends credential_source api_key and the typed key for an API key profile", async () => {
    const fetchMock = routes({ "POST /api/v1/ai-profiles": () => json(201, { ...storedChatGPT, credential_source: "api_key", model_source: "manual" }) });
    render(<AIProfileForm csrfToken="csrf" profile={null} onSaved={() => {}} onCancel={() => {}} />);
    fill("Name", "Front desk");
    fill("Endpoint URL", "wss://api.example.com/v1/realtime");
    fill("Model", "gpt-realtime");
    fill("Voice", "marin");
    fill("API key", "sk-api-key-profile");
    fireEvent.click(screen.getByRole("button", { name: "Create profile" }));

    await waitFor(() => expect(fetchMock.mock.calls.some(([, init]) => (init as RequestInit | undefined)?.method === "POST")).toBe(true));
    expect(bodyOf(fetchMock, "POST")).toMatchObject({ credential_source: "api_key", model_source: "manual", api_key: "sk-api-key-profile" });
  });
});
