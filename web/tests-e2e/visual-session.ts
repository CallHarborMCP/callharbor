import { expect, type Page } from "@playwright/test";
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

/** Signs the visual user in through the real sign-in form. */
export async function signInAsVisualUser(page: Page) {
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "Sign in to CallHarbor" })).toBeVisible();
  await page.getByLabel("Username").fill(VISUAL_USER);
  await page.getByLabel("Password").fill(visualPassword("user"));
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(page.getByText(`Signed in as ${VISUAL_USER} (user)`)).toBeVisible();
}

/**
 * Stores the appearance for the signed-in user through PUT /api/preferences/appearance,
 * with the CSRF token from the session, then reloads so the app applies it. The
 * request shares the page's cookies, so it is the same user the page is.
 */
export async function applyAppearance(page: Page, appearance: Appearance) {
  const session = await page.request.get("/api/session");
  expect(session.status(), "read session").toBe(200);
  const { csrf_token } = (await session.json()) as { csrf_token: string };
  const saved = await page.request.put("/api/preferences/appearance", {
    headers: { "X-CSRF-Token": csrf_token },
    data: appearance,
  });
  expect(saved.status(), "save appearance").toBe(200);
  await page.reload();
  await expect(page.getByText(`Signed in as ${VISUAL_USER} (user)`)).toBeVisible();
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
  await page.getByRole("button", { name: "Dashboard", exact: true }).click();
  await expect(page.getByRole("heading", { level: 1, name: "Dashboard" })).toBeVisible();
  const window = page.getByRole("group", { name: "Time window" });
  await window.getByRole("button", { name: "All time", exact: true }).click();
  await expect(window.getByRole("button", { name: "All time", exact: true })).toHaveAttribute("aria-pressed", "true");
}

/** Opens the Calls screen and waits until its first row is in the document. */
export async function openCalls(page: Page) {
  await page.getByRole("button", { name: "Calls", exact: true }).click();
  await expect(page.getByRole("heading", { level: 1, name: "Calls" })).toBeVisible();
  await expect(page.locator(".ch-row-link, .ch-card-link").first()).toBeAttached();
}
