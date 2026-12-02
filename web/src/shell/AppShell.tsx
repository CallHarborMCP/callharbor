import { useEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import { CallDetailView } from "../calls/CallDetailView";
import { CallsView } from "../calls/CallsView";
import { DashboardView } from "../dashboard/DashboardView";
import { AIProfileList } from "../identity/AIProfileList";
import { PrivacySettings } from "../identity/PrivacySettings";
import { TelephonyProfileSection } from "../identity/TelephonyProfileSection";
import { logout, type Session } from "../identity/session";
import { SignInMethods } from "../identity/SignInMethods";
import { AppearanceSettings } from "../design/AppearanceSettings";
import { ConnectedApps } from "../oauth/ConnectedApps";
import { AdminScreen, AdminSubnav } from "../admin/AdminAreas";
import { ADMIN_AREA_LABELS, ADMIN_RESTRICTED_MESSAGE } from "../admin/adminAreas";
import { navigate, redirectLocation } from "./navigation";
import { adminPath, callsPath, parseRoute, sectionPath, type AdminArea, type Route, type Section } from "./routes";

export interface AppShellProps {
  readonly session: Session;
  readonly onSignedOut: () => void;
}

interface NavItem {
  readonly section: Section;
  readonly label: string;
  readonly path: string;
}

const NAV_ITEMS: readonly NavItem[] = [
  { section: "dashboard", label: "Dashboard", path: sectionPath("dashboard") },
  { section: "calls", label: "Calls", path: callsPath() },
  { section: "profiles", label: "AI profiles", path: sectionPath("profiles") },
  { section: "apps", label: "Connected apps", path: sectionPath("apps") },
  { section: "settings", label: "Settings", path: sectionPath("settings") },
];

/** The single administration entry. It exists only for administrators; the areas are reached through the sub-navigation. */
const ADMIN_NAV_ITEM: NavItem = { section: "admin", label: "Administration", path: adminPath("users") };

const HEADINGS: Record<Exclude<Section, "admin">, string> = {
  dashboard: "Dashboard",
  calls: "Calls",
  users: "Users",
  profiles: "AI profiles",
  apps: "Connected apps",
  settings: "Settings",
};

interface Location {
  readonly route: Route;
  /** The query string without "?", for views that keep filters in the URL. */
  readonly search: string;
}

function readLocation(): Location {
  return { route: parseRoute(window.location.pathname), search: window.location.search.replace(/^\?/, "") };
}

/** The URL-driven location, kept in sync with popstate (back and forward). */
function useLocation(): Location {
  const [location, setLocation] = useState<Location>(readLocation);
  useEffect(() => {
    const onPop = () => setLocation(readLocation());
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, []);
  return location;
}

/** The admin area a route opens, or null for non-admin sections. `/users` is the legacy alias of the Users area. */
function adminAreaOf(route: Route): AdminArea | null {
  if (route.section === "admin") return route.area;
  if (route.section === "users") return "users";
  return null;
}

/** The one h1 for each view. The call detail view has its own title. */
function viewHeading(route: Route, isAdmin: boolean): string {
  if (route.section === "not-found") return "Page not found";
  if (route.section === "calls" && route.callId !== null) return "Call details";
  if (route.section === "admin" && route.callId !== null) return "Call details";
  const area = adminAreaOf(route);
  if (area !== null) return isAdmin ? ADMIN_AREA_LABELS[area] : "Administration";
  if (route.section === "admin") return "Administration";
  return HEADINGS[route.section];
}

/** A key that changes when the user moves to another view, not when a filter changes. */
function viewKey(route: Route): string {
  if (route.section === "calls" && route.callId !== null) return `calls/${route.callId}`;
  if (route.section === "admin" && route.callId !== null) return `admin/content/calls/${route.callId}`;
  const area = adminAreaOf(route);
  if (area !== null) return `admin/${area}`;
  return route.section;
}

export function AppShell({ session, onSignedOut }: AppShellProps) {
  const isAdmin = session.user.role === "admin";
  const { route, search } = useLocation();
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [oidcLinked, setOidcLinked] = useState(session.user.oidc_linked === true);
  const headingRef = useRef<HTMLHeadingElement>(null);
  const focusedKey = useRef(viewKey(route));

  // Move focus to the new view's heading when the view changes, so screen
  // readers announce the new context. The first render keeps normal focus.
  const key = viewKey(route);
  useEffect(() => {
    if (focusedKey.current === key) return;
    focusedKey.current = key;
    headingRef.current?.focus();
  }, [key]);

  // The legacy /users address becomes /admin/users in place, with no extra history entry.
  useEffect(() => {
    if (route.section === "users") redirectLocation(adminPath("users"));
  }, [route.section]);

  async function handleLogout() {
    setBusy(true);
    setError(null);
    try {
      await logout(session.csrf_token);
      onSignedOut();
    } catch {
      setError("Sign-out failed. Try again.");
      setBusy(false);
    }
  }

  // Admin entries exist only for administrators, so a user never sees or tabs to them.
  const activeArea = adminAreaOf(route);
  const activeSection: Section | null = route.section === "not-found" ? null : route.section;
  // Administration is current on every admin area, including the legacy /users alias.
  const navAdminCurrent = activeArea !== null;

  return (
    <div className="ch-shell">
      <aside className="ch-sidebar" aria-label="Primary">
        <div className="ch-brand">CallHarbor</div>
        <nav className="ch-nav" aria-label="Sections">
          <ul>
            {NAV_ITEMS.map((item) => (
              <li key={item.section}>
                <button
                  type="button"
                  aria-current={activeSection === item.section ? "page" : undefined}
                  onClick={() => navigate(item.path)}
                >
                  {item.label}
                </button>
              </li>
            ))}
            {/* Administrators only. A user never receives this item, so it cannot be tabbed to. */}
            {isAdmin ? (
              <li className="ch-nav-admin">
                <button
                  type="button"
                  aria-label="Administration"
                  aria-current={navAdminCurrent ? "page" : undefined}
                  onClick={() => navigate(ADMIN_NAV_ITEM.path)}
                >
                  <span className="ch-nav-full">Administration</span>
                  <span className="ch-nav-short" aria-hidden="true">Admin</span>
                </button>
              </li>
            ) : null}
          </ul>
        </nav>
      </aside>

      <main className="ch-main">
        <header className="ch-header">
          <p className="ch-muted">
            Signed in as {session.user.username} ({isAdmin ? "administrator" : "user"})
          </p>
          <button type="button" onClick={handleLogout} disabled={busy}>
            {busy ? "Signing out..." : "Sign out"}
          </button>
          {error ? <p role="alert" className="ch-alert">{error}</p> : null}
        </header>

        <ViewFrame
          heading={viewHeading(route, isAdmin)}
          headingRef={headingRef}
          before={activeArea !== null && isAdmin ? <AdminSubnav current={activeArea} /> : null}
        >
          {activeArea !== null && !isAdmin ? <p>{ADMIN_RESTRICTED_MESSAGE}</p> : null}
          {activeArea !== null && isAdmin ? (
            <AdminScreen
              area={activeArea}
              csrfToken={session.csrf_token}
              currentUserId={session.user.id}
              search={search}
              callId={route.section === "admin" ? route.callId : null}
            />
          ) : null}
          {route.section === "profiles" ? (
            <>
              <AIProfileList csrfToken={session.csrf_token} />
              <TelephonyProfileSection csrfToken={session.csrf_token} />
            </>
          ) : null}
          {route.section === "apps" ? <ConnectedApps csrfToken={session.csrf_token} /> : null}
          {route.section === "settings" ? (
            <>
              <AppearanceSettings />
              <PrivacySettings csrfToken={session.csrf_token} />
              <SignInMethods csrfToken={session.csrf_token} linked={oidcLinked} onLinkedChange={setOidcLinked} />
            </>
          ) : null}
          {route.section === "dashboard" ? <DashboardView /> : null}
          {route.section === "calls" && route.callId === null ? (
            // Keyed by the query so back/forward between filtered lists remounts with the restored filters.
            <CallsView key={search} search={search} />
          ) : null}
          {route.section === "calls" && route.callId !== null ? (
            <CallDetailView key={route.callId} callId={route.callId} />
          ) : null}
          {route.section === "not-found" ? <p className="ch-muted">There is nothing at this address.</p> : null}
        </ViewFrame>
      </main>
    </div>
  );
}

/** The view frame. `before` renders above the h1 in tab order, for the admin sub-navigation. */
function ViewFrame({
  heading,
  headingRef,
  before,
  children,
}: {
  readonly heading: string;
  readonly headingRef: RefObject<HTMLHeadingElement | null>;
  readonly before?: ReactNode;
  readonly children: ReactNode;
}) {
  return (
    <>
      {before ?? null}
      <h1 ref={headingRef} tabIndex={-1}>
        {heading}
      </h1>
      {children}
    </>
  );
}
