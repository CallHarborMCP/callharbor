// URL routing for the signed-in shell. Pure functions only, so the mapping
// from URL to section can be unit tested without rendering anything.

export type Section = "dashboard" | "calls" | "users" | "profiles" | "apps" | "settings";

export type Route =
  | { readonly section: "dashboard" }
  | { readonly section: "calls"; readonly callId: null }
  | { readonly section: "calls"; readonly callId: string }
  | { readonly section: "users" }
  | { readonly section: "profiles" }
  | { readonly section: "apps" }
  | { readonly section: "settings" }
  | { readonly section: "not-found" };

const PATHS: Record<Exclude<Section, "calls">, string> = {
  dashboard: "/",
  users: "/users",
  profiles: "/profiles",
  apps: "/apps",
  settings: "/settings",
};

/** Parses a pathname into a route. Unknown paths are "not-found", never a redirect. */
export function parseRoute(pathname: string): Route {
  const path = pathname.length > 1 && pathname.endsWith("/") ? pathname.slice(0, -1) : pathname;
  if (path === "/") return { section: "dashboard" };
  if (path === "/calls") return { section: "calls", callId: null };
  if (path === "/users") return { section: "users" };
  if (path === "/profiles") return { section: "profiles" };
  if (path === "/apps") return { section: "apps" };
  if (path === "/settings") return { section: "settings" };
  const detail = /^\/calls\/([^/]+)$/.exec(path);
  if (detail) {
    const id = decodeSegment(detail[1]);
    if (id !== null && id !== "") return { section: "calls", callId: id };
  }
  return { section: "not-found" };
}

/** The path for a top-level section. Calls has its own builders because of its query and detail forms. */
export function sectionPath(section: Exclude<Section, "calls">): string {
  return PATHS[section];
}

/** The calls list path, with an optional query string for the active filters. */
export function callsPath(query = ""): string {
  return query === "" ? "/calls" : `/calls?${query}`;
}

/** The detail path for one call. The id is encoded so it stays one path segment. */
export function callDetailPath(callId: string): string {
  return `/calls/${encodeURIComponent(callId)}`;
}

function decodeSegment(segment: string): string | null {
  try {
    return decodeURIComponent(segment);
  } catch {
    return null;
  }
}
