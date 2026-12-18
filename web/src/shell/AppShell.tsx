import { useEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import { CallDetailView } from "../calls/CallDetailView";
import { CallsView } from "../calls/CallsView";
import { DashboardView } from "../dashboard/DashboardView";
import { AIProfileList } from "../identity/AIProfileList";
import { ChatGPTConnection } from "../identity/ChatGPTConnection";
import { PrivacySettings } from "../identity/PrivacySettings";
import { TelephonyProfileSection } from "../identity/TelephonyProfileSection";
import { logout, type Session } from "../identity/session";
import { SignInMethods } from "../identity/SignInMethods";
import { AppearanceSettings } from "../design/AppearanceSettings";
import { ConnectedApps } from "../oauth/ConnectedApps";
import { AdminScreen, AdminSubnav } from "../admin/AdminAreas";
import { ADMIN_AREA_LABELS, ADMIN_RESTRICTED_MESSAGE } from "../admin/adminAreas";
import { AppLink } from "./AppLink";
import { navigate, redirectLocation } from "./navigation";
import { PHONE_QUERY, useMediaQuery } from "./useMediaQuery";
import {
  adminPath,
  callsPath,
  parseRoute,
  sectionPath,
  settingsPath,
  type AdminArea,
  type Route,
  type SettingsPage,
  type Section,
} from "./routes";

export interface AppShellProps {
  readonly session: Session;
  readonly onSignedOut: () => void;
}

interface NavItem {
  readonly section: Section;
  readonly label: string;
  readonly path: string;
}

interface NavGroup {
  readonly id: string;
  readonly label: string;
  readonly items: readonly NavItem[];
}

/** The sidebar on desktop, and the Menu panel on phones and tablets. */
const NAV_GROUPS: readonly NavGroup[] = [
  {
    id: "calls",
    label: "Calls",
    items: [
      { section: "dashboard", label: "Dashboard", path: sectionPath("dashboard") },
      { section: "calls", label: "Calls", path: callsPath() },
    ],
  },
  {
    id: "configuration",
    label: "Configuration",
    items: [
      { section: "profiles", label: "AI profiles", path: sectionPath("profiles") },
      { section: "apps", label: "Connected apps", path: sectionPath("apps") },
      { section: "settings", label: "Settings", path: settingsPath("appearance") },
    ],
  },
];

/** Administrators only. A user never receives this group, so it cannot be tabbed to. The areas are reached through the sub-navigation. */
const ADMIN_GROUP: NavGroup = {
  id: "administration",
  label: "Administration",
  items: [{ section: "admin", label: "Administration", path: adminPath("users") }],
};

/** The settings sub-pages, in the order of their sub-navigation. */
const SETTINGS_LINKS: readonly { readonly page: SettingsPage; readonly label: string }[] = [
  { page: "appearance", label: "Appearance" },
  { page: "recording", label: "Recording and retention" },
  { page: "sign-in", label: "Sign-in methods" },
];

/** The id of the phone Menu panel, referenced by the Menu button's aria-controls. */
const MENU_PANEL_ID = "primary-navigation";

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

/**
 * The one h1 for each view. Every admin address is checked before the call detail title, so a
 * non-administrator on /admin/content/calls/{id} sees the Administration heading and the restricted
 * message, not a call they may not open. Settings keeps "Settings" and names the page in its sub-navigation.
 */
function viewHeading(route: Route, isAdmin: boolean): string {
  if (route.section === "not-found") return "Page not found";
  if (route.section === "admin") {
    if (!isAdmin) return "Administration";
    if (route.callId !== null) return "Call details";
    return ADMIN_AREA_LABELS[route.area];
  }
  if (route.section === "users") return isAdmin ? ADMIN_AREA_LABELS.users : "Administration";
  if (route.section === "calls" && route.callId !== null) return "Call details";
  return HEADINGS[route.section];
}

/** A key that changes when the user moves to another view, not when a filter changes. */
function viewKey(route: Route): string {
  if (route.section === "calls" && route.callId !== null) return `calls/${route.callId}`;
  if (route.section === "admin" && route.callId !== null) return `admin/content/calls/${route.callId}`;
  if (route.section === "settings") return `settings/${route.page}`;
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
  const [menuOpen, setMenuOpen] = useState(false);
  const headingRef = useRef<HTMLHeadingElement>(null);
  const menuButtonRef = useRef<HTMLButtonElement>(null);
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

  // The OIDC callback returns to /settings with a result flag. Sign-in methods live at
  // /settings/sign-in, so the flag moves there in place, keeping its query for that page to read.
  const oidcFlagOnSettingsRoot =
    route.section === "settings" && route.page === "appearance" && /(^|&)oidc_(linked|error)=/.test(search);
  useEffect(() => {
    if (oidcFlagOnSettingsRoot) redirectLocation(`${settingsPath("sign-in")}?${search}`);
  }, [oidcFlagOnSettingsRoot, search]);

  // The Menu is a phone disclosure. It closes when the view changes (back, forward or a link), and when
  // the viewport becomes desktop, where the sidebar is always open and the Menu button is hidden.
  // A closed Menu holds no Escape listener.
  const phone = useMediaQuery(PHONE_QUERY);
  const menuIsOpen = menuOpen && phone;
  // Reset during render, when the route or the viewport differs from the last render, so the Menu closes
  // without an effect that sets state.
  const [menuScope, setMenuScope] = useState({ route, phone });
  if (menuScope.route !== route || menuScope.phone !== phone) {
    setMenuScope({ route, phone });
    setMenuOpen(false);
  }

  // While the phone Menu is open, Escape closes it and returns focus to the Menu button. An Escape that a
  // focused control already handled (for example a modal's Cancel) is left alone.
  useEffect(() => {
    if (!menuIsOpen) return;
    function onKeyDown(event: KeyboardEvent) {
      if (event.key !== "Escape" || event.defaultPrevented) return;
      setMenuOpen(false);
      menuButtonRef.current?.focus();
    }
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [menuIsOpen]);

  // The open phone Menu is a fixed panel over the page, so focus that moves past its last control (into
  // <main>, say) would sit under the panel where it cannot be seen. Focus leaving the panel and its Menu
  // button closes the Menu and leaves focus where it is.
  useEffect(() => {
    if (!menuIsOpen) return;
    function onFocusIn(event: FocusEvent) {
      const target = event.target;
      if (!(target instanceof Node)) return;
      const panel = document.getElementById(MENU_PANEL_ID);
      if (panel?.contains(target) || menuButtonRef.current?.contains(target)) return;
      setMenuOpen(false);
    }
    document.addEventListener("focusin", onFocusIn);
    return () => document.removeEventListener("focusin", onFocusIn);
  }, [menuIsOpen]);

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

  /**
   * Chooses a destination from the sidebar or the phone Menu. When the Menu is open it hides the
   * chosen button, so focus moves to the Menu button first. A view change then moves focus to its h1.
   * Called only from a click handler, so the ref is read outside render.
   */
  function selectDestination(path: string) {
    if (menuOpen) {
      menuButtonRef.current?.focus();
      setMenuOpen(false);
    }
    navigate(path);
  }

  /** The click handler for one destination. Passed as a function so the ref is read only when clicked. */
  const onDestinationClick = (path: string) => () => selectDestination(path);

  const activeArea = adminAreaOf(route);
  const settingsPage = route.section === "settings" ? route.page : null;
  const activeSection: Section | null = route.section === "not-found" ? null : route.section;
  // Administration is current on every admin area, including the legacy /users alias.
  const isCurrent = (item: NavItem) => (item.section === "admin" ? activeArea !== null : activeSection === item.section);

  function renderGroup(group: NavGroup) {
    const labelId = `ch-nav-${group.id}`;
    // The administration group has one item, also called "Administration". A group heading or a group
    // name would announce the same word twice, so that group is a plain list with no heading and no name.
    if (group.id === ADMIN_GROUP.id) {
      return (
        <div key={group.id} className="ch-nav-group">
          <ul>{group.items.map(renderItem)}</ul>
        </div>
      );
    }
    return (
      <div key={group.id} className="ch-nav-group" role="group" aria-labelledby={labelId}>
        <p id={labelId} className="ch-nav-group-label">
          {group.label}
        </p>
        <ul>{group.items.map(renderItem)}</ul>
      </div>
    );
  }

  function renderItem(item: NavItem) {
    return (
      <li key={item.section}>
        <button
          type="button"
          aria-current={isCurrent(item) ? "page" : undefined}
          onClick={onDestinationClick(item.path)}
        >
          {item.label}
        </button>
      </li>
    );
  }

  const subnav =
    activeArea !== null && isAdmin ? (
      <AdminSubnav current={activeArea} />
    ) : settingsPage !== null ? (
      <SettingsSubnav current={settingsPage} />
    ) : null;

  return (
    <div className="ch-shell">
      <header className="ch-topbar">
        <span className="ch-brand">CallHarbor</span>
        <button
          ref={menuButtonRef}
          type="button"
          aria-expanded={menuIsOpen}
          aria-controls={MENU_PANEL_ID}
          onClick={() => setMenuOpen((open) => !open)}
        >
          Menu
        </button>
      </header>

      {/* Unnamed on purpose: the Sections navigation inside is the one labelled landmark here. */}
      {/* The outer aside is the grid track: its surface and border run the full height of the shell. The inner
          column is the part that stays in view on desktop and scrolls itself when it is taller than the viewport. */}
      <aside id={MENU_PANEL_ID} className="ch-sidebar" data-open={menuIsOpen ? "true" : "false"}>
        <div className="ch-sidebar-inner">
          <div className="ch-brand">CallHarbor</div>
          <nav className="ch-nav" aria-label="Sections">
            {NAV_GROUPS.map(renderGroup)}
            {/* Administrators only. A user never receives this group, so it cannot be tabbed to. */}
            {isAdmin ? renderGroup(ADMIN_GROUP) : null}
          </nav>
          <div className="ch-account">
            <p className="ch-muted">
              Signed in as {session.user.username} ({isAdmin ? "administrator" : "user"})
            </p>
            <button type="button" onClick={handleLogout} disabled={busy}>
              {busy ? "Signing out..." : "Sign out"}
            </button>
            {error ? <p role="alert" className="ch-alert">{error}</p> : null}
          </div>
        </div>
      </aside>

      <main className="ch-main">
        <ViewFrame heading={viewHeading(route, isAdmin)} headingRef={headingRef} before={subnav}>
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
              <ChatGPTConnection csrfToken={session.csrf_token} />
              <AIProfileList csrfToken={session.csrf_token} />
              <TelephonyProfileSection csrfToken={session.csrf_token} />
            </>
          ) : null}
          {route.section === "apps" ? <ConnectedApps csrfToken={session.csrf_token} /> : null}
          {settingsPage === "appearance" ? <AppearanceSettings /> : null}
          {settingsPage === "recording" ? <PrivacySettings csrfToken={session.csrf_token} /> : null}
          {settingsPage === "sign-in" ? (
            <SignInMethods csrfToken={session.csrf_token} linked={oidcLinked} onLinkedChange={setOidcLinked} />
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

/** The settings sub-navigation. It uses the same pattern as the administration sub-navigation. */
function SettingsSubnav({ current }: { readonly current: SettingsPage }) {
  return (
    <nav aria-label="Settings sections" className="ch-subnav">
      {SETTINGS_LINKS.map((link) => (
        <AppLink key={link.page} href={settingsPath(link.page)} aria-current={link.page === current ? "page" : undefined}>
          {link.label}
        </AppLink>
      ))}
    </nav>
  );
}

/** The view frame. `before` renders above the h1 in tab order, for the sub-navigation. */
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
