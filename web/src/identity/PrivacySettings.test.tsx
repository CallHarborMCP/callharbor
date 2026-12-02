import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { PrivacySettings } from "./PrivacySettings";
import { RECORDING_CONSENT_TEXT, RecordingConsentDialog } from "./RecordingConsentDialog";
import {
  describePreferenceError,
  getRecordingPreference,
  getRetentionPreference,
  PreferenceError,
  setRecordingPreference,
  setRetentionPreference,
  type RetentionPreference,
} from "./preferences";

function json(status: number, body: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const retention: RetentionPreference = {
  recording_retention_days: 30,
  transcript_retention_days: 60,
  effective_recording_retention_days: 30,
  effective_transcript_retention_days: 60,
  max_recording_retention_days: 90,
  max_transcript_retention_days: 120,
  audit_retention_days: 365,
};

/** Serves the settings routes by method and path. */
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

function requestBody(fetchMock: ReturnType<typeof vi.fn>, index: number): Record<string, unknown> {
  return JSON.parse(String((fetchMock.mock.calls[index] as [string, RequestInit])[1].body)) as Record<string, unknown>;
}

describe("preferences API client", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("reads recording and retention with GET and no CSRF header", async () => {
    const fetchMock = routes({
      "GET /api/preferences/recording": () => json(200, { enabled: false, acknowledged_at: null, retention_days: 30 }),
      "GET /api/preferences/retention": () => json(200, retention),
    });
    await expect(getRecordingPreference()).resolves.toMatchObject({ enabled: false });
    await expect(getRetentionPreference()).resolves.toMatchObject({ max_recording_retention_days: 90 });
    expect((fetchMock.mock.calls[0] as [string, RequestInit])[1].headers).not.toHaveProperty("X-CSRF-Token");
  });

  it("sends the opt-in with CSRF and both flags", async () => {
    const fetchMock = routes({
      "PUT /api/preferences/recording": () => json(200, { enabled: true, acknowledged_at: "t", retention_days: 30 }),
    });
    await setRecordingPreference("csrf-r", true, true);
    expect(requestBody(fetchMock, 0)).toEqual({ enabled: true, acknowledged: true });
    expect((fetchMock.mock.calls[0] as [string, RequestInit])[1].headers).toMatchObject({ "X-CSRF-Token": "csrf-r" });
  });

  it("sends retention as a complete write", async () => {
    const fetchMock = routes({ "PUT /api/preferences/retention": () => json(200, retention) });
    await setRetentionPreference("csrf-t", { recording_retention_days: 30, transcript_retention_days: 60 });
    expect(requestBody(fetchMock, 0)).toEqual({ recording_retention_days: 30, transcript_retention_days: 60 });
  });

  it("raises a PreferenceError with the server code, and a network error for a failed request", async () => {
    routes({ "PUT /api/preferences/retention": () => json(400, { error: { code: "invalid_input" } }) });
    await expect(setRetentionPreference("c", { recording_retention_days: 999, transcript_retention_days: 1 })).rejects.toMatchObject({
      code: "invalid_input",
    });

    vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new TypeError("offline")));
    await expect(getRecordingPreference()).rejects.toMatchObject({ code: "network" });
  });

  it("maps every error to English and falls back to internal", () => {
    expect(describePreferenceError(new PreferenceError("invalid_input"))).toMatch(/limit for this installation/);
    expect(describePreferenceError(new PreferenceError("mystery"))).toMatch(/Something went wrong/);
    expect(describePreferenceError(new Error("x"))).toMatch(/Something went wrong/);
  });
});

