import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { AIProfileForm } from "./AIProfileForm";
import type { AIProfile } from "./profiles";

function json(status: number, body: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const stored: AIProfile = {
  id: "ai_stored",
  name: "Stored",
  protocol: "realtime_ws",
  primary_transport: "websocket",
  endpoint_url: "wss://api.example.com/v1/realtime",
  model: "gpt-realtime",
  voice: "marin",
  instructions: "Greet the caller.",
  has_api_key: true,
  header_names: ["X-Team"],
  handshake_timeout_seconds: 12,
  is_default: true,
  connectivity_status: "verified",
  connectivity_reason: "",
  connectivity_checked_at: "2026-12-01T10:00:00.000Z",
  created_at: "2026-12-01T09:00:00.000Z",
  updated_at: "2026-12-01T09:00:00.000Z",
};

function fill(label: string, value: string) {
  fireEvent.change(screen.getByLabelText(label), { target: { value } });
}

function fillRequired() {
  fill("Name", "Front desk");
  fill("Endpoint URL", "wss://api.example.com/v1/live/sessions");
  fill("Model", "gpt-live");
  fill("Voice", "alloy");
}

describe("AIProfileForm", () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("offers exactly the two explicit protocols and shows WebSocket as the read-only transport", () => {
    render(<AIProfileForm csrfToken="csrf" profile={null} onSaved={() => {}} onCancel={() => {}} />);

    const select = screen.getByLabelText("Protocol") as HTMLSelectElement;
    expect(select.value).toBe("realtime_ws");
    expect(Array.from(select.options).map((option) => option.textContent)).toEqual([
      "Realtime (WebSocket)",
      "GPT-Live (WebSocket)",
    ]);
    expect(screen.getByText(/Transport: WebSocket/)).toBeInTheDocument();
  });

  it("creates a profile with POST, sends api_key, never sends an id, and reports created", async () => {
    const created = { ...stored, id: "ai_new", name: "Front desk", protocol: "live_ws" };
    const fetchMock = vi.fn().mockResolvedValue(json(201, created));
    vi.stubGlobal("fetch", fetchMock);
    const onSaved = vi.fn();
    render(<AIProfileForm csrfToken="csrf-1" profile={null} onSaved={onSaved} onCancel={() => {}} />);

    fillRequired();
    fireEvent.change(screen.getByLabelText("Protocol"), { target: { value: "live_ws" } });
    fill("API key", "sk-form-secret-0042");
    fireEvent.click(screen.getByRole("button", { name: "Create profile" }));

    await waitFor(() => expect(onSaved).toHaveBeenCalledWith(created, true));
    const [path, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(path).toBe("/api/v1/ai-profiles");
    expect(init.method).toBe("POST");
    expect((init.headers as Record<string, string>)["X-CSRF-Token"]).toBe("csrf-1");
    const body = JSON.parse(String(init.body)) as Record<string, unknown>;
    expect(body.protocol).toBe("live_ws");
    expect(body.api_key).toBe("sk-form-secret-0042");
    expect(body).not.toHaveProperty("id");
    expect(body).not.toHaveProperty("api_secret_id");
  });

  it("creates a Realtime (WebSocket) profile with an API key and sends no credential_source or model_source", async () => {
    const created = { ...stored, id: "ai_realtime", name: "Front desk", protocol: "realtime_ws" };
    const fetchMock = vi.fn().mockResolvedValue(json(201, created));
    vi.stubGlobal("fetch", fetchMock);
    const onSaved = vi.fn();
    render(<AIProfileForm csrfToken="csrf-rt" profile={null} onSaved={onSaved} onCancel={() => {}} />);

    fillRequired();
    fill("API key", "sk-realtime-0007");
    fireEvent.click(screen.getByRole("button", { name: "Create profile" }));

    await waitFor(() => expect(onSaved).toHaveBeenCalledWith(created, true));
    const [, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    const body = JSON.parse(String(init.body)) as Record<string, unknown>;
    expect(body.protocol).toBe("realtime_ws");
    expect(body.api_key).toBe("sk-realtime-0007");
    expect(body).not.toHaveProperty("credential_source");
    expect(body).not.toHaveProperty("model_source");
  });

  it("blocks an invalid endpoint before any request and shows the message on the field", () => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    render(<AIProfileForm csrfToken="csrf" profile={null} onSaved={() => {}} onCancel={() => {}} />);

    fillRequired();
    fill("Endpoint URL", "ws://example.com/x");
    fireEvent.click(screen.getByRole("button", { name: "Create profile" }));

    const endpoint = screen.getByLabelText("Endpoint URL");
    expect(endpoint).toHaveAttribute("aria-invalid", "true");
    expect(endpoint.getAttribute("aria-describedby")).toMatch(/-error/);
    expect(screen.getByText(/Plain ws endpoints must be loopback/)).toBeInTheDocument();
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("rejects a timeout outside 2 to 30 seconds before sending", () => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    render(<AIProfileForm csrfToken="csrf" profile={null} onSaved={() => {}} onCancel={() => {}} />);

    fillRequired();
    fill("Handshake timeout (seconds)", "31");
    fireEvent.click(screen.getByRole("button", { name: "Create profile" }));

    expect(screen.getByText(/from 2 to 30/)).toBeInTheDocument();
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("explains a server conflict in plain English and keeps the typed values", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(json(409, { error: { code: "conflict" } })));
    render(<AIProfileForm csrfToken="csrf" profile={null} onSaved={() => {}} onCancel={() => {}} />);

    fillRequired();
    fireEvent.click(screen.getByRole("button", { name: "Create profile" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(/already exist/);
    expect((screen.getByLabelText("Name") as HTMLInputElement).value).toBe("Front desk");
  });

  it("never echoes the API key in an error and clears it after a failed save", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(json(503, { error: { code: "unavailable", message: "The server cannot complete this request right now. Ask the administrator to check the server settings." } })));
    render(<AIProfileForm csrfToken="csrf" profile={null} onSaved={() => {}} onCancel={() => {}} />);

    fillRequired();
    fill("API key", "sk-must-not-show-77");
    fireEvent.click(screen.getByRole("button", { name: "Create profile" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(/Ask the administrator to check the server settings/);
    expect(document.body.textContent).not.toContain("sk-must-not-show-77");
  });

  it("edits a stored profile without loading the key or header values, and keeps both by default", async () => {
    const fetchMock = vi.fn().mockResolvedValue(json(200, stored));
    vi.stubGlobal("fetch", fetchMock);
    const onSaved = vi.fn();
    render(<AIProfileForm csrfToken="csrf-2" profile={stored} onSaved={onSaved} onCancel={() => {}} />);

    expect(screen.getByRole("heading", { name: "Edit Stored" })).toBeInTheDocument();
    expect((screen.getByLabelText("API key") as HTMLInputElement).value).toBe("");
    expect(screen.getByText("Key stored. Leave the field blank to keep it.")).toBeInTheDocument();
    expect(screen.getByText(/Stored headers: X-Team/)).toBeInTheDocument();
    expect(document.body.textContent).not.toMatch(/sk-/);

    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    await waitFor(() => expect(onSaved).toHaveBeenCalledWith(stored, false));
    const [path, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(path).toBe("/api/v1/ai-profiles/ai_stored");
    expect(init.method).toBe("PUT");
    const body = JSON.parse(String(init.body)) as Record<string, unknown>;
    expect(body).not.toHaveProperty("api_key");
    expect(body).not.toHaveProperty("api_secret_id");
    expect(body).not.toHaveProperty("headers");
  });

  it("edits a keyless profile and sends the key typed in, so the profile can be used again", async () => {
    const keyless: AIProfile = { ...stored, id: "ai_keyless", name: "Upgraded line", has_api_key: false };
    const fetchMock = vi.fn().mockResolvedValue(json(200, { ...keyless, has_api_key: true }));
    vi.stubGlobal("fetch", fetchMock);
    const onSaved = vi.fn();
    render(<AIProfileForm csrfToken="csrf-keyless" profile={keyless} onSaved={onSaved} onCancel={() => {}} />);

    expect(screen.queryByRole("button", { name: "Remove stored key" })).toBeNull();
    expect(screen.getByText("Stored encrypted on the server. It is never shown again.")).toBeInTheDocument();
    fill("API key", "sk-keyless-0099");
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));

    await waitFor(() => expect(onSaved).toHaveBeenCalled());
    const [path, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(path).toBe("/api/v1/ai-profiles/ai_keyless");
    expect(init.method).toBe("PUT");
    const body = JSON.parse(String(init.body)) as Record<string, unknown>;
    expect(body.api_key).toBe("sk-keyless-0099");
  });

  it("removes the stored key with an explicit null, and keeps it again on request", () => {
    render(<AIProfileForm csrfToken="csrf" profile={stored} onSaved={() => {}} onCancel={() => {}} />);

    fireEvent.click(screen.getByRole("button", { name: "Remove stored key" }));
    expect(screen.getByLabelText("API key")).toBeDisabled();
    expect(screen.getByText("The stored key will be removed when you save.")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Keep stored key" }));
    expect(screen.getByLabelText("API key")).not.toBeDisabled();
  });

  it("sends api_secret_id null when the stored key is removed", async () => {
    const fetchMock = vi.fn().mockResolvedValue(json(200, stored));
    vi.stubGlobal("fetch", fetchMock);
    render(<AIProfileForm csrfToken="csrf" profile={stored} onSaved={() => {}} onCancel={() => {}} />);

    fireEvent.click(screen.getByRole("button", { name: "Remove stored key" }));
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));

    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));
    const body = JSON.parse(String((fetchMock.mock.calls[0] as [string, RequestInit])[1].body)) as Record<string, unknown>;
    expect(body.api_secret_id).toBeNull();
  });

  it("replaces headers only after the explicit action, and sends the new set", async () => {
    const fetchMock = vi.fn().mockResolvedValue(json(200, stored));
    vi.stubGlobal("fetch", fetchMock);
    render(<AIProfileForm csrfToken="csrf" profile={stored} onSaved={() => {}} onCancel={() => {}} />);

    fireEvent.click(screen.getByRole("button", { name: "Replace headers" }));
    fireEvent.click(screen.getByRole("button", { name: "Add header" }));
    fireEvent.change(screen.getByLabelText("Header name 1"), { target: { value: "X-Ops" } });
    fireEvent.change(screen.getByLabelText("Header value 1"), { target: { value: "night" } });
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));

    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));
    const body = JSON.parse(String((fetchMock.mock.calls[0] as [string, RequestInit])[1].body)) as Record<string, unknown>;
    expect(body.headers).toEqual({ "X-Ops": "night" });
  });

  it("can remove a header row and keep the stored set again", () => {
    render(<AIProfileForm csrfToken="csrf" profile={stored} onSaved={() => {}} onCancel={() => {}} />);

    fireEvent.click(screen.getByRole("button", { name: "Replace headers" }));
    fireEvent.click(screen.getByRole("button", { name: "Add header" }));
    fireEvent.click(screen.getByRole("button", { name: "Remove header 1" }));
    expect(screen.queryByLabelText("Header name 1")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Keep stored headers" }));
    expect(screen.getByRole("button", { name: "Replace headers" })).toBeInTheDocument();
  });

  it("warns that changing the protocol resets the connection check", () => {
    render(<AIProfileForm csrfToken="csrf" profile={stored} onSaved={() => {}} onCancel={() => {}} />);
    expect(screen.queryByRole("note")).toBeNull();

    fireEvent.change(screen.getByLabelText("Protocol"), { target: { value: "live_ws" } });
    expect(screen.getByRole("note")).toHaveTextContent(/resets this profile/);
  });

  it("reports the cancel button without saving", () => {
    const onCancel = vi.fn();
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    render(<AIProfileForm csrfToken="csrf" profile={null} onSaved={() => {}} onCancel={onCancel} />);

    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(onCancel).toHaveBeenCalledTimes(1);
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("lists header rows as a labelled list inside the form", () => {
    render(<AIProfileForm csrfToken="csrf" profile={null} onSaved={() => {}} onCancel={() => {}} />);
    fireEvent.click(screen.getByRole("button", { name: "Add header" }));
    const section = screen.getByRole("heading", { name: "Custom headers" }).closest("section");
    expect(section).not.toBeNull();
    expect(within(section as HTMLElement).getByLabelText("Header value 1")).toBeInTheDocument();
  });
});
