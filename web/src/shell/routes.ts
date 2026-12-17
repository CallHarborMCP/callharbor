// URL routing for the signed-in shell. Pure functions only, so the mapping
// from URL to section can be unit tested without rendering anything.

/** The administration areas, each at /admin/{area}. "users" also has the legacy alias /users. */
export const ADMIN_AREAS = ["users", "policies", "sharing", "audit", "diagnostics", "content"] as const;
export type AdminArea = (typeof ADMIN_AREAS)[number];

/** The settings pages. "appearance" is the settings root at /settings; the others have their own address. */
export type SettingsPage = "appearance" | "recording" | "sign-in";
const SETTINGS_SUBPAGES = ["recording", "sign-in"] as const satisfies readonly SettingsPage[];

export type Section = "dashboard" | "calls" | "users" | "profiles" | "apps" | "settings" | "admin";

export type Route =
  | { readonly section: "dashboard" }
  | { readonly section: "calls"; readonly callId: null }
  | { readonly section: "calls"; readonly callId: string }
  | { readonly section: "users" }
  | { readonly section: "profiles" }
  | { readonly section: "apps" }
  | { readonly section: "settings"; readonly page: SettingsPage }
  | { readonly section: "admin"; readonly area: AdminArea; readonly callId: null }
  | { readonly section: "admin"; readonly area: "content"; readonly callId: string }
  | { readonly section: "not-found" };

const PATHS: Record<Exclude<Section, "calls" | "admin" | "settings">, string> = {
  dashboard: "/",
  users: "/users",
  profiles: "/profiles",
  apps: "/apps",
};

/** Parses a pathname into a route. Unknown paths are "not-found", never a redirect. */
export function parseRoute(pathname: string): Route {
  const path = pathname.length > 1 && pathname.endsWith("/") ? pathname.slice(0, -1) : pathname;
  if (path === "/") return { section: "dashboard" };
  if (path === "/calls") return { section: "calls", callId: null };
  if (path === "/users") return { section: "users" };
  if (path === "/profiles") return { section: "profiles" };
  if (path === "/apps") return { section: "apps" };
  if (path === "/settings") return { section: "settings", page: "appearance" };
  const settings = /^\/settings\/([^/]+)$/.exec(path);
  const settingsPage = settings?.[1];
  if (settingsPage !== undefined && isSettingsSubpage(settingsPage)) return { section: "settings", page: settingsPage };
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

/** The path for a top-level section. Calls, admin and settings have their own builders. */
export function sectionPath(section: Exclude<Section, "calls" | "admin" | "settings">): string {
  return PATHS[section];
}

/** The path for one settings sub-page. Appearance is the settings root. */
export function settingsPath(page: SettingsPage): string {
  return page === "appearance" ? "/settings" : `/settings/${page}`;
}

function isSettingsSubpage(value: string): value is (typeof SETTINGS_SUBPAGES)[number] {
  return (SETTINGS_SUBPAGES as readonly string[]).includes(value);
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