describe("RecordingConsentDialog", () => {
  afterEach(() => {
    cleanup();
  });

  it("shows the exact consent text with Cancel and Enable buttons", () => {
    render(<RecordingConsentDialog busy={false} onCancel={() => {}} onEnable={() => {}} />);
    const dialog = screen.getByRole("alertdialog");
    expect(dialog).toHaveAccessibleDescription(RECORDING_CONSENT_TEXT);
    expect(RECORDING_CONSENT_TEXT).toBe(
      "Recording calls may require notifying or obtaining consent from the other party. Configure your AI call instructions to deliver any notice or request any consent required in your situation. You are responsible for compliance.",
    );
    expect(within(dialog).getByRole("button", { name: "Cancel" })).toBeInTheDocument();
    expect(within(dialog).getByRole("button", { name: "Enable recording" })).toBeInTheDocument();
  });

  it("moves focus into the dialog and cancels on Escape", () => {
    const onCancel = vi.fn();
    render(<RecordingConsentDialog busy={false} onCancel={onCancel} onEnable={() => {}} />);
    expect(screen.getByRole("button", { name: "Cancel" })).toHaveFocus();

    fireEvent.keyDown(screen.getByRole("alertdialog"), { key: "Escape" });
    expect(onCancel).toHaveBeenCalledTimes(1);
  });

  it("keeps Tab focus inside the dialog", () => {
    render(<RecordingConsentDialog busy={false} onCancel={() => {}} onEnable={() => {}} />);
    const dialog = screen.getByRole("alertdialog");
    const cancel = screen.getByRole("button", { name: "Cancel" });
    const enable = screen.getByRole("button", { name: "Enable recording" });

    enable.focus();
    fireEvent.keyDown(dialog, { key: "Tab" });
    expect(cancel).toHaveFocus();

    cancel.focus();
    fireEvent.keyDown(dialog, { key: "Tab", shiftKey: true });
    expect(enable).toHaveFocus();
  });

  it("makes the page behind it inert while open, and restores it on close", () => {
    const page = document.createElement("main");
    page.textContent = "Settings";
    document.body.appendChild(page);
    try {
      const { unmount } = render(<RecordingConsentDialog busy={false} onCancel={() => {}} onEnable={() => {}} />);
      expect(page.inert).toBe(true);
      // The dialog sits in a portal on body, outside the page, so it is never inert itself.
      expect(screen.getByRole("alertdialog").closest(".ch-modal-backdrop")?.parentElement).toBe(document.body);
      unmount();
      expect(page.inert).toBe(false);
    } finally {
      page.remove();
    }
  });

  it("leaves an element that was already inert inert after the dialog closes", () => {
    const page = document.createElement("main");
    page.inert = true;
    document.body.appendChild(page);
    try {
      const { unmount } = render(<RecordingConsentDialog busy={false} onCancel={() => {}} onEnable={() => {}} />);
      unmount();
      // Only the elements this dialog inerted are restored; one that was already inert is not touched.
      expect(page.inert).toBe(true);
    } finally {
      page.remove();
    }
  });

  it("does not cancel on Escape while a save is running", () => {
    const onCancel = vi.fn();
    render(<RecordingConsentDialog busy={true} onCancel={onCancel} onEnable={() => {}} />);
    fireEvent.keyDown(screen.getByRole("alertdialog"), { key: "Escape" });
    expect(onCancel).not.toHaveBeenCalled();
  });

  it("only calls onEnable from the Enable button", () => {
    const onEnable = vi.fn();
    const onCancel = vi.fn();
    render(<RecordingConsentDialog busy={false} onCancel={onCancel} onEnable={onEnable} />);
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(onEnable).not.toHaveBeenCalled();
    expect(onCancel).toHaveBeenCalledTimes(1);
    fireEvent.click(screen.getByRole("button", { name: "Enable recording" }));
    expect(onEnable).toHaveBeenCalledTimes(1);
  });

  it("disables both buttons and shows progress while busy", () => {
    render(<RecordingConsentDialog busy={true} onCancel={() => {}} onEnable={() => {}} />);
    expect(screen.getByRole("button", { name: "Turning on..." })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Cancel" })).toBeDisabled();
  });
});

describe("PrivacySettings recording card", () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  function recordingRoutes(initial: boolean) {
    const enabled = initial;
    return routes({
      "GET /api/preferences/recording": () => json(200, { enabled, acknowledged_at: enabled ? "t" : null, retention_days: 30 }),
      "GET /api/preferences/retention": () => json(200, retention),
      "PUT /api/preferences/recording": () => {
        return json(200, { enabled, acknowledged_at: null, retention_days: 30 });
      },
    });
  }

  it("starts with recording off and no dialog", async () => {
    recordingRoutes(false);
    render(<PrivacySettings csrfToken="csrf" />);

    const toggle = await screen.findByRole("switch", { name: "Record my calls" });
    expect(toggle).not.toBeChecked();
    expect(screen.getByText("Recording off")).toBeInTheDocument();
    expect(screen.queryByRole("alertdialog")).toBeNull();
  });

  it("opens the consent dialog on OFF to ON and sends nothing until Enable", async () => {
    const fetchMock = recordingRoutes(false);
    render(<PrivacySettings csrfToken="csrf" />);
    fireEvent.click(await screen.findByRole("switch", { name: "Record my calls" }));

    expect(screen.getByRole("alertdialog")).toHaveAccessibleDescription(RECORDING_CONSENT_TEXT);
    const puts = fetchMock.mock.calls.filter(([, init]) => (init as RequestInit | undefined)?.method === "PUT");
    expect(puts).toHaveLength(0);
  });

  it("keeps recording off when the dialog is cancelled, and returns focus to the switch", async () => {
    const fetchMock = recordingRoutes(false);
    render(<PrivacySettings csrfToken="csrf" />);
    const toggle = await screen.findByRole("switch", { name: "Record my calls" });
    toggle.focus();
    fireEvent.click(toggle);

    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));

    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(screen.getByRole("switch", { name: "Record my calls" })).not.toBeChecked();
    expect(screen.getByRole("switch", { name: "Record my calls" })).toHaveFocus();
    const puts = fetchMock.mock.calls.filter(([, init]) => (init as RequestInit | undefined)?.method === "PUT");
    expect(puts).toHaveLength(0);
  });

  it("sends acknowledged true only when Enable is pressed, then shows ON", async () => {
    const fetchMock = recordingRoutes(false);
    render(<PrivacySettings csrfToken="csrf-on" />);
    fireEvent.click(await screen.findByRole("switch", { name: "Record my calls" }));
    fireEvent.click(screen.getByRole("button", { name: "Enable recording" }));

    await waitFor(() => expect(screen.getByText("Call recording is on.")).toBeInTheDocument());
    const put = fetchMock.mock.calls.find(([, init]) => (init as RequestInit | undefined)?.method === "PUT");
    expect(JSON.parse(String((put?.[1] as RequestInit).body))).toEqual({ enabled: true, acknowledged: true });
    expect((put?.[1] as RequestInit).headers).toMatchObject({ "X-CSRF-Token": "csrf-on" });
  });

  it("turns recording off without a dialog and without acknowledgement", async () => {
    const fetchMock = recordingRoutes(true);
    render(<PrivacySettings csrfToken="csrf" />);
    const toggle = await screen.findByRole("switch", { name: "Record my calls" });
    expect(toggle).toBeChecked();

    fireEvent.click(toggle);

    expect(screen.queryByRole("alertdialog")).toBeNull();
    await waitFor(() => expect(screen.getByText("Call recording is off.")).toBeInTheDocument());
    expect(requestBody(fetchMock, 2)).toEqual({ enabled: false, acknowledged: false });
  });

  it("shows a server error from the recording change and keeps the stored state", async () => {
    routes({
      "GET /api/preferences/recording": () => json(200, { enabled: false, acknowledged_at: null, retention_days: 30 }),
      "GET /api/preferences/retention": () => json(200, retention),
      "PUT /api/preferences/recording": () => json(400, { error: { code: "invalid_input" } }),
    });
    render(<PrivacySettings csrfToken="csrf" />);
    fireEvent.click(await screen.findByRole("switch", { name: "Record my calls" }));
    fireEvent.click(screen.getByRole("button", { name: "Enable recording" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(/limit for this installation/);
    expect(screen.getByRole("switch", { name: "Record my calls" })).not.toBeChecked();
  });

  it("offers retry when the recording setting cannot be loaded", async () => {
    let calls = 0;
    routes({
      "GET /api/preferences/recording": () => {
        calls += 1;
        return calls === 1 ? json(401, { error: { code: "unauthenticated" } }) : json(200, { enabled: false, acknowledged_at: null, retention_days: 30 });
      },
      "GET /api/preferences/retention": () => json(200, retention),
    });
    render(<PrivacySettings csrfToken="csrf" />);

    expect(await screen.findByRole("alert")).toHaveTextContent(/session ended/);
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByRole("switch", { name: "Record my calls" })).toBeInTheDocument();
  });
});

