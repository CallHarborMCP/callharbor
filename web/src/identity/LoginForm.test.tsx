import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { LoginForm } from "./LoginForm";

function jsonResponse(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

// routeFetch answers the provider list and the session call separately, so a
// test can assert the sign-in request without the provider lookup getting its
// response. Unknown paths fail loudly.
function routeFetch(handlers: { session?: Response | Promise<Response>; providers?: unknown }) {
  return vi.fn((input: RequestInfo | URL) => {
    const path = String(input);
    if (path === "/api/oidc/providers") {
      return Promise.resolve(jsonResponse(200, handlers.providers ?? []));
    }
    if (path === "/api/session" && handlers.session) {
      return Promise.resolve(handlers.session);
    }
    return Promise.reject(new Error(`unexpected request ${path}`));
  });
}

function submit(username: string, password: string) {
  fireEvent.change(screen.getByLabelText("Username"), { target: { value: username } });
  fireEvent.change(screen.getByLabelText("Password"), { target: { value: password } });
  fireEvent.click(screen.getByRole("button", { name: "Sign in" }));
}

describe("LoginForm", () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("signs in and reports the session", async () => {
    const session = { user: { id: "u1", username: "alice", role: "user" }, csrf_token: "tok" };
    const fetchMock = routeFetch({ session: jsonResponse(200, session) });
    vi.stubGlobal("fetch", fetchMock);
    const onSignedIn = vi.fn();
    render(<LoginForm onSignedIn={onSignedIn} />);

    submit("alice", "correct horse battery");

    await waitFor(() => expect(onSignedIn).toHaveBeenCalledWith(session));
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/session",
      expect.objectContaining({ method: "POST", body: JSON.stringify({ username: "alice", password: "correct horse battery" }) }),
    );
  });

  it("shows one generic message for invalid credentials", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(401, { error: { code: "invalid_credentials" } })));
    const onSignedIn = vi.fn();
    render(<LoginForm onSignedIn={onSignedIn} />);

    submit("alice", "wrong password value");

    expect(await screen.findByText("Invalid username or password.")).toBeInTheDocument();
    expect(onSignedIn).not.toHaveBeenCalled();
  });

  it("explains throttling without revealing account state", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(429, { error: { code: "throttled" } })));
    render(<LoginForm onSignedIn={() => {}} />);

    submit("alice", "anything here");

    expect(await screen.findByText(/Too many failed sign-in attempts/)).toBeInTheDocument();
  });

  it("does not submit a sign-in when fields are empty", async () => {
    const fetchMock = routeFetch({});
    vi.stubGlobal("fetch", fetchMock);
    render(<LoginForm onSignedIn={() => {}} />);

    fireEvent.click(screen.getByRole("button", { name: "Sign in" }));

    expect(screen.getByText("Enter your username and password.")).toBeInTheDocument();
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith("/api/oidc/providers", expect.anything()));
    expect(fetchMock).not.toHaveBeenCalledWith("/api/session", expect.anything());
  });

  it("offers one link per configured provider, named for screen readers", async () => {
    vi.stubGlobal("fetch", routeFetch({
      providers: [
        { id: "corp", display_name: "Corp SSO" },
        { id: "partner", display_name: "Partner ID" },
      ],
    }));
    render(<LoginForm onSignedIn={() => {}} />);

    const corp = await screen.findByRole("link", { name: "Continue with Corp SSO" });
    expect(corp).toHaveAttribute("href", "/api/oidc/corp/login?return_to=%2F");
    expect(screen.getByRole("link", { name: "Continue with Partner ID" })).toHaveAttribute(
      "href",
      "/api/oidc/partner/login?return_to=%2F",
    );
    // The local sign-in button stays unambiguous next to the provider links.
    expect(screen.getByRole("button", { name: "Sign in" })).toBeInTheDocument();
  });

  it("shows no provider links when the list fails or is empty", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(500, { error: { code: "internal" } })));
    render(<LoginForm onSignedIn={() => {}} />);

    await waitFor(() => expect(screen.queryByRole("link")).not.toBeInTheDocument());
    expect(screen.getByRole("button", { name: "Sign in" })).toBeInTheDocument();
  });

  it("maps a callback error from the URL once and removes it from the address bar", () => {
    window.history.replaceState(null, "", "/?oidc_error=state_invalid&keep=1");
    vi.stubGlobal("fetch", routeFetch({}));
    render(<LoginForm onSignedIn={() => {}} />);

    expect(screen.getByRole("alert")).toHaveTextContent("The sign-in attempt expired or was already used.");
    expect(window.location.search).toBe("?keep=1");
  });

  it("shows a generic message for an unknown callback code", () => {
    window.history.replaceState(null, "", "/?oidc_error=<script>boom");
    vi.stubGlobal("fetch", routeFetch({}));
    render(<LoginForm onSignedIn={() => {}} />);

    expect(screen.getByRole("alert")).toHaveTextContent("Sign-in did not complete. Try again.");
    expect(screen.getByRole("alert").innerHTML).not.toContain("<script>");
  });
});
