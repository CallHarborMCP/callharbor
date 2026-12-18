import { expect, type Locator, type Page } from "@playwright/test";
import { VISUAL_USER, visualPassword } from "./visual-fixture";

// Sign-in and appearance helpers for the visual projects. Appearance is stored per
// user on the server, so every capture sets its own appearance through the real API
// before the screenshot. Without that, one test's preset would change the next test's
// image, and the order of tests would decide the baselines.

export interface Appearance {
  readonly theme: "system" | "light" | "dark";
  readonly preset: "console" | "harbor";
  readonly accent: "blue" | "teal" | "violet" | "green";
  readonly density: "comfortable" | "compact";
}

export const LIGHT: Appearance = { theme: "light", preset: "console", accent: "blue", density: "comfortable" };
export const DARK: Appearance = { ...LIGHT, theme: "dark" };

/**
 * Signs in through the real sign-in form, as any user, and waits for the shell to show who is signed
 * in. origin is the server's address, and the default is the page's own server.
 */
export async function signIn(page: Page, username: string, password: string, role: "user" | "administrator", origin = "") {
  await page.goto(`${origin}/`);
  await expect(page.getByRole("heading", { name: "Sign in to CallHarbor" })).toBeVisible();
  await page.getByLabel("Username").fill(username);
  await page.getByLabel("Password", { exact: true }).fill(password);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expectSignedInAs(page, `${username} (${role})`);
}

/** Signs the visual user in through the real sign-in form. */
export async function signInAsVisualUser(page: Page) {
  await signIn(page, VISUAL_USER, visualPassword("user"), "user");
}

/**
 * Waits for the account text. At phone width the account block is inside the closed Menu panel, so
 * the text is attached to the page but not visible. The check is therefore on attachment, not visibility.
 */
export async function expectSignedInAs(page: Page, who: string) {
  await expect(page.getByText(`Signed in as ${who}`)).toBeAttached();
}

/** The phone Menu button. It exists only at phone and tablet widths. */
export function menuButton(page: Page): Locator {
  return page.getByRole("button", { name: "Menu", exact: true });
}

/**
 * Opens the phone Menu when it is closed. At desktop widths the Menu button is hidden and the
 * sidebar is always open, so this does nothing there.
 */
export async function openMenuIfPhone(page: Page) {
  const menu = menuButton(page);
  if (!(await menu.isVisible())) return;
  if ((await menu.getAttribute("aria-expanded")) !== "true") await menu.click();
}

/** Chooses a sidebar destination by its name, opening the phone Menu first when it is needed. */
export async function chooseNav(page: Page, name: string) {
  await openMenuIfPhone(page);
  await page.getByRole("navigation", { name: "Sections", exact: true }).getByRole("button", { name, exact: true }).click();
}

/**
 * Stores the appearance for the signed-in user through PUT /api/preferences/appearance,
 * with the CSRF token from the session, then reloads so the app applies it and waits for
 * signedInText, the page's "Signed in as" line. The request shares the page's cookies, so it
 * is the same user the page is.
 */
export async function applyAppearance(page: Page, appearance: Appearance, signedInText: string) {
  const session = await page.request.get("/api/session");
  expect(session.status(), "read session").toBe(200);
  const { csrf_token } = (await session.json()) as { csrf_token: string };
  const saved = await page.request.put("/api/preferences/appearance", {
    headers: { "X-CSRF-Token": csrf_token },
    data: appearance,
  });
  expect(saved.status(), "save appearance").toBe(200);
  await page.reload();
  await expect(page.getByText(signedInText)).toBeAttached();
}

/**
 * Sets the signed-in user's recording preference through PUT /api/preferences/recording, with the
 * CSRF token from the session. Turning it on sends acknowledged=true, the same confirmation the
 * consent dialog sends, so a test can restore the seeded state without opening the dialog. The
 * request writes a recording.preference_changed audit event at the live clock, which the audit
 * capture's seed-clock window excludes.
 */
export async function setRecording(page: Page, enabled: boolean) {
  const session = await page.request.get("/api/session");
  expect(session.status(), "read session").toBe(200);
  const { csrf_token } = (await session.json()) as { csrf_token: string };
  const saved = await page.request.put("/api/preferences/recording", {
    headers: { "X-CSRF-Token": csrf_token },
    data: { enabled, acknowledged: enabled },
  });
  expect(saved.status(), `set recording ${enabled ? "on" : "off"}`).toBe(200);
}

/**
 * Makes recording on for the signed-in user, the state the seeder leaves. Every capture that shows
 * the recording preference calls this first, so its image does not depend on an earlier test.
 */
export async function ensureRecordingOn(page: Page) {
  const current = await page.request.get("/api/preferences/recording");
  expect(current.status(), "read recording preference").toBe(200);
  if (((await current.json()) as { enabled: boolean }).enabled) return;
  await setRecording(page, true);
}

/**
 * Opens the dashboard on the All time window. The baselines never use "Last 7 days":
 * that window is computed from the live server clock, so its rows drift.
 */
export async function openDashboardAllTime(page: Page) {
  await chooseNav(page, "Dashboard");
  await expect(page.getByRole("heading", { level: 1, name: "Dashboard" })).toBeVisible();
  const window = page.getByRole("group", { name: "Time window" });
  await window.getByRole("button", { name: "All time", exact: true }).click();
  await expect(window.getByRole("button", { name: "All time", exact: true })).toHaveAttribute("aria-pressed", "true");
}

/** Opens the Calls screen and waits until its first row is in the document. */
export async function openCalls(page: Page) {
  await chooseNav(page, "Calls");
  await expect(page.getByRole("heading", { level: 1, name: "Calls" })).toBeVisible();
  await expect(page.locator(".ch-row-link, .ch-card-link").first()).toBeAttached();
}

/** Opens one administration area from the Administration navigation. */
export async function openAdminArea(page: Page, label: string) {
  await chooseNav(page, "Administration");
  await page.getByRole("navigation", { name: "Administration sections" }).getByRole("link", { name: label, exact: true }).click();
  await expect(page.getByRole("heading", { level: 1, name: label })).toBeVisible();
}

/**
 * Sets the viewport, signs the visual user in, and applies the appearance on the real server. Returns
 * the viewport size it was given, which captureChecked takes.
 */
export async function openAt(page: Page, size: { width: number; height: number }, appearance: Appearance) {
  await page.setViewportSize(size);
  await signInAsVisualUser(page);
  await applyAppearance(page, appearance, `Signed in as ${VISUAL_USER} (user)`);
  return size;
}
