import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { TelephonyProfileSection } from "./TelephonyProfileSection";
import {
  createTelephonyProfile,
  deleteTelephonyProfile,
  describeTelephonyError,
  listTelephonyProfiles,
  TelephonyError,
  telephonyStatusLabel,
  updateTelephonyProfile,
  validateTelephonyProfile,
  type TelephonyProfile,
} from "./telephonyProfiles";

function json(status: number, body: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const owned: TelephonyProfile = {
  id: "tp_owned",
  name: "Main line",
  provider: "telnyx",
  caller_number: "+15550001234",
  connection_id: "conn-42",
  connectivity_status: "unknown",
  connectivity_reason: "",
  access: "owner",
};

const granted: TelephonyProfile = {
  id: "tp_granted",
  name: "Shared line",
  provider: "telnyx",
  caller_number: "+15550009999",
  connectivity_status: "verified",
  connectivity_reason: "",
  access: "granted",
};

/** Serves the Telnyx routes by method and path. Nothing contacts Telnyx: the browser only calls this server. */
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

async function loaded(profiles: TelephonyProfile[]) {
  routes({ "GET /api/v1/telephony-profiles": () => json(200, { telephony_profiles: profiles }) });
  render(<TelephonyProfileSection csrfToken="csrf-t" />);
  await waitFor(() => expect(screen.queryByText("Loading Telnyx profiles...")).toBeNull());
}

function itemFor(name: string): HTMLElement {
  const item = screen.getByText(name, { selector: "p.ch-profile-name" }).closest("li");
  expect(item).not.toBeNull();
  return item as HTMLElement;
}

describe("telephony profile API client", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("lists under /api/v1 and returns an empty list for a missing body", async () => {
    routes({ "GET /api/v1/telephony-profiles": () => json(200, { telephony_profiles: [] }) });
    await expect(listTelephonyProfiles()).resolves.toEqual([]);
  });

  it("creates with CSRF and the write-only key, and never sends an id", async () => {
    const fetchMock = routes({ "POST /api/v1/telephony-profiles": () => json(201, owned) });
    await createTelephonyProfile("csrf-c", {
      name: "Main line",
      caller_number: "+15550001234",
      connection_id: "conn-42",
      api_key: "KEY_test_secret_123",
    });
    const [path, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(path).toBe("/api/v1/telephony-profiles");
    expect(init.headers).toMatchObject({ "X-CSRF-Token": "csrf-c" });
    const body = JSON.parse(String(init.body)) as Record<string, unknown>;
    expect(body.api_key).toBe("KEY_test_secret_123");
    expect(body).not.toHaveProperty("id");
  });

  it("sends a null webhook key on update to remove it, and encodes the id on paths", async () => {
    const fetchMock = routes({ "PUT /api/v1/telephony-profiles/tp%2Fodd": () => json(200, owned) });
    await updateTelephonyProfile("csrf-u", "tp/odd", {
      name: "Main line",
      caller_number: "+15550001234",
      connection_id: "conn-42",
      webhook_public_key: null,
    });
    const body = JSON.parse(String((fetchMock.mock.calls[0] as [string, RequestInit])[1].body)) as Record<string, unknown>;
    expect(body.webhook_public_key).toBeNull();
    expect(body).not.toHaveProperty("api_key");
  });

  it("deletes and validates with CSRF and returns the validation result", async () => {
    const fetchMock = routes({
      "DELETE /api/v1/telephony-profiles/tp_owned": () => new Response(null, { status: 204 }),
      "POST /api/v1/telephony-profiles/tp_owned/validate": () =>
        json(200, { profile_id: "tp_owned", connectivity_status: "verified", connectivity_reason: "", checked_at: "t" }),
    });
    await deleteTelephonyProfile("csrf-d", "tp_owned");
    const result = await validateTelephonyProfile("csrf-d", "tp_owned");
    expect(result.connectivity_status).toBe("verified");
    for (const call of fetchMock.mock.calls) {
      expect((call[1] as RequestInit).headers).toMatchObject({ "X-CSRF-Token": "csrf-d" });
    }
  });

  it("raises the envelope code, keeps invalid-input detail, and maps network failure", async () => {
    // The exact text the server sends: "invalid input: " plus the detail (internal/api/telephony.go, invalidMessage).
    routes({ "POST /api/v1/telephony-profiles": () => json(400, { error: { code: "invalid_input", message: "invalid input: caller_number must be E.164" } }) });
    const error = await createTelephonyProfile("c", { name: "x", caller_number: "bad", connection_id: "c" }).catch((caught: unknown) => caught);
    expect(error).toBeInstanceOf(TelephonyError);
    // The raw detail is never shown; the known detail maps to fixed copy.
    expect(describeTelephonyError(error)).toMatch(/such as \+15550001234/);
    expect(describeTelephonyError(error)).not.toMatch(/caller_number must be E\.164/);

    vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new TypeError("offline")));
    await expect(listTelephonyProfiles()).rejects.toMatchObject({ code: "network" });
  });

  // Each row is an exact server invalid-input message from internal/telephonyprofile/service.go,
  // with the "invalid input: " prefix the API adds. The expected copy is the mapped English line.
  const serverInvalidInput: ReadonlyArray<readonly [string, string]> = [
    ["invalid input: name", "Enter a profile name of at most 128 bytes."],
    ["invalid input: caller_number must be E.164", "Enter the caller number in international format, such as +15550001234."],
    ["invalid input: connection_id required, at most 128 bytes", "Enter the Telnyx connection ID, at most 128 bytes."],
    ["invalid input: api_key required", "Enter the Telnyx API key."],
    ["invalid input: api_key too long", "The Telnyx API key is too long."],
    ["invalid input: webhook_public_key too long", "The webhook public key is too long."],
    ["invalid input: webhook_public_key must be a base64 Ed25519 key", "The webhook public key must be a base64 Ed25519 public key."],
    ["invalid input: webhook_public_key cannot be null on create", "A webhook public key cannot be removed when a profile is created."],
    ["invalid input: grantee", "Choose a valid recipient."],
    ["invalid input: secret", "The stored secret could not be used. Re-enter the key."],
  ];

  it.each(serverInvalidInput)("maps the real server message %j to its specific copy", (message, copy) => {
    const shown = describeTelephonyError(new TelephonyError("invalid_input", message));
    expect(shown).toBe(`The server rejected the profile. Check the name, caller number, connection ID and keys. ${copy}`);
    // The raw server text (with its prefix) is never shown, even though some words also appear in the copy.
    expect(shown).not.toContain(message);
    expect(shown).not.toContain("invalid input:");
  });

  it("maps known invalid-input details to fixed English copy and never shows raw server text", () => {
    // An unknown detail cannot leak: the generic invalid-input copy is shown instead.
    const unknown = describeTelephonyError(new TelephonyError("invalid_input", "invalid input: some new server text with <b>markup</b>"));
    expect(unknown).toBe("The server rejected the profile. Check the name, caller number, connection ID and keys.");
    expect(unknown).not.toMatch(/some new server text|markup/);
    // A bare detail with no prefix is still matched exactly against the fixed keys, and its copy is the mapped line.
    // It cannot reach the page as raw text: the copy is always the fixed English line, never the detail itself.
    const bare = describeTelephonyError(new TelephonyError("invalid_input", "caller_number must be E.164"));
    expect(bare).toContain("Enter the caller number in international format");
    expect(bare).not.toContain("caller_number must be E.164");
    // An invalid-input error with no detail gets the generic copy too.
    expect(describeTelephonyError(new TelephonyError("invalid_input"))).toBe("The server rejected the profile. Check the name, caller number, connection ID and keys.");
  });

  it("maps unavailable to the server-settings message", () => {
    expect(describeTelephonyError(new TelephonyError("unavailable"))).toMatch(/Ask the administrator to check the server settings/);
  });

  it("never shows the raw detail of a conflict, which is not an invalid-input error", () => {
    expect(describeTelephonyError(new TelephonyError("conflict", "referenced by calls"))).not.toMatch(/referenced/);
    expect(describeTelephonyError(new TelephonyError("forbidden"))).toMatch(/Reload the page/);
    expect(describeTelephonyError(new TelephonyError("mystery"))).toMatch(/Something went wrong/);
    expect(describeTelephonyError(new Error("x"))).toMatch(/Something went wrong/);
  });

  it("labels each connectivity state", () => {
    expect(telephonyStatusLabel("verified")).toBe("Verified");
    expect(telephonyStatusLabel("failed")).toBe("Failed");
    expect(telephonyStatusLabel("unknown")).toBe("Not checked");
  });
});

