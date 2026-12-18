import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { AppShell } from "./AppShell";
import type { Session } from "../identity/session";

function jsonResponse(status: number, body: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const adminSession: Session = {
  user: { id: "admin-1", username: "root", role: "admin" },
  csrf_token: "csrf-admin",
};

const userSession: Session = {
  user: { id: "user-1", username: "alice", role: "user" },
  csrf_token: "csrf-user",
};

/** Sets the URL before rendering, the way a page load would. */
function setPath(path: string) {
  window.history.replaceState(null, "", path);
}

/** Routes fetch by URL so each view gets an empty but valid response. */
function stubApi(overrides: Record<string, () => Response> = {}) {
  const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    for (const [prefix, respond] of Object.entries(overrides)) {
      if (url.startsWith(prefix)) return respond();
    }
    if (url.startsWith("/api/v1/call-stats")) {
      return jsonResponse(200, emptyStats);
    }
    if (url.startsWith("/api/v1/calls")) {
      return jsonResponse(200, { calls: [], next_cursor: "" });
    }
    if (url.startsWith("/api/users")) {
      return jsonResponse(200, { users: [] });
    }
    if (url.startsWith("/api/oauth/grants")) {
      return jsonResponse(200, { grants: [] });
    }
    return jsonResponse(200, {});
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

const emptyStats = {
  days: 7,
  since: null,
  total_calls: 0,
  technical_status: { queued: 0, initiating: 0, ringing: 0, active: 0, ending: 0, ended: 0, failed: 0 },
  connected_calls: 0,
  task_outcome: { success: 0, partial: 0, failed: 0, unknown: 0, pending: 0 },
  cost: { confirmed: [], estimated: [], unavailable_calls: 0 },
};

describe("AppShell", () => {
  beforeEach(() => {
    setPath("/");
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
    setPath("/");
  });

  describe("navigation by role", () => {
    it("hides user administration from non-admins", () => {
      stubApi();
      setPath("/");
      render(<AppShell session={userSession} onSignedOut={() => {}} />);

      expect(screen.getByText("Signed in as alice (user)")).toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Users" })).not.toBeInTheDocument();
      expect(screen.queryByRole("heading", { name: "Users" })).not.toBeInTheDocument();
    });

    it("shows no Administration item to non-admins", () => {
      stubApi();
      setPath("/");
      render(<AppShell session={userSession} onSignedOut={() => {}} />);

      expect(screen.queryByRole("button", { name: "Administration" })).not.toBeInTheDocument();
      expect(screen.queryByText("Administration")).not.toBeInTheDocument();
      for (const label of ["Users", "Policies", "Sharing", "Audit log", "Diagnostics", "Content access"]) {
        expect(screen.queryByRole("button", { name: label })).not.toBeInTheDocument();
      }
    });

    it("shows one Administration item to administrators and none of the area labels in the primary nav", () => {
      stubApi();
      setPath("/");
      render(<AppShell session={adminSession} onSignedOut={() => {}} />);

      const primary = screen.getByRole("navigation", { name: "Sections" });
      expect(within(primary).getAllByRole("button", { name: "Administration" })).toHaveLength(1);
      for (const label of ["Users", "Policies", "Sharing", "Audit log", "Diagnostics", "Content access"]) {
        expect(within(primary).queryByRole("button", { name: label })).not.toBeInTheDocument();
      }
    });

    it("marks Administration as the current item on every admin area", () => {
      stubApi();
      setPath("/admin/audit");
      render(<AppShell session={adminSession} onSignedOut={() => {}} />);

      expect(screen.getByRole("button", { name: "Administration" })).toHaveAttribute("aria-current", "page");
      expect(screen.getByRole("button", { name: "Dashboard" })).not.toHaveAttribute("aria-current");
    });

    it("shows the restricted message on every /admin page to a non-admin without calling the API", () => {
      const fetchMock = stubApi();
      setPath("/admin/policies");
      render(<AppShell session={userSession} onSignedOut={() => {}} />);

      expect(screen.getByRole("heading", { level: 1, name: "Administration" })).toBeInTheDocument();
      expect(screen.getByText("This page is available to administrators only.")).toBeInTheDocument();
      expect(screen.queryByRole("navigation", { name: "Administration sections" })).not.toBeInTheDocument();
      expect(fetchMock.mock.calls.map(([url]) => String(url))).not.toContain("/api/users");
    });

    it("renders each administration area for an administrator with its sub-navigation link current", () => {
      stubApi();
      setPath("/admin/audit");
      render(<AppShell session={adminSession} onSignedOut={() => {}} />);

      expect(screen.getByRole("heading", { level: 1, name: "Audit log" })).toBeInTheDocument();
      const subnav = screen.getByRole("navigation", { name: "Administration sections" });
      const links = within(subnav).getAllByRole("link");
      expect(links.map((link) => link.textContent)).toEqual([
        "Users",
        "Policies",
        "Sharing",
        "Audit log",
        "Diagnostics",
        "Content access",
      ]);
      expect(within(subnav).getByRole("link", { name: "Audit log" })).toHaveAttribute("aria-current", "page");
      expect(within(subnav).getByRole("link", { name: "Users" })).not.toHaveAttribute("aria-current");
    });

    it("places the sub-navigation before the h1 in the document order", () => {
      stubApi();
      setPath("/admin/policies");
      render(<AppShell session={adminSession} onSignedOut={() => {}} />);

      const subnav = screen.getByRole("navigation", { name: "Administration sections" });
      const heading = screen.getByRole("heading", { level: 1, name: "Policies" });
      expect(subnav.compareDocumentPosition(heading) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    });

    it("redirects /users to /admin/users for administrators and marks the Users area current", async () => {
      stubApi({ "/api/users": () => jsonResponse(200, { users: [] }) });
      setPath("/users");
      render(<AppShell session={adminSession} onSignedOut={() => {}} />);

      expect(window.location.pathname).toBe("/admin/users");
      expect(await screen.findByRole("heading", { level: 1, name: "Users" })).toBeInTheDocument();
      expect(screen.getByRole("link", { name: "Users" })).toHaveAttribute("aria-current", "page");
      expect(screen.getByRole("button", { name: "Administration" })).toHaveAttribute("aria-current", "page");
    });

    it("shows the admin section and the signed-in role for administrators", () => {
      stubApi();
      setPath("/");
      render(<AppShell session={adminSession} onSignedOut={() => {}} />);

      expect(screen.getByText("Signed in as root (administrator)")).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Administration" })).toBeInTheDocument();
    });

    it("shows Connected apps to every role", async () => {
      const fetchMock = stubApi();
      setPath("/apps");
      render(<AppShell session={userSession} onSignedOut={() => {}} />);

      expect(await screen.findByRole("heading", { level: 1, name: "Connected apps" })).toBeInTheDocument();
      expect(fetchMock).toHaveBeenCalledWith("/api/oauth/grants", expect.objectContaining({ method: "GET" }));
    });

    it("redirects /users for non-admins to the restricted admin page without calling the API", () => {
      const fetchMock = stubApi();
      setPath("/users");
      render(<AppShell session={userSession} onSignedOut={() => {}} />);

      expect(window.location.pathname).toBe("/admin/users");
      expect(screen.getByRole("heading", { level: 1, name: "Administration" })).toBeInTheDocument();
      expect(screen.getByText("This page is available to administrators only.")).toBeInTheDocument();
      expect(screen.queryByRole("navigation", { name: "Administration sections" })).not.toBeInTheDocument();
      expect(fetchMock.mock.calls.map(([url]) => String(url))).not.toContain("/api/users");
    });
  });

  describe("URL routing", () => {
    it("renders the section for the current URL and marks it as the current page", () => {
      stubApi();
      setPath("/settings");
      render(<AppShell session={userSession} onSignedOut={() => {}} />);

      expect(screen.getByRole("button", { name: "Settings" })).toHaveAttribute("aria-current", "page");
      expect(screen.getByRole("button", { name: "Dashboard" })).not.toHaveAttribute("aria-current");
      expect(screen.getByRole("heading", { level: 1, name: "Settings" })).toBeInTheDocument();
    });

    it("navigates with pushState when a nav button is clicked", async () => {
      stubApi();
      render(<AppShell session={userSession} onSignedOut={() => {}} />);
      const pushSpy = vi.spyOn(window.history, "pushState");

      fireEvent.click(screen.getByRole("button", { name: "Connected apps" }));

      expect(pushSpy).toHaveBeenCalledWith(null, "", "/apps");
      expect(window.location.pathname).toBe("/apps");
      expect(await screen.findByRole("heading", { level: 1, name: "Connected apps" })).toBeInTheDocument();
      pushSpy.mockRestore();
    });

    it("follows back and forward through popstate", async () => {
      stubApi();
      setPath("/");
      render(<AppShell session={userSession} onSignedOut={() => {}} />);
      fireEvent.click(screen.getByRole("button", { name: "Settings" }));
      expect(screen.getByRole("heading", { level: 1, name: "Settings" })).toBeInTheDocument();

      act(() => {
        window.history.replaceState(null, "", "/");
        window.dispatchEvent(new PopStateEvent("popstate", { state: null }));
      });
      expect(screen.getByRole("heading", { level: 1, name: "Dashboard" })).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Dashboard" })).toHaveAttribute("aria-current", "page");
    });

    it("moves focus to the new view heading after navigation", () => {
      stubApi();
      render(<AppShell session={userSession} onSignedOut={() => {}} />);

      fireEvent.click(screen.getByRole("button", { name: "Settings" }));

      expect(screen.getByRole("heading", { level: 1, name: "Settings" })).toHaveFocus();
    });

    it("shows a not-found view for unknown paths instead of redirecting", () => {
      stubApi();
      setPath("/nope");
      render(<AppShell session={userSession} onSignedOut={() => {}} />);

      expect(screen.getByRole("heading", { level: 1, name: "Page not found" })).toBeInTheDocument();
      expect(window.location.pathname).toBe("/nope");
    });

    it("hands the filter query string to the calls list", async () => {
      const fetchMock = stubApi();
      setPath("/calls?status=failed");
      render(<AppShell session={userSession} onSignedOut={() => {}} />);

      await waitFor(() =>
        expect(fetchMock.mock.calls.map(([url]) => String(url))).toContainEqual(expect.stringContaining("status=failed")),
      );
    });

    it("shows Administration and the restricted message, not a call, for a non-admin on an admin call address", () => {
      const fetchMock = stubApi();
      setPath("/admin/content/calls/call_1");
      render(<AppShell session={userSession} onSignedOut={() => {}} />);

      expect(screen.getByRole("heading", { level: 1, name: "Administration" })).toBeInTheDocument();
      expect(screen.queryByRole("heading", { name: "Call details" })).not.toBeInTheDocument();
      expect(screen.getByText("This page is available to administrators only.")).toBeInTheDocument();
      expect(fetchMock.mock.calls.map(([url]) => String(url))).not.toContainEqual(expect.stringContaining("call_1"));
    });

    it("gives an administrator on an admin call address the call heading, with the content access view", () => {
      stubApi();
      setPath("/admin/content/calls/call_1");
      render(<AppShell session={adminSession} onSignedOut={() => {}} />);

      expect(screen.getByRole("heading", { level: 1, name: "Call details" })).toBeInTheDocument();
      expect(screen.getByRole("link", { name: "Content access" })).toHaveAttribute("aria-current", "page");
    });

    it("shows the call detail view for /calls/{id}", async () => {
      stubApi({
        "/api/v1/calls/call_1": () => jsonResponse(404, { error: { code: "not_found" } }),
      });
      setPath("/calls/call_1");
      render(<AppShell session={userSession} onSignedOut={() => {}} />);

      expect(await screen.findByText("Call not found.")).toBeInTheDocument();
    });
  });

  describe("settings sub-pages", () => {
    it("shows the sub-navigation with the current page and one h1", () => {
      stubApi();
      setPath("/settings/recording");
      render(<AppShell session={userSession} onSignedOut={() => {}} />);

      const subnav = screen.getByRole("navigation", { name: "Settings sections" });
      expect(within(subnav).getAllByRole("link").map((link) => link.textContent)).toEqual([
        "Appearance",
        "Recording and retention",
        "Sign-in methods",
      ]);
      expect(within(subnav).getByRole("link", { name: "Recording and retention" })).toHaveAttribute("aria-current", "page");
      expect(within(subnav).getByRole("link", { name: "Appearance" })).not.toHaveAttribute("aria-current");
      expect(screen.getAllByRole("heading", { level: 1 })).toHaveLength(1);
      expect(screen.getByRole("heading", { level: 1, name: "Settings" })).toBeInTheDocument();
    });

    it("keeps Settings current in the sidebar on every settings page", () => {
      stubApi();
      setPath("/settings/sign-in");
      render(<AppShell session={userSession} onSignedOut={() => {}} />);

      expect(screen.getByRole("button", { name: "Settings" })).toHaveAttribute("aria-current", "page");
    });

    it("treats an unknown settings sub-page as not-found", () => {
      stubApi();
      setPath("/settings/x");
      render(<AppShell session={userSession} onSignedOut={() => {}} />);

      expect(screen.getByRole("heading", { level: 1, name: "Page not found" })).toBeInTheDocument();
      expect(window.location.pathname).toBe("/settings/x");
    });

    it("moves a successful link result from /settings?oidc_linked=1 to /settings/sign-in and shows it there", async () => {
      // Sign-in methods render only when a provider is configured or the account is linked, so offer one.
      stubApi({ "/api/oidc/providers": () => jsonResponse(200, [{ id: "corp", display_name: "Corp SSO" }]) });
      setPath("/settings?oidc_linked=1");
      render(<AppShell session={userSession} onSignedOut={() => {}} />);

      await waitFor(() => expect(window.location.pathname).toBe("/settings/sign-in"));
      // SignInMethods shows the result once and clears the flag from the URL, so no query remains.
      expect(await screen.findByText("Sign-in method linked to your account.")).toBeInTheDocument();
      expect(window.location.search).toBe("");
      expect(screen.getByRole("link", { name: "Sign-in methods" })).toHaveAttribute("aria-current", "page");
      expect(screen.getByRole("heading", { level: 1, name: "Settings" })).toBeInTheDocument();
    });

    it("moves an OIDC result flag from /settings to the sign-in page, where it is shown", async () => {
      stubApi();
      setPath("/settings?oidc_error=denied");
      render(<AppShell session={userSession} onSignedOut={() => {}} />);

      expect(await screen.findByRole("heading", { level: 1, name: "Settings" })).toBeInTheDocument();
      await waitFor(() => expect(window.location.pathname).toBe("/settings/sign-in"));
      expect(screen.getByRole("link", { name: "Sign-in methods" })).toHaveAttribute("aria-current", "page");
    });
  });

  describe("phone Menu disclosure", () => {
    // The Menu is a phone-only disclosure. jsdom has no matchMedia, which reads as desktop, so report phone width.
    beforeEach(() => {
      vi.stubGlobal("matchMedia", (query: string) => ({
        matches: query === "(max-width: 768px)",
        media: query,
        onchange: null,
        addEventListener: () => {},
        removeEventListener: () => {},
        addListener: () => {},
        removeListener: () => {},
        dispatchEvent: () => false,
      }));
    });

    it("opens the navigation from the Menu button and reports it as expanded", () => {
      stubApi();
      setPath("/");
      render(<AppShell session={userSession} onSignedOut={() => {}} />);

      const menu = screen.getByRole("button", { name: "Menu" });
      expect(menu).toHaveAttribute("aria-expanded", "false");
      fireEvent.click(menu);

      expect(menu).toHaveAttribute("aria-expanded", "true");
      expect(menu).toHaveAttribute("aria-controls", "primary-navigation");
      expect(document.getElementById("primary-navigation")).toHaveAttribute("data-open", "true");
    });

    it("closes on Escape and returns focus to the Menu button", () => {
      stubApi();
      setPath("/");
      render(<AppShell session={userSession} onSignedOut={() => {}} />);

      const menu = screen.getByRole("button", { name: "Menu" });
      fireEvent.click(menu);
      fireEvent.keyDown(screen.getByRole("button", { name: "Dashboard" }), { key: "Escape" });

      expect(menu).toHaveAttribute("aria-expanded", "false");
      expect(menu).toHaveFocus();
    });

    it("leaves an Escape that another handler already prevented to that handler, so the Menu stays open", () => {
      stubApi();
      setPath("/");
      render(<AppShell session={userSession} onSignedOut={() => {}} />);

      const menu = screen.getByRole("button", { name: "Menu" });
      fireEvent.click(menu);
      // A dialog that handles Escape calls preventDefault first. The shell must not also act on it.
      const handled = new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true });
      handled.preventDefault();
      document.dispatchEvent(handled);

      expect(menu).toHaveAttribute("aria-expanded", "true");
    });

    it("closes when focus moves out of the Menu into the page, and leaves focus where it moved", () => {
      stubApi();
      setPath("/");
      render(<AppShell session={userSession} onSignedOut={() => {}} />);

      const menu = screen.getByRole("button", { name: "Menu" });
      fireEvent.click(menu);
      expect(menu).toHaveAttribute("aria-expanded", "true");

      // Focus moves past the panel's last control into the page, which the fixed panel would cover.
      const main = document.querySelector("main");
      if (!main) throw new Error("the shell renders no main element");
      main.tabIndex = -1;
      act(() => main.focus());

      expect(menu).toHaveAttribute("aria-expanded", "false");
      expect(main).toHaveFocus();
    });

    it("keeps the Menu open while focus stays inside the panel or on the Menu button", () => {
      stubApi();
      setPath("/");
      render(<AppShell session={userSession} onSignedOut={() => {}} />);

      const menu = screen.getByRole("button", { name: "Menu" });
      fireEvent.click(menu);
      act(() => screen.getByRole("button", { name: "Dashboard" }).focus());
      expect(menu).toHaveAttribute("aria-expanded", "true");
      act(() => menu.focus());
      expect(menu).toHaveAttribute("aria-expanded", "true");
    });

    it("closes after a destination is chosen", () => {
      stubApi();
      setPath("/");
      render(<AppShell session={userSession} onSignedOut={() => {}} />);

      const menu = screen.getByRole("button", { name: "Menu" });
      fireEvent.click(menu);
      fireEvent.click(screen.getByRole("button", { name: "Connected apps" }));

      expect(window.location.pathname).toBe("/apps");
      expect(menu).toHaveAttribute("aria-expanded", "false");
    });

    it("closes the Menu when the view changes, for example after back or forward", () => {
      stubApi();
      setPath("/");
      render(<AppShell session={userSession} onSignedOut={() => {}} />);

      const menu = screen.getByRole("button", { name: "Menu" });
      fireEvent.click(menu);
      expect(menu).toHaveAttribute("aria-expanded", "true");

      act(() => {
        window.history.replaceState(null, "", "/calls");
        window.dispatchEvent(new PopStateEvent("popstate", { state: null }));
      });
      expect(menu).toHaveAttribute("aria-expanded", "false");
    });

    it("closes the Menu when the viewport becomes desktop, and does not reopen it when returning to phone", () => {
      const listeners: (() => void)[] = [];
      let phone = true;
      vi.stubGlobal("matchMedia", (query: string) => ({
        get matches() {
          return query === "(max-width: 768px)" ? phone : false;
        },
        media: query,
        onchange: null,
        addEventListener: (_: string, cb: () => void) => listeners.push(cb),
        removeEventListener: () => {},
        addListener: () => {},
        removeListener: () => {},
        dispatchEvent: () => false,
      }));
      stubApi();
      setPath("/");
      render(<AppShell session={userSession} onSignedOut={() => {}} />);

      const menu = screen.getByRole("button", { name: "Menu" });
      fireEvent.click(menu);
      expect(menu).toHaveAttribute("aria-expanded", "true");

      // The Menu button stays in the tree (CSS hides it on desktop), so check its state, not its presence.
      act(() => {
        phone = false;
        listeners.forEach((cb) => cb());
      });
      expect(screen.getByRole("button", { name: "Menu" })).toHaveAttribute("aria-expanded", "false");
      expect(document.getElementById("primary-navigation")).toHaveAttribute("data-open", "false");

      act(() => {
        phone = true;
        listeners.forEach((cb) => cb());
      });
      expect(screen.getByRole("button", { name: "Menu" })).toHaveAttribute("aria-expanded", "false");
    });

    it("keeps the account block and the grouped navigation inside the panel", () => {
      stubApi();
      setPath("/");
      render(<AppShell session={adminSession} onSignedOut={() => {}} />);

      const panel = document.getElementById("primary-navigation");
      expect(panel).not.toBeNull();
      expect(within(panel as HTMLElement).getByText("Signed in as root (administrator)")).toBeInTheDocument();
      expect(within(panel as HTMLElement).getByRole("button", { name: "Sign out" })).toBeInTheDocument();
      expect(within(panel as HTMLElement).getByRole("group", { name: "Calls" })).toBeInTheDocument();
      expect(within(panel as HTMLElement).getByRole("group", { name: "Configuration" })).toBeInTheDocument();
      // The administration item is in the list, but its group is unnamed, so "Administration" is announced once.
      expect(within(panel as HTMLElement).queryByRole("group", { name: "Administration" })).not.toBeInTheDocument();
      expect(within(panel as HTMLElement).getByRole("button", { name: "Administration" })).toBeInTheDocument();
    });

    it("names no complementary landmark, so the Sections navigation is the only labelled landmark in the shell", () => {
      stubApi();
      setPath("/");
      render(<AppShell session={adminSession} onSignedOut={() => {}} />);

      // The panel element is an aside with no name, so it cannot collide with the Sections navigation.
      const panel = document.getElementById("primary-navigation");
      expect(panel?.tagName).toBe("ASIDE");
      expect(panel).not.toHaveAttribute("aria-label");
      expect(panel).not.toHaveAttribute("aria-labelledby");
      expect(screen.getByRole("navigation", { name: "Sections" })).toBeInTheDocument();
    });
  });

  it("signs out through the logout endpoint", async () => {
    const fetchMock = vi.fn().mockResolvedValue(new Response(null, { status: 204 }));
    vi.stubGlobal("fetch", fetchMock);
    const onSignedOut = vi.fn();
    render(<AppShell session={userSession} onSignedOut={onSignedOut} />);

    fireEvent.click(screen.getByRole("button", { name: "Sign out" }));

    await waitFor(() => expect(onSignedOut).toHaveBeenCalled());
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/session",
      expect.objectContaining({ method: "DELETE", headers: expect.objectContaining({ "X-CSRF-Token": "csrf-user" }) }),
    );
  });

  it("lists users for administrators and marks their own row", async () => {
    const users = [
      { id: "admin-1", username: "root", role: "admin", active: true, created_at: "x", updated_at: "x" },
      { id: "user-1", username: "alice", role: "user", active: true, created_at: "x", updated_at: "x" },
    ];
    stubApi({ "/api/users": () => jsonResponse(200, { users }) });
    setPath("/users");
    render(<AppShell session={adminSession} onSignedOut={() => {}} />);

    expect(await screen.findByText("alice")).toBeInTheDocument();
    expect(screen.getByText("root (you)")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Deactivate alice" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "Deactivate root" })).toBeDisabled();
  });

  it("sends CSRF on user mutations and reloads the list", async () => {
    const users = [{ id: "user-1", username: "alice", role: "user", active: true, created_at: "x", updated_at: "x" }];
    const fetchMock = vi
      .fn()
      .mockImplementation(async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        if (url === "/api/users" && init?.method === "GET") return jsonResponse(200, { users });
        if (url === "/api/users/user-1" && init?.method === "PATCH") return new Response(null, { status: 204 });
        return jsonResponse(200, { users: [{ ...users[0], active: false }] });
      });
    vi.stubGlobal("fetch", fetchMock);
    setPath("/users");
    render(<AppShell session={adminSession} onSignedOut={() => {}} />);

    fireEvent.click(await screen.findByRole("button", { name: "Deactivate alice" }));

    expect(await screen.findByText("alice deactivated.")).toBeInTheDocument();
    expect(fetchMock).toHaveBeenNthCalledWith(
      2,
      "/api/users/user-1",
      expect.objectContaining({ method: "PATCH", headers: expect.objectContaining({ "X-CSRF-Token": "csrf-admin" }) }),
    );
  });

  it("surfaces last-admin rejection from the server", async () => {
    const users = [{ id: "other", username: "bob", role: "admin", active: true, created_at: "x", updated_at: "x" }];
    vi.stubGlobal(
      "fetch",
      vi
        .fn()
        .mockResolvedValueOnce(jsonResponse(200, { users }))
        .mockResolvedValueOnce(jsonResponse(409, { error: { code: "last_admin" } }))
        .mockResolvedValueOnce(jsonResponse(200, { users })),
    );
    setPath("/users");
    render(<AppShell session={adminSession} onSignedOut={() => {}} />);

    fireEvent.click(await screen.findByRole("button", { name: "Make user: bob" }));

    expect(await screen.findByText("At least one active administrator must remain.")).toBeInTheDocument();
  });
});
