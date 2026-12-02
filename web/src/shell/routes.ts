// URL routing for the signed-in shell. Pure functions only, so the mapping
// from URL to section can be unit tested without rendering anything.

/** The administration areas, each at /admin/{area}. "users" also has the legacy alias /users. */
export const ADMIN_AREAS = ["users", "policies", "sharing", "audit", "diagnostics", "content"] as const;
export type AdminArea = (typeof ADMIN_AREAS)[number];

export type Section = "dashboard" | "calls" | "users" | "profiles" | "apps" | "settings" | "admin";

export type Route =
  | { readonly section: "dashboard" }
  | { readonly section: "calls"; readonly callId: null }
  | { readonly section: "calls"; readonly callId: string }
  | { readonly section: "users" }
  | { readonly section: "profiles" }
  | { readonly section: "apps" }
  | { readonly section: "settings" }
  | { readonly section: "admin"; readonly area: AdminArea; readonly callId: null }
  | { readonly section: "admin"; readonly area: "content"; readonly callId: string }
  | { readonly section: "not-found" };

const PATHS: Record<Exclude<Section, "calls" | "admin">, string> = {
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
  const admin = /^\/admin\/([^/]+)$/.exec(path);
  if (admin && isAdminArea(admin[1])) return { section: "admin", area: admin[1], callId: null };
  const adminCall = /^\/admin\/content\/calls\/([^/]+)$/.exec(path);
  if (adminCall) {
    const id = decodeSegment(adminCall[1]);
    if (id !== null && id !== "") return { section: "admin", area: "content", callId: id };
  }
  const detail = /^\/calls\/([^/]+)$/.exec(path);
  if (detail) {
    const id = decodeSegment(detail[1]);
    if (id !== null && id !== "") return { section: "calls", callId: id };
  }
  return { section: "not-found" };
}

/** The path for a top-level section. Calls and admin have their own builders. */
export function sectionPath(section: Exclude<Section, "calls" | "admin">): string {
  return PATHS[section];
}

/** The path for one administration area. */
export function adminPath(area: AdminArea): string {
  return `/admin/${area}`;
}

function isAdminArea(value: string): value is AdminArea {
  return (ADMIN_AREAS as readonly string[]).includes(value);
}

/** The calls list path, with an optional query string for the active filters. */
export function callsPath(query = ""): string {
  return query === "" ? "/calls" : `/calls?${query}`;
}

/** The detail path for one call. The id is encoded so it stays one path segment. */
export function callDetailPath(callId: string): string {
  return `/calls/${encodeURIComponent(callId)}`;
}

/** The administrator's view of one call's content. The reason is never part of this path (D3). */
export function adminCallPath(callId: string): string {
  return `/admin/content/calls/${encodeURIComponent(callId)}`;
}

function decodeSegment(segment: string): string | null {
  try {
    return decodeURIComponent(segment);
  } catch {
    return null;
  }
}
