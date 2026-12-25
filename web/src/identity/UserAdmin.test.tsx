import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { UserAdmin } from "./UserAdmin";

function jsonResponse(status: number, body: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const alice = { id: "user-1", username: "alice", role: "user", active: true, created_at: "x", updated_at: "x" };
const bob = { id: "user-2", username: "bob", role: "admin", active: false, created_at: "x", updated_at: "x" };

describe("UserAdmin", () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("shows a load error when the user list cannot be fetched", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(403, { error: { code: "forbidden" } })));

    render(<UserAdmin csrfToken="tok" currentUserId="admin-1" />);

    expect(await screen.findByRole("alert")).toHaveTextContent("You are not allowed to make that change.");
  });

  it("shows a network message when the server is unreachable", async () => {
    vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new TypeError("offline")));

    render(<UserAdmin csrfToken="tok" currentUserId="admin-1" />);

    expect(await screen.findByRole("alert")).toHaveTextContent("The server could not be reached");
  });

  it("reports a rejected mutation with its specific message and keeps the list", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(jsonResponse(200, { users: [alice] }))
      .mockResolvedValueOnce(jsonResponse(409, { error: { code: "last_admin" } }))
      .mockResolvedValueOnce(jsonResponse(200, { users: [alice] }));
    vi.stubGlobal("fetch", fetchMock);
    render(<UserAdmin csrfToken="tok" currentUserId="admin-1" />);

    fireEvent.click(await screen.findByRole("button", { name: "Deactivate alice" }));

    expect(await screen.findByText("At least one active administrator must remain.")).toBeInTheDocument();
    expect(screen.getByText("alice")).toBeInTheDocument();
  });

  it("shows a not-found message and refreshes after a mutation fails on a missing user", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(jsonResponse(200, { users: [alice] }))
      .mockResolvedValueOnce(jsonResponse(404, { error: { code: "not_found" } }));
    vi.stubGlobal("fetch", fetchMock);
    render(<UserAdmin csrfToken="tok" currentUserId="admin-1" />);

    fireEvent.click(await screen.findByRole("button", { name: "Make admin: alice" }));

    expect(await screen.findByText("That user no longer exists. Refresh the list.")).toBeInTheDocument();
  });

  it("shows the generic message for an unrecognised failure", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(jsonResponse(200, { users: [alice] }))
      .mockResolvedValueOnce(jsonResponse(500, { error: { code: "weird" } }));
    vi.stubGlobal("fetch", fetchMock);
    render(<UserAdmin csrfToken="tok" currentUserId="admin-1" />);

    fireEvent.click(await screen.findByRole("button", { name: "Deactivate alice" }));

    expect(await screen.findByText("Something went wrong. Try again.")).toBeInTheDocument();
  });

  it("changes a role and activates a deactivated user with status notices", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(jsonResponse(200, { users: [alice, bob] }))
      .mockResolvedValueOnce(new Response(null, { status: 204 }))
      .mockResolvedValueOnce(jsonResponse(200, { users: [{ ...alice, role: "admin" }, bob] }))
      .mockResolvedValueOnce(new Response(null, { status: 204 }))
      .mockResolvedValueOnce(jsonResponse(200, { users: [{ ...alice, role: "admin" }, { ...bob, active: true }] }));
    vi.stubGlobal("fetch", fetchMock);
    render(<UserAdmin csrfToken="tok" currentUserId="admin-1" />);

    fireEvent.click(await screen.findByRole("button", { name: "Make admin: alice" }));
    expect(await screen.findByText("Role updated for alice.")).toBeInTheDocument();

    fireEvent.click(await screen.findByRole("button", { name: "Activate bob" }));
    expect(await screen.findByText("bob activated.")).toBeInTheDocument();
    expect(fetchMock.mock.calls[1]?.[1]).toMatchObject({ method: "PATCH", body: JSON.stringify({ role: "admin" }) });
    expect(fetchMock.mock.calls[3]?.[1]).toMatchObject({ method: "PATCH", body: JSON.stringify({ active: true }) });
  });

  it("marks users linked to SSO and lets an admin unlink them", async () => {
    const linked = { ...alice, oidc_linked: true };
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(jsonResponse(200, { users: [linked] }))
      .mockResolvedValueOnce(jsonResponse(204, undefined))
      .mockResolvedValueOnce(jsonResponse(200, { users: [alice] }));
    vi.stubGlobal("fetch", fetchMock);
    render(<UserAdmin csrfToken="tok" currentUserId="admin-1" />);

    expect(await screen.findByText(/Linked to SSO/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Unlink SSO for alice" }));

    expect(await screen.findByText("Linked sign-in removed for alice.")).toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/users/user-1/oidc",
      expect.objectContaining({
        method: "DELETE",
        headers: expect.objectContaining({ "X-CSRF-Token": "tok" }),
      }),
    );
  });

  it.each([
    { status: 409, code: "password_required", message: "This user has no password. Reset their password first, then unlink SSO." },
    // With OIDC disabled the server answers 404 not_found; the user still exists, so the message must not say otherwise.
    { status: 404, code: "not_found", message: "Something went wrong. Try again." },
  ])("reports a refused unlink ($code, HTTP $status) with the matching message", async ({ status, code, message }) => {
    const linked = { ...alice, oidc_linked: true };
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(jsonResponse(200, { users: [linked] }))
      .mockResolvedValueOnce(jsonResponse(status, { error: { code } }));
    vi.stubGlobal("fetch", fetchMock);
    render(<UserAdmin csrfToken="tok" currentUserId="admin-1" />);

    fireEvent.click(await screen.findByRole("button", { name: "Unlink SSO for alice" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(message);
    expect(screen.getByRole("button", { name: "Unlink SSO for alice" })).toBeInTheDocument();
  });

  it("shows no SSO control for users who are not linked", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(200, { users: [alice] })));
    render(<UserAdmin csrfToken="tok" currentUserId="admin-1" />);

    await screen.findByRole("button", { name: "Deactivate alice" });
    expect(screen.queryByRole("button", { name: "Unlink SSO for alice" })).not.toBeInTheDocument();
    expect(screen.queryByText(/Linked to SSO/)).not.toBeInTheDocument();
  });

  it("keeps the reset form closed until its disclosure opens it, and validates before calling the server", async () => {
    const fetchMock = vi.fn().mockResolvedValueOnce(jsonResponse(200, { users: [alice] }));
    vi.stubGlobal("fetch", fetchMock);
    render(<UserAdmin csrfToken="tok" currentUserId="admin-1" />);

    const disclosure = await screen.findByRole("button", { name: "Reset password for alice" });
    expect(disclosure).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByLabelText("New password for alice")).toBeNull();

    fireEvent.click(disclosure);
    expect(disclosure).toHaveAttribute("aria-expanded", "true");
    const input = screen.getByLabelText("New password for alice");
    expect(input).toHaveFocus();
    fireEvent.change(input, { target: { value: "short" } });
    fireEvent.click(screen.getByRole("button", { name: "Save password" }));

    expect(await screen.findByText("Password must be 12 to 1024 characters.")).toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("closes the reset form with Cancel or Escape, clears the typed value and returns focus to the disclosure", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(jsonResponse(200, { users: [alice] })));
    render(<UserAdmin csrfToken="tok" currentUserId="admin-1" />);

    const disclosure = await screen.findByRole("button", { name: "Reset password for alice" });
    fireEvent.click(disclosure);
    fireEvent.change(screen.getByLabelText("New password for alice"), { target: { value: "partly typed" } });
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));

    expect(screen.queryByLabelText("New password for alice")).toBeNull();
    expect(disclosure).toHaveFocus();

    fireEvent.click(disclosure);
    expect(screen.getByLabelText("New password for alice")).toHaveValue("");
    fireEvent.keyDown(screen.getByLabelText("New password for alice"), { key: "Escape" });
    expect(screen.queryByLabelText("New password for alice")).toBeNull();
    expect(disclosure).toHaveFocus();
  });

  it("resets a password, closes the form on success and keeps it open with the value on failure", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(jsonResponse(200, { users: [alice] }))
      .mockResolvedValueOnce(jsonResponse(500, { error: { code: "internal" } }))
      .mockResolvedValueOnce(new Response(null, { status: 204 }))
      .mockResolvedValueOnce(jsonResponse(200, { users: [alice] }));
    vi.stubGlobal("fetch", fetchMock);
    render(<UserAdmin csrfToken="tok" currentUserId="admin-1" />);

    const disclosure = await screen.findByRole("button", { name: "Reset password for alice" });
    fireEvent.click(disclosure);
    fireEvent.change(screen.getByLabelText("New password for alice"), { target: { value: "correct horse battery" } });
    fireEvent.click(screen.getByRole("button", { name: "Save password" }));

    expect(await screen.findByText("Something went wrong. Try again.")).toBeInTheDocument();
    expect(screen.getByLabelText("New password for alice")).toHaveValue("correct horse battery");

    fireEvent.click(screen.getByRole("button", { name: "Save password" }));
    expect(await screen.findByText("Password reset for alice. Their sessions were revoked.")).toBeInTheDocument();
    expect(screen.queryByLabelText("New password for alice")).toBeNull();
    await waitFor(() => expect(disclosure).toHaveFocus());
    expect(fetchMock.mock.calls[2]?.[1]).toMatchObject({ method: "PUT", body: JSON.stringify({ password: "correct horse battery" }) });
  });

  it("validates the new user form before calling the server", async () => {
    const fetchMock = vi.fn().mockResolvedValueOnce(jsonResponse(200, { users: [] }));
    vi.stubGlobal("fetch", fetchMock);
    render(<UserAdmin csrfToken="tok" currentUserId="admin-1" />);

    fireEvent.change(await screen.findByLabelText("Username"), { target: { value: "bad name!" } });
    fireEvent.click(screen.getByRole("button", { name: "Create user" }));
    expect(await screen.findByText("Use 1 to 64 letters, numbers, dots, underscores or hyphens.")).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("Username"), { target: { value: "carol" } });
    fireEvent.change(screen.getByLabelText("Initial password"), { target: { value: "short" } });
    fireEvent.click(screen.getByRole("button", { name: "Create user" }));
    expect(await screen.findByText("Password must be 12 to 1024 characters.")).toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("shows session and connected-app counts, and 'Your session' for the signed-in administrator", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValueOnce(
        jsonResponse(200, {
          users: [
            { ...alice, active_sessions: 2, oauth_connections: 1 },
            { ...bob, id: "admin-1", username: "root", role: "admin", active: true },
          ],
        }),
      ),
    );
    render(<UserAdmin csrfToken="tok" currentUserId="admin-1" />);

    const table = await screen.findByRole("region", { name: /Users/ });
    const aliceRow = within(table).getByText("alice").closest("tr");
    expect(aliceRow).not.toBeNull();
    expect(within(aliceRow as HTMLElement).getByText("2")).toBeInTheDocument();
    expect(within(aliceRow as HTMLElement).getByText("1")).toBeInTheDocument();
    const rootRow = within(table).getByText(/root \(you\)/).closest("tr");
    expect(within(rootRow as HTMLElement).getByText("Your session")).toBeInTheDocument();
    expect(within(rootRow as HTMLElement).queryByRole("button", { name: /Revoke sessions and app access/ })).toBeNull();
    expect(within(rootRow as HTMLElement).getByText(/You cannot change your own role or status/)).toBeInTheDocument();
  });

  it("opens the revoke confirm with focus on Keep access, cancels on Escape, and returns focus to the trigger", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(jsonResponse(200, { users: [{ ...alice, active_sessions: 1, oauth_connections: 0 }] })));
    render(<UserAdmin csrfToken="tok" currentUserId="admin-1" />);

    const trigger = await screen.findByRole("button", { name: "Revoke sessions and app access for alice" });
    fireEvent.click(trigger);

    const group = screen.getByRole("group", { name: "Revoke sessions and app access for alice" });
    expect(within(group).getByRole("button", { name: "Keep access" })).toHaveFocus();
    expect(within(group).getByText(/This cannot be undone/)).toBeInTheDocument();

    fireEvent.keyDown(group, { key: "Escape" });
    expect(screen.queryByRole("group", { name: "Revoke sessions and app access for alice" })).toBeNull();
    expect(trigger).toHaveFocus();
  });

  it("keeps access unchanged when Keep access is chosen", async () => {
    const fetchMock = vi.fn().mockResolvedValueOnce(jsonResponse(200, { users: [alice] }));
    vi.stubGlobal("fetch", fetchMock);
    render(<UserAdmin csrfToken="tok" currentUserId="admin-1" />);

    fireEvent.click(await screen.findByRole("button", { name: "Revoke sessions and app access for alice" }));
    fireEvent.click(screen.getByRole("button", { name: "Keep access" }));

    expect(screen.queryByRole("group")).toBeNull();
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("revokes sessions and app access after confirmation and reports singular and plural counts", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(jsonResponse(200, { users: [{ ...alice, active_sessions: 1, oauth_connections: 3 }] }))
      .mockResolvedValueOnce(jsonResponse(200, { sessions_revoked: 1, oauth_grants_revoked: 3 }))
      .mockResolvedValueOnce(jsonResponse(200, { users: [{ ...alice, active_sessions: 0, oauth_connections: 0 }] }));
    vi.stubGlobal("fetch", fetchMock);
    render(<UserAdmin csrfToken="tok" currentUserId="admin-1" />);

    fireEvent.click(await screen.findByRole("button", { name: "Revoke sessions and app access for alice" }));
    fireEvent.click(screen.getByRole("button", { name: "Revoke sessions and app access" }));

    expect(await screen.findByText("Revoked 1 session and 3 connected apps for alice.")).toBeInTheDocument();
    expect(fetchMock).toHaveBeenNthCalledWith(
      2,
      "/api/v1/users/user-1/sessions/revoke",
      expect.objectContaining({ method: "POST", headers: expect.objectContaining({ "X-CSRF-Token": "tok" }) }),
    );
  });

  it("keeps the confirm open and shows an alert when revoking fails", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(jsonResponse(200, { users: [alice] }))
      .mockResolvedValueOnce(jsonResponse(500, { error: { code: "internal" } }));
    vi.stubGlobal("fetch", fetchMock);
    render(<UserAdmin csrfToken="tok" currentUserId="admin-1" />);

    fireEvent.click(await screen.findByRole("button", { name: "Revoke sessions and app access for alice" }));
    fireEvent.click(screen.getByRole("button", { name: "Revoke sessions and app access" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Access could not be revoked. Try again.");
    expect(screen.getByRole("group", { name: "Revoke sessions and app access for alice" })).toBeInTheDocument();
  });

  it("uses the phone card layout without a table below 768px", async () => {
    const original = window.matchMedia;
    window.matchMedia = vi.fn().mockImplementation((query: string) => ({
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
      vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(jsonResponse(200, { users: [alice] })));
      render(<UserAdmin csrfToken="tok" currentUserId="admin-1" />);

      await screen.findByRole("list", { name: "Users" });
      expect(screen.queryByRole("table")).toBeNull();
      expect(screen.getByRole("button", { name: "Revoke sessions and app access for alice" })).toBeInTheDocument();
    } finally {
      window.matchMedia = original;
    }
  });

  it("creates a user and reports the new username", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(jsonResponse(200, { users: [] }))
      .mockResolvedValueOnce(jsonResponse(201, { ...alice, username: "carol" }))
      .mockResolvedValueOnce(jsonResponse(200, { users: [{ ...alice, username: "carol" }] }));
    vi.stubGlobal("fetch", fetchMock);
    render(<UserAdmin csrfToken="tok" currentUserId="admin-1" />);

    fireEvent.change(await screen.findByLabelText("Username"), { target: { value: "carol" } });
    fireEvent.change(screen.getByLabelText("Initial password"), { target: { value: "correct horse battery" } });
    fireEvent.click(screen.getByRole("button", { name: "Create user" }));

    expect(await screen.findByText("Created user carol.")).toBeInTheDocument();
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(3));
  });
});

describe("UserAdmin with server-supplied codes", () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  // The load error code comes from the server body. An inherited key must not render a function.
  it.each(["constructor", "__proto__"])("shows the generic internal message for the inherited load code %s", async (code) => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(403, { error: { code } })));

    render(<UserAdmin csrfToken="tok" currentUserId="admin-1" />);

    expect(await screen.findByText("Something went wrong. Try again.")).toBeInTheDocument();
  });
});