describe("PrivacySettings retention card", () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  function retentionRoutes(onPut?: () => Response) {
    return routes({
      "GET /api/preferences/recording": () => json(200, { enabled: false, acknowledged_at: null, retention_days: 30 }),
      "GET /api/preferences/retention": () => json(200, retention),
      "PUT /api/preferences/retention": onPut ?? (() => json(200, retention)),
    });
  }

  it("shows the maxima, effective values and audit retention", async () => {
    retentionRoutes();
    render(<PrivacySettings csrfToken="csrf" />);

    expect(await screen.findByLabelText("Recording retention (days)")).toHaveValue(30);
    expect(screen.getByText(/Maximum 90 days. Effective now: 30 days/)).toBeInTheDocument();
    expect(screen.getByText(/Maximum 120 days. Effective now: 60 days/)).toBeInTheDocument();
    expect(screen.getByText(/Audit records are kept for 365 days/)).toBeInTheDocument();
  });

  it("refuses a value above the admin maximum before sending", async () => {
    const fetchMock = retentionRoutes();
    render(<PrivacySettings csrfToken="csrf" />);
    fireEvent.change(await screen.findByLabelText("Recording retention (days)"), { target: { value: "91" } });
    fireEvent.click(screen.getByRole("button", { name: "Save retention" }));

    expect(screen.getByText(/from 1 to 90/)).toBeInTheDocument();
    const puts = fetchMock.mock.calls.filter(([, init]) => (init as RequestInit | undefined)?.method === "PUT");
    expect(puts).toHaveLength(0);
  });

  it("refuses an empty transcript value", async () => {
    retentionRoutes();
    render(<PrivacySettings csrfToken="csrf" />);
    fireEvent.change(await screen.findByLabelText("Transcript retention (days)"), { target: { value: "" } });
    fireEvent.click(screen.getByRole("button", { name: "Save retention" }));
    expect(screen.getByText(/from 1 to 120/)).toBeInTheDocument();
  });

  it("saves a valid retention with a complete write and reports success", async () => {
    const fetchMock = retentionRoutes();
    render(<PrivacySettings csrfToken="csrf-ret" />);
    fireEvent.change(await screen.findByLabelText("Recording retention (days)"), { target: { value: "45" } });
    fireEvent.click(screen.getByRole("button", { name: "Save retention" }));

    expect(await screen.findByText("Retention saved.")).toBeInTheDocument();
    const put = fetchMock.mock.calls.find(([, init]) => (init as RequestInit | undefined)?.method === "PUT");
    expect(JSON.parse(String((put?.[1] as RequestInit).body))).toEqual({ recording_retention_days: 45, transcript_retention_days: 60 });
  });

  it("shows the server error when a value is refused", async () => {
    retentionRoutes(() => json(400, { error: { code: "invalid_input" } }));
    render(<PrivacySettings csrfToken="csrf" />);
    fireEvent.click(await screen.findByRole("button", { name: "Save retention" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(/limit for this installation/);
  });
});
