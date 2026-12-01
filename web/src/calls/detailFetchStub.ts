// Routes fetch by URL path for the call detail page. A handler returns a Response
// or throws. Unhandled paths fail the test loudly instead of returning empty data.

import { vi } from "vitest";

export type Handler = (url: URL) => Response | Promise<Response>;

/** A fixed response, or a handler that sees the request URL and may answer later. */
export type Routes = Record<string, Response | Handler>;

/** Stubs global fetch. Keys are path prefixes or exact paths; the longest matching key wins. */
export function stubRoutes(routes: Routes) {
  const keys = Object.keys(routes).sort((a, b) => b.length - a.length);
  const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
    const url = new URL(String(input), "http://localhost");
    const key = keys.find((candidate) => url.pathname === candidate || url.pathname.startsWith(`${candidate}/`));
    if (key === undefined) throw new Error(`unexpected request: ${url.pathname}`);
    const route = routes[key];
    if (route instanceof Response) return route.clone();
    return route(url);
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

/** Path + query of every request made so far, in order. */
export function requestedUrls(fetchMock: { mock: { calls: unknown[][] } }): string[] {
  return fetchMock.mock.calls.map(([input]) => {
    const url = new URL(String(input), "http://localhost");
    return `${url.pathname}${url.search}`;
  });
}