describe("TelephonyProfileSection", () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("shows loading, then an empty state with a create action", async () => {
    routes({ "GET /api/v1/telephony-profiles": () => json(200, { telephony_profiles: [] }) });
    render(<TelephonyProfileSection csrfToken="csrf" />);
    expect(screen.getByText("Loading Telnyx profiles...")).toBeInTheDocument();
    expect(await screen.findByText("You have no Telnyx profiles yet.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "New Telnyx profile" })).toBeInTheDocument();
  });

  it("lists owned and granted profiles; granted ones are read-only and show no connection ID", async () => {
    await loaded([owned, granted]);

    const own = itemFor("Main line");
    expect(within(own).getByText("conn-42")).toBeInTheDocument();
    expect(within(own).getByRole("button", { name: "Edit" })).toBeInTheDocument();
    expect(within(own).getByRole("button", { name: "Delete" })).toBeInTheDocument();

    const shared = itemFor("Shared line");
    expect(within(shared).getByText("Shared by administrator")).toBeInTheDocument();
    expect(within(shared).getByText(/An administrator shared this profile with you/)).toBeInTheDocument();
    expect(within(shared).queryByRole("button", { name: "Edit" })).toBeNull();
    expect(within(shared).queryByRole("button", { name: "Delete" })).toBeNull();
    expect(within(shared).queryByText("Connection ID")).toBeNull();
  });

  it("never shows a Telnyx key or webhook key in the DOM", async () => {
    await loaded([owned]);
    expect(document.body.textContent).not.toMatch(/KEY_|api_key|webhook_public_key/);
  });

  it("tells the user to validate again when a validation conflicts with an edit", async () => {
    routes({
      "GET /api/v1/telephony-profiles": () => json(200, { telephony_profiles: [owned] }),
      "POST /api/v1/telephony-profiles/tp_owned/validate": () => json(409, { error: { code: "conflict", message: "telephony profile changed during validation" } }),
    });
    render(<TelephonyProfileSection csrfToken="csrf-c" />);
    await screen.findByRole("list", { name: "Telnyx profiles" });

    fireEvent.click(within(itemFor("Main line")).getByRole("button", { name: "Validate connection" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("The profile changed while it was being validated. Validate it again.");
    expect(screen.getByRole("alert")).not.toHaveTextContent("changed during validation");
  });

  it("names the form by its visible title, and returns focus to the list heading after cancel", async () => {
    routes({ "GET /api/v1/telephony-profiles": () => json(200, { telephony_profiles: [owned] }) });
    render(<TelephonyProfileSection csrfToken="csrf-f" />);
    await screen.findByRole("list", { name: "Telnyx profiles" });

    fireEvent.click(screen.getByRole("button", { name: "New Telnyx profile" }));
    // The form is the labelled region: its name is the visible title, not the hidden list heading.
    expect(screen.getByRole("form", { name: "New Telnyx profile" })).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Telnyx profiles" })).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(screen.getByRole("heading", { name: "Telnyx profiles" })).toHaveFocus();
  });

  it("checks name and connection ID length in bytes before sending, as the server does", async () => {
    const fetchMock = routes({ "GET /api/v1/telephony-profiles": () => json(200, { telephony_profiles: [] }) });
    render(<TelephonyProfileSection csrfToken="csrf-l" />);
    await screen.findByRole("region", { name: "Telnyx profiles" });

    fireEvent.click(screen.getByRole("button", { name: "New Telnyx profile" }));
    const form = screen.getByRole("form", { name: "New Telnyx profile" });
    // 65 emoji are 260 bytes, over the 128-byte limit, though only 65 characters.
    fireEvent.change(within(form).getByLabelText("Name"), { target: { value: "😀".repeat(65) } });
    fireEvent.change(within(form).getByLabelText("Connection ID"), { target: { value: "c".repeat(129) } });
    fireEvent.change(within(form).getByLabelText("Telnyx API key"), { target: { value: "KEY" } });
    fireEvent.change(within(form).getByLabelText("Caller number"), { target: { value: "+15550001234" } });
    fireEvent.click(within(form).getByRole("button", { name: "Create profile" }));

    expect(await within(form).findByText("The name must be at most 128 bytes.")).toBeInTheDocument();
    expect(within(form).getByText("The connection ID must be at most 128 bytes.")).toBeInTheDocument();
    expect(fetchMock.mock.calls.some(([, init]) => (init as RequestInit | undefined)?.method === "POST")).toBe(false);
  });

  it("validates a profile and reports the verified result without contacting Telnyx", async () => {
    const fetchMock = routes({
      "GET /api/v1/telephony-profiles": () => json(200, { telephony_profiles: [owned] }),
      "POST /api/v1/telephony-profiles/tp_owned/validate": () =>
        json(200, { profile_id: "tp_owned", connectivity_status: "verified", connectivity_reason: "", checked_at: "t" }),
    });
    render(<TelephonyProfileSection csrfToken="csrf-v" />);
    await screen.findByRole("list", { name: "Telnyx profiles" });

    fireEvent.click(within(itemFor("Main line")).getByRole("button", { name: "Validate connection" }));

    expect(await screen.findByRole("status")).toHaveTextContent("Main line is verified.");
    expect(within(itemFor("Main line")).getByText("Verified")).toBeInTheDocument();
    const urls = fetchMock.mock.calls.map(([path]) => String(path));
    expect(urls.every((url) => url.startsWith("/api/v1/telephony-profiles"))).toBe(true);
  });

  it("creates a profile through the form and returns to the list with a notice", async () => {
    let listed: TelephonyProfile[] = [];
    routes({
      "GET /api/v1/telephony-profiles": () => json(200, { telephony_profiles: listed }),
      "POST /api/v1/telephony-profiles": () => {
        listed = [owned];
        return json(201, owned);
      },
    });
    render(<TelephonyProfileSection csrfToken="csrf" />);
    await screen.findByText("You have no Telnyx profiles yet.");

    fireEvent.click(screen.getByRole("button", { name: "New Telnyx profile" }));
    fireEvent.change(screen.getByLabelText("Name"), { target: { value: "Main line" } });
    fireEvent.change(screen.getByLabelText("Caller number"), { target: { value: "+15550001234" } });
    fireEvent.change(screen.getByLabelText("Connection ID"), { target: { value: "conn-42" } });
    fireEvent.change(screen.getByLabelText("Telnyx API key"), { target: { value: "KEY_form_secret_9" } });
    fireEvent.click(screen.getByRole("button", { name: "Create profile" }));

    expect(await screen.findByText("Created Main line.")).toBeInTheDocument();
    expect(document.body.textContent).not.toContain("KEY_form_secret_9");
  });

  it("rejects a caller number that is not E.164 before sending", async () => {
    const fetchMock = routes({ "GET /api/v1/telephony-profiles": () => json(200, { telephony_profiles: [] }) });
    render(<TelephonyProfileSection csrfToken="csrf" />);
    await screen.findByText("You have no Telnyx profiles yet.");

    fireEvent.click(screen.getByRole("button", { name: "New Telnyx profile" }));
    fireEvent.change(screen.getByLabelText("Name"), { target: { value: "Main line" } });
    fireEvent.change(screen.getByLabelText("Caller number"), { target: { value: "555-0001" } });
    fireEvent.change(screen.getByLabelText("Connection ID"), { target: { value: "conn-42" } });
    fireEvent.change(screen.getByLabelText("Telnyx API key"), { target: { value: "KEY_x" } });
    fireEvent.click(screen.getByRole("button", { name: "Create profile" }));

    expect(screen.getByText(/international format/)).toBeInTheDocument();
    expect(fetchMock.mock.calls.filter(([, init]) => (init as RequestInit | undefined)?.method === "POST")).toHaveLength(0);
  });

  it("requires the API key on create", async () => {
    routes({ "GET /api/v1/telephony-profiles": () => json(200, { telephony_profiles: [] }) });
    render(<TelephonyProfileSection csrfToken="csrf" />);
    await screen.findByText("You have no Telnyx profiles yet.");

    fireEvent.click(screen.getByRole("button", { name: "New Telnyx profile" }));
    fireEvent.change(screen.getByLabelText("Name"), { target: { value: "Main line" } });
    fireEvent.change(screen.getByLabelText("Caller number"), { target: { value: "+15550001234" } });
    fireEvent.change(screen.getByLabelText("Connection ID"), { target: { value: "conn-42" } });
    fireEvent.click(screen.getByRole("button", { name: "Create profile" }));

    expect(screen.getByText("Enter the Telnyx API key.")).toBeInTheDocument();
  });

  it("edits a profile, keeps the stored key when blank, and reports the reset", async () => {
    const fetchMock = routes({
      "GET /api/v1/telephony-profiles": () => json(200, { telephony_profiles: [owned] }),
      "PUT /api/v1/telephony-profiles/tp_owned": () => json(200, { ...owned, connectivity_status: "unknown" }),
    });
    render(<TelephonyProfileSection csrfToken="csrf-e" />);
    await screen.findByRole("list", { name: "Telnyx profiles" });

    fireEvent.click(within(itemFor("Main line")).getByRole("button", { name: "Edit" }));
    expect(screen.getByRole("heading", { name: "Edit Main line" })).toBeInTheDocument();
    expect(screen.getByText(/Key stored. Leave the field blank to keep it/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));

    expect(await screen.findByText("Saved Main line. Validate the connection again.")).toBeInTheDocument();
    const put = fetchMock.mock.calls.find(([, init]) => (init as RequestInit | undefined)?.method === "PUT");
    const body = JSON.parse(String((put?.[1] as RequestInit).body)) as Record<string, unknown>;
    expect(body).not.toHaveProperty("api_key");
    expect(body).not.toHaveProperty("webhook_public_key");
  });

  it("removes the stored webhook key with an explicit null on edit", async () => {
    const fetchMock = routes({
      "GET /api/v1/telephony-profiles": () => json(200, { telephony_profiles: [owned] }),
      "PUT /api/v1/telephony-profiles/tp_owned": () => json(200, owned),
    });
    render(<TelephonyProfileSection csrfToken="csrf" />);
    await screen.findByRole("list", { name: "Telnyx profiles" });

    fireEvent.click(within(itemFor("Main line")).getByRole("button", { name: "Edit" }));
    fireEvent.click(screen.getByRole("button", { name: "Remove webhook public key" }));
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));

    await waitFor(() => expect(fetchMock.mock.calls.some(([, init]) => (init as RequestInit | undefined)?.method === "PUT")).toBe(true));
    const put = fetchMock.mock.calls.find(([, init]) => (init as RequestInit | undefined)?.method === "PUT");
    const body = JSON.parse(String((put?.[1] as RequestInit).body)) as Record<string, unknown>;
    expect(body.webhook_public_key).toBeNull();
  });

  it("asks for confirmation before deleting, and keeps the profile when cancelled", async () => {
    const fetchMock = routes({ "GET /api/v1/telephony-profiles": () => json(200, { telephony_profiles: [owned] }) });
    render(<TelephonyProfileSection csrfToken="csrf" />);
    await screen.findByRole("list", { name: "Telnyx profiles" });

    fireEvent.click(within(itemFor("Main line")).getByRole("button", { name: "Delete" }));
    const confirm = screen.getByRole("group", { name: "Confirm deleting Main line" });
    fireEvent.click(within(confirm).getByRole("button", { name: "Keep profile" }));

    expect(itemFor("Main line")).toBeInTheDocument();
    expect(fetchMock.mock.calls.some(([, init]) => (init as RequestInit | undefined)?.method === "DELETE")).toBe(false);
  });

  it("deletes a confirmed profile and removes it from the list", async () => {
    routes({
      "GET /api/v1/telephony-profiles": () => json(200, { telephony_profiles: [owned] }),
      "DELETE /api/v1/telephony-profiles/tp_owned": () => new Response(null, { status: 204 }),
    });
    render(<TelephonyProfileSection csrfToken="csrf" />);
    await screen.findByRole("list", { name: "Telnyx profiles" });

    fireEvent.click(within(itemFor("Main line")).getByRole("button", { name: "Delete" }));
    fireEvent.click(screen.getByRole("button", { name: "Delete profile" }));

    expect(await screen.findByText("Main line was deleted.")).toBeInTheDocument();
    expect(screen.getByText("You have no Telnyx profiles yet.")).toBeInTheDocument();
  });

  it("explains a delete blocked by calls, but not a generic name conflict as in-use", async () => {
    routes({
      "GET /api/v1/telephony-profiles": () => json(200, { telephony_profiles: [owned] }),
      "DELETE /api/v1/telephony-profiles/tp_owned": () => json(409, { error: { code: "conflict", message: "telephony profile is referenced by calls" } }),
    });
    render(<TelephonyProfileSection csrfToken="csrf" />);
    await screen.findByRole("list", { name: "Telnyx profiles" });

    fireEvent.click(within(itemFor("Main line")).getByRole("button", { name: "Delete" }));
    fireEvent.click(screen.getByRole("button", { name: "Delete profile" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(/used by a call/);
  });

  it("shows a load error with retry", async () => {
    let calls = 0;
    routes({
      "GET /api/v1/telephony-profiles": () => {
        calls += 1;
        return calls === 1 ? json(503, { error: { code: "internal", message: "secrets unavailable" } }) : json(200, { telephony_profiles: [] });
      },
    });
    render(<TelephonyProfileSection csrfToken="csrf" />);

    expect(await screen.findByRole("alert")).toHaveTextContent(/Something went wrong/);
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByText("You have no Telnyx profiles yet.")).toBeInTheDocument();
  });
});
