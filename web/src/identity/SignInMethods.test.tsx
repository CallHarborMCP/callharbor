import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { SignInMethods } from "./SignInMethods";

function jsonResponse(status: number, body: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const corp = { id: "corp", display_name: "Corp SSO" };

// routeFetch answers the provider list and leaves other calls to the test.
function routeFetch(extra: (path: string, init?: RequestInit) => Response | Promise<Response>, providers: unknown = [corp]) {
  return vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
    const path = String(input);
    if (path === "/api/oidc/providers") {
      return Promise.resolve(jsonResponse(200, providers));
    }
    return Promise.resolve(extra(path, init));
  });
}

describe("SignInMethods", () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
    window.history.replaceState(null, "", "/");
  });

  it("renders nothing when no provider is configured and the account is not linked", async () => {
    vi.stubGlobal("fetch", routeFetch(() => jsonResponse(200, {}), []));
    const { container } = render(<SignInMethods csrfToken="tok" linked={false} onLinkedChange={() => {}} />);

    await waitFor(() => expect(globalThis.fetch).toHaveBeenCalled());
    expect(container).toBeEmptyDOMElement();
  });

  it("asks for the current password before starting a link and then redirects to the provider", async () => {
    const fetchMock = routeFetch((path) => {
      if (path === "/api/oidc/corp/link") {
        return jsonResponse(200, { authorization_url: "https://idp.example/authorize?x=1" });
      }
      return jsonResponse(404, {});
    });
    vi.stubGlobal("fetch", fetchMock);
    render(<SignInMethods csrfToken="tok" linked={false} onLinkedChange={() => {}} />);

    fireEvent.click(await screen.findByRole("button", { name: "Link Corp SSO" }));
    const password = screen.getByLabelText("Current password to link Corp SSO");
    fireEvent.change(password, { target: { value: "correct horse battery" } });
    fireEvent.click(screen.getByRole("button", { name: "Continue to Corp SSO" }));

    await waitFor(() =>
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/oidc/corp/link",
        expect.objectContaining({
          method: "POST",
          body: JSON.stringify({ password: "correct horse battery" }),
        }),
      ),
    );
  });

  it("requires a password before contacting the server", async () => {
    const fetchMock = routeFetch(() => jsonResponse(200, {}));
    vi.stubGlobal("fetch", fetchMock);
    render(<SignInMethods csrfToken="tok" linked={false} onLinkedChange={() => {}} />);

    fireEvent.click(await screen.findByRole("button", { name: "Link Corp SSO" }));
    fireEvent.click(screen.getByRole("button", { name: "Continue to Corp SSO" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Enter your current password to link this sign-in method.");
    expect(fetchMock).not.toHaveBeenCalledWith("/api/oidc/corp/link", expect.anything());
  });

  it("explains a wrong password without echoing server text", async () => {
    vi.stubGlobal(
      "fetch",
      routeFetch(() => jsonResponse(403, { error: { code: "password_invalid" } })),
    );
    render(<SignInMethods csrfToken="tok" linked={false} onLinkedChange={() => {}} />);

    fireEvent.click(await screen.findByRole("button", { name: "Link Corp SSO" }));
    fireEvent.change(screen.getByLabelText("Current password to link Corp SSO"), { target: { value: "nope" } });
    fireEvent.click(screen.getByRole("button", { name: "Continue to Corp SSO" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("That password is not correct.");
  });

  it("unlinks and reports the change through onLinkedChange", async () => {
    const onLinkedChange = vi.fn();
    const fetchMock = routeFetch((path, init) => {
      if (path === "/api/oidc/identity" && init?.method === "DELETE") {
        return new Response(null, { status: 204 });
      }
      return jsonResponse(404, {});
    });
    vi.stubGlobal("fetch", fetchMock);
    render(<SignInMethods csrfToken="tok" linked onLinkedChange={onLinkedChange} />);

    fireEvent.click(await screen.findByRole("button", { name: "Unlink identity provider" }));

    expect(await screen.findByRole("status")).toHaveTextContent("Linked sign-in method removed.");
    expect(onLinkedChange).toHaveBeenCalledWith(false);
  });

  it("explains that a password must be set before unlinking an OIDC-only account", async () => {
    const onLinkedChange = vi.fn();
    vi.stubGlobal(
      "fetch",
      routeFetch(() => jsonResponse(409, { error: { code: "password_required" } })),
    );
    render(<SignInMethods csrfToken="tok" linked onLinkedChange={onLinkedChange} />);

    fireEvent.click(await screen.findByRole("button", { name: "Unlink identity provider" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Set a password before removing the linked sign-in");
    expect(onLinkedChange).not.toHaveBeenCalled();
  });

  it("shows a success status and clears the flag after a link returns", async () => {
    window.history.replaceState(null, "", "/settings?oidc_linked=1");
    vi.stubGlobal("fetch", routeFetch(() => jsonResponse(404, {})));
    render(<SignInMethods csrfToken="tok" linked onLinkedChange={() => {}} />);

    expect(await screen.findByRole("status")).toHaveTextContent("Sign-in method linked to your account.");
    expect(window.location.search).toBe("");
  });

  it("maps a callback error from the settings URL", async () => {
    window.history.replaceState(null, "", "/settings?oidc_error=identity_in_use");
    vi.stubGlobal("fetch", routeFetch(() => jsonResponse(404, {})));
    render(<SignInMethods csrfToken="tok" linked={false} onLinkedChange={() => {}} />);

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "This identity provider account is already linked to another CallHarbor user.",
    );
  });
});

describe("SignInMethods with server-supplied codes", () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  // The unlink code comes from the server body. An inherited key must fall back to the
  // generic message, not render a function or an object.
  it.each(["constructor", "__proto__"])("shows the generic unlink message for the inherited code %s", async (code) => {
    vi.stubGlobal("fetch", routeFetch((path, init) => {
      if (path === "/api/oidc/identity" && init?.method === "DELETE") {
        return jsonResponse(400, { error: { code } });
      }
      return jsonResponse(404, {});
    }));
    render(<SignInMethods csrfToken="tok" linked onLinkedChange={() => {}} />);

    fireEvent.click(await screen.findByRole("button", { name: "Unlink identity provider" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("The sign-in method could not be removed. Try again.");
  });
});
