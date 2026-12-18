import { randomBytes } from "node:crypto";
import { expect, test, type APIRequestContext, type Locator, type Page } from "@playwright/test";
import {
  expectNoHorizontalScroll,
  expectNoSeriousA11y,
  openSettingsSettled,
  waitForRecordingSettled,
} from "./visual-helpers";
import { ROOT_USERNAME, VISUAL_USER, readManifest, visualPassword } from "./visual-fixture";
import {
  LIGHT,
  applyAppearance,
  ensureRecordingOn,
  expectSignedInAs,
  menuButton,
  openAdminArea,
  openCalls,
  openMenuIfPhone,
  setRecording,
  signIn,
  signInAsVisualUser,
} from "./visual-session";

// Functional checks on the visual server that the screenshots cannot show:
// cross-device appearance, English-only output under a Czech locale and time zone,
// keyboard-only use with visible focus, and touch navigation with target sizes.
//
// They run in the functional-gaps project on local Chromium, not the pinned browser
// container, so quick verification runs them too. Each test uses its own browser
// context, so nothing it sets leaks to another test.

const WIDTH_PHONE = { width: 390, height: 844 };
const WIDTH_DESKTOP = { width: 1440, height: 900 };

/** The minimum touch target size, in CSS pixels, from WCAG 2.5.5 (AAA) and the design system. */
const MIN_TARGET = 44;

/** Tab presses allowed before a keyboard target must be reached. The test fails instead of looping. */
const MAX_TAB_PRESSES = 80;

/** The appearance a user has before saving any preference, from DefaultAppearance on the server. */
const DEFAULT_APPEARANCE = { theme: "system", preset: "console", accent: "blue", density: "comfortable" };

/** Accessible names that would offer a language or locale choice. */
const NON_ENGLISH_NAME = /language|locale|jazyk|čeština/i;

/** Control roles checked for a language or locale choice. The "Language" fact is a dt/dd, not a control. */
const CONTROL_ROLES = ["combobox", "listbox", "radio", "button", "link", "menuitem", "option"] as const;

const CZECH_MONTHS = /\b(ledna|února|března|dubna|května|června|července|srpna|září|října|listopadu|prosince)\b/;
const CZECH_DAYS = /\b(pondělí|úterý|středa|čtvrtek|pátek|sobota|neděle)\b/;

const ADMIN_AREAS = ["Users", "Policies", "Audit log", "Diagnostics"] as const;

/**
 * Controls checked for size on a phone: navigation, buttons, and form fields. There are
 * no exclusions. Inline text links inside running prose are not in this list, because
 * WCAG 2.5.8 exempts targets in a sentence; none of the checked screens need an exception.
 */
// The recording switch is a label (.ch-switch, 44px tall) around a visually drawn 44x24 checkbox. Its tap
// target is the label, so the label is measured and the checkbox inside it is skipped (see expectTouchTargets).
const TOUCH_TARGETS =
  "nav[aria-label='Sections'] button:visible, main button:visible, main a:visible, main label.ch-switch:visible, main input:visible, main select:visible, main textarea:visible";

async function readAppearanceAsUser(page: Page) {
  const response = await page.request.get("/api/preferences/appearance");
  expect(response.status(), "read appearance").toBe(200);
  return (await response.json()) as { theme: string; preset: string; accent: string; density: string };
}

/**
 * Creates a second, ordinary user through the admin API, with a per-run name and a
 * password derived from the run's master key. The administrator signs in on the
 * request context only, so no browser context is affected.
 */
async function createPeerUser(request: APIRequestContext) {
  const username = `peer-${randomBytes(5).toString("hex")}`;
  // Random per run, held in memory only: it is never written to disk or to a command line.
  const password = `peer-${randomBytes(24).toString("base64url")}`;
  const session = await request.post("/api/session", {
    data: { username: ROOT_USERNAME, password: visualPassword("root") },
  });
  expect(session.status(), "administrator sign-in for the peer user").toBe(200);
  const { csrf_token } = (await session.json()) as { csrf_token: string };
  const created = await request.post("/api/users", {
    headers: { "X-CSRF-Token": csrf_token },
    data: { username, password, role: "user" },
  });
  expect(created.status(), `create ${username}`).toBe(201);
  return { username, password };
}

/**
 * The sidebar button with this name. At phone width the sidebar is the Menu panel, which must be open
 * before its buttons can be used, so this opens it first. Use the locator only after that.
 */
function navButton(page: Page, name: string): Locator {
  return page.getByRole("navigation", { name: "Sections", exact: true }).getByRole("button", { name, exact: true });
}


/**
 * Presses Tab until the target is the focused element. It never calls focus() on the
 * target. The loop is capped, so a target that cannot be reached fails the test.
 */
async function tabTo(page: Page, target: Locator, label: string) {
  await moveFocusTo(page, target, label, "Tab");
}

/** Moves focus backwards with Shift+Tab until the target is focused. Reverse focus is checked separately. */
async function shiftTabTo(page: Page, target: Locator, label: string) {
  await moveFocusTo(page, target, label, "Shift+Tab");
}

async function moveFocusTo(page: Page, target: Locator, label: string, key: "Tab" | "Shift+Tab") {
  for (let presses = 0; presses < MAX_TAB_PRESSES; presses += 1) {
    if ((await target.count()) > 0 && (await target.evaluate((el) => el === document.activeElement))) return;
    await page.keyboard.press(key);
  }
  throw new Error(`${label} was not reached with ${key} in ${MAX_TAB_PRESSES} presses`);
}

/**
 * Fails if the page is not English: html lang must be en, no control may name a
 * language or locale choice, and the body must not show Czech month or day names.
 */
async function expectEnglishOnly(page: Page) {
  await expect(page.locator("html")).toHaveAttribute("lang", "en");
  for (const role of CONTROL_ROLES) {
    const matches = await page.getByRole(role, { name: NON_ENGLISH_NAME }).count();
    expect(matches, `${role} controls naming a language or locale`).toBe(0);
  }
  const text = await page.locator("body").innerText();
  expect(text, "no Czech month names").not.toMatch(CZECH_MONTHS);
  expect(text, "no Czech day names").not.toMatch(CZECH_DAYS);
}

/**
 * Fails for any visible control under the touch target size. The list is returned in
 * full, so one failure names every undersized control at once.
 */
async function expectTouchTargets(page: Page, screen: string) {
  const targets = page.locator(TOUCH_TARGETS);
  const count = await targets.count();
  expect(count, `touch targets on ${screen}`).toBeGreaterThan(0);

  const undersized: string[] = [];
  for (let i = 0; i < count; i += 1) {
    const target = targets.nth(i);
    // A checkbox inside a switch label is covered by the label's own 44px measurement.
    if (await target.evaluate((el) => el.tagName === "INPUT" && el.closest("label.ch-switch") !== null)) continue;
    const box = await target.boundingBox();
    if (!box) continue;
    if (box.width < MIN_TARGET || box.height < MIN_TARGET) {
      const label = (await target.innerText().catch(() => "")).trim() || (await target.getAttribute("aria-label")) || `#${i}`;
      undersized.push(`${label} ${Math.round(box.width)}x${Math.round(box.height)}`);
    }
  }
  expect(undersized, `controls smaller than 44x44 on ${screen}`).toEqual([]);
}

test.describe("cross-device appearance on the real server", () => {
  test("a theme saved on a desktop reaches the same user's phone, and another user keeps the defaults", async ({ browser, request }) => {
    const peer = await createPeerUser(request);
    // The phone is a touch device with its own empty storage, so it cannot inherit the desktop's state.
    const desktop = await browser.newContext({ viewport: WIDTH_DESKTOP, timezoneId: "UTC", locale: "en-US" });
    const phone = await browser.newContext({ viewport: WIDTH_PHONE, isMobile: true, hasTouch: true, timezoneId: "UTC", locale: "en-US" });
    // The second user's browser resolves "system" to light, so the expected data-theme is light.
    const other = await browser.newContext({ viewport: WIDTH_DESKTOP, timezoneId: "UTC", locale: "en-US" });
    try {
      const desktopPage = await desktop.newPage();
      const phonePage = await phone.newPage();
      const otherPage = await other.newPage();
      await otherPage.emulateMedia({ colorScheme: "light" });

      await signInAsVisualUser(desktopPage);
      await signInAsVisualUser(phonePage);
      await signIn(otherPage, peer.username, peer.password, "user");

      // Save dark, harbor, teal and compact on the desktop, through the real preferences API.
      await applyAppearance(desktopPage, { theme: "dark", preset: "harbor", accent: "teal", density: "compact" }, `Signed in as ${VISUAL_USER} (user)`);

      // The phone reloads and takes the saved appearance from the server, not from its own storage.
      await phonePage.reload();
      await expect(phonePage.locator("html")).toHaveAttribute("data-theme", "dark");
      await expect(phonePage.locator("html")).toHaveAttribute("data-preset", "harbor");
      await expect(phonePage.locator("html")).toHaveAttribute("data-accent", "teal");
      await expect(phonePage.locator("html")).toHaveAttribute("data-density", "compact");

      // A different user is unaffected: the appearance belongs to the user, so the defaults remain.
      await otherPage.reload();
      expect(await readAppearanceAsUser(otherPage), "peer appearance on the server").toEqual(DEFAULT_APPEARANCE);
      await expect(otherPage.locator("html")).toHaveAttribute("data-theme", "light");
      await expect(otherPage.locator("html")).toHaveAttribute("data-preset", "console");
      await expect(otherPage.locator("html")).toHaveAttribute("data-accent", "blue");
      await expect(otherPage.locator("html")).toHaveAttribute("data-density", "comfortable");

      // The server holds the value, so the stored copy is checked through the API as well.
      expect(await readAppearanceAsUser(desktopPage)).toEqual({ theme: "dark", preset: "harbor", accent: "teal", density: "compact" });

      // Restore the default for later specs that share the visual user.
      await applyAppearance(desktopPage, LIGHT, `Signed in as ${VISUAL_USER} (user)`);
    } finally {
      await desktop.close();
      await phone.close();
      await other.close();
    }
  });

  test("the saved appearance is sent to the server with the CSRF token", async ({ browser }) => {
    const context = await browser.newContext({ viewport: WIDTH_DESKTOP, timezoneId: "UTC", locale: "en-US" });
    try {
      const page = await context.newPage();
      await signInAsVisualUser(page);
      await navButton(page, "Settings").click();
      const put = page.waitForRequest((r) => r.url().endsWith("/api/preferences/appearance") && r.method() === "PUT");
      await page.getByRole("button", { name: "Dark", exact: true }).click();
      const request = await put;
      expect(request.headers()["x-csrf-token"], "CSRF header on appearance save").toBeTruthy();
      await applyAppearance(page, LIGHT, `Signed in as ${VISUAL_USER} (user)`);
    } finally {
      await context.close();
    }
  });
});

test.describe("English only under cs-CZ and Europe/Prague", () => {
  test.use({ locale: "cs-CZ", timezoneId: "Europe/Prague", viewport: WIDTH_DESKTOP });

  test("user screens are English with no language or locale control", async ({ page }) => {
    await page.goto("/");
    await expect(page.getByRole("heading", { name: "Sign in to CallHarbor" })).toBeVisible();
    await expectEnglishOnly(page);

    await signInAsVisualUser(page);
    await expectEnglishOnly(page);

    await openMenuIfPhone(page);
    await navButton(page, "Dashboard").click();
    await expect(page.getByRole("heading", { level: 1, name: "Dashboard" })).toBeVisible();
    await expectEnglishOnly(page);

    await openCalls(page);
    await expectEnglishOnly(page);

    const recorded = readManifest().owners[0].showcase?.recorded;
    if (!recorded) throw new Error("showcase manifest names no recorded call");
    await page.goto(`/calls/${recorded}`);
    await expect(page.getByRole("heading", { level: 2, name: "Transcript" })).toBeVisible();
    await expectEnglishOnly(page);

    await openMenuIfPhone(page);
    await navButton(page, "AI profiles").click();
    await expect(page.getByRole("heading", { level: 1, name: "AI profiles" })).toBeVisible();
    await expectEnglishOnly(page);

    await openMenuIfPhone(page);
    await navButton(page, "Settings").click();
    await expect(page.getByRole("heading", { level: 1, name: "Settings" })).toBeVisible();
    await expect(page.getByRole("heading", { level: 2, name: "Appearance" })).toBeVisible();
    await expectEnglishOnly(page);
  });

  test("administration areas are English with no language or locale control", async ({ page }) => {
    await signIn(page, ROOT_USERNAME, visualPassword("root"), "administrator");
    await expectEnglishOnly(page);
    for (const area of ADMIN_AREAS) {
      await openAdminArea(page, area);
      await expectEnglishOnly(page);
    }
  });
});

test.describe("keyboard-only journey with visible focus", () => {
  test.use({ viewport: WIDTH_DESKTOP, timezoneId: "UTC", locale: "en-US" });

  test("sign in, open a call and return, using Tab and Enter only, with a visible focus ring", async ({ page }) => {
    await page.goto("/");
    await expect(page.getByRole("heading", { name: "Sign in to CallHarbor" })).toBeVisible();

    // Every control is reached with Tab. Nothing below calls focus() on a target.
    await tabTo(page, page.getByLabel("Username"), "username field");
    await assertFocusVisible(page);
    await page.keyboard.type(VISUAL_USER);
    await tabTo(page, page.getByLabel("Password", { exact: true }), "password field");
    await page.keyboard.type(visualPassword("user"));
    await tabTo(page, page.getByRole("button", { name: "Sign in", exact: true }), "sign-in button");
    await page.keyboard.press("Enter");
    await expectSignedInAs(page, `${VISUAL_USER} (user)`);

    // The keyboard journey runs at desktop width, where the sidebar is always open.
    const callsHeading = page.getByRole("heading", { level: 1, name: "Calls" });
    await tabTo(page, navButton(page, "Calls"), "Calls navigation button");
    await assertFocusVisible(page);
    await page.keyboard.press("Enter");
    await expect(callsHeading).toBeVisible();
    // The shell moves focus to the new view's h1, so a screen reader announces the new context.
    await expect(callsHeading).toBeFocused();

    const firstRow = page.locator("a.ch-row-link").first();
    await tabTo(page, firstRow, "first call link");
    await assertFocusVisible(page);
    await page.keyboard.press("Enter");
    const detailHeading = page.getByRole("heading", { level: 1 });
    await expect(detailHeading).toBeVisible();
    await expect(detailHeading).toBeFocused();
    await expectNoSeriousA11y(page);
    await expectNoHorizontalScroll(page);

    await tabTo(page, page.getByRole("link", { name: "Back to calls", exact: true }), "Back to calls link");
    await assertFocusVisible(page);
    await page.keyboard.press("Enter");
    await expect(callsHeading).toBeFocused();

    await tabTo(page, page.getByLabel("Search by recipient or number"), "calls search field");
    await assertFocusVisible(page);
    await expectNoSeriousA11y(page);
    await expectNoHorizontalScroll(page);
  });
});

test.describe("touch navigation and target sizes on a phone", () => {
  test.use({ viewport: WIDTH_PHONE, isMobile: true, hasTouch: true, timezoneId: "UTC", locale: "en-US" });

  test("tap moves through Calls, a call, back and Settings, and controls meet 44 by 44", async ({ page }) => {
    await signInAsVisualUser(page);

    await menuButton(page).tap();
    await navButton(page, "Calls").tap();
    await expect(page.getByRole("heading", { level: 1, name: "Calls" })).toBeVisible();
    await expectTouchTargets(page, "calls");

    await page.locator(".ch-card-link").first().tap();
    await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
    await page.getByRole("link", { name: "Back to calls", exact: true }).tap();
    await expect(page.getByRole("heading", { level: 1, name: "Calls" })).toBeVisible();

    await menuButton(page).tap();
    await navButton(page, "Settings").tap();
    await expect(page.getByRole("heading", { level: 1, name: "Settings" })).toBeVisible();
    await expect(page.getByRole("heading", { level: 2, name: "Appearance" })).toBeVisible();
    // The recording switch is on its own sub-page. Measure only once its setting has loaded, so the
    // switch and text have their final size.
    await page.getByRole("navigation", { name: "Settings sections", exact: true }).getByRole("link", { name: "Recording and retention", exact: true }).tap();
    await expect(page.getByRole("heading", { level: 2, name: "Call recording" })).toBeVisible();
    await expect(page.getByRole("switch", { name: "Record my calls" })).toBeVisible();
    await expect(page.locator("[aria-busy='true']")).toHaveCount(0);
    await expect(page.getByText("Loading recording setting...")).toHaveCount(0);
    await expectTouchTargets(page, "settings");
  });
});

// The phone top bar is sticky, so a focused control scrolled under it would be hidden. Scrolling
// keeps focus visible below it: these tests press Tab to a control in the middle of a page and assert
// that its box does not overlap the top bar (WCAG 2.4.11 Focus Not Obscured, minimum).
test.describe("focus is not obscured by the phone top bar", () => {
  for (const width of [390, 768] as const) {
    test.describe(`at ${width}px`, () => {
      test.use({ viewport: { width, height: WIDTH_PHONE.height }, timezoneId: "UTC", locale: "en-US" });

      test("Tab to the recording switch in Settings is not under the top bar", async ({ page }) => {
        await signInAsVisualUser(page);
        try {
          await openSettingsSettled(page, "off");
          await tabTo(page, page.getByRole("switch", { name: "Record my calls" }), "recording switch");
          await expectNotUnderTopBar(page, "recording switch");
        } finally {
          // The seeder leaves recording on, and openSettingsSettled turns it off. Restore it for later specs.
          await setRecording(page, true);
        }
      });

      // This needs a page that scrolls. At 768x844 the Settings page fits without scrolling, so the link is
      // never under the bar and the check would pass without testing anything. The test therefore only runs
      // where the page has a scroll range, and asserts that range before relying on it.
      test("Shift+Tab back to a control above the switch is not under the top bar", async ({ page }) => {
        test.skip(width !== 390, "the Settings page at this width does not scroll, so no link can be obscured by reverse focus");
        await signInAsVisualUser(page);
        try {
          await openSettingsSettled(page, "off");
          // Forward to the switch first, so the page is scrolled to it. Then reverse focus back up the page.
          await tabTo(page, page.getByRole("switch", { name: "Record my calls" }), "recording switch");
          const above = page.getByRole("navigation", { name: "Settings sections", exact: true }).getByRole("link", { name: "Recording and retention", exact: true });
          // Put the link at the very top of the viewport, where the sticky bar covers it, so Shift+Tab has to
          // scroll it clear. Without scroll padding the browser would stop it at the top edge, under the bar.
          const linkTop = await above.evaluate((link) => link.getBoundingClientRect().top + window.scrollY);
          await page.evaluate((y) => window.scrollTo(0, y), linkTop);
          const measured = await above.evaluate((link) => {
            const bar = document.querySelector<HTMLElement>(".ch-topbar");
            const l = link.getBoundingClientRect();
            return {
              linkTop: Math.round(l.top),
              linkBottom: Math.round(l.bottom),
              barBottom: bar ? Math.round(bar.getBoundingClientRect().bottom) : -1,
              maxScrollY: Math.round(document.documentElement.scrollHeight - window.innerHeight),
            };
          });
          expect(measured.maxScrollY, `precondition: the page scrolls at ${width}px, measured ${JSON.stringify(measured)}`).toBeGreaterThan(0);
          const hiddenBeforeShiftTab = measured.barBottom >= 0 && measured.linkBottom > 0 && measured.linkTop < measured.barBottom;
          expect(hiddenBeforeShiftTab, `precondition: the link is under the top bar before Shift+Tab, measured ${JSON.stringify(measured)}`).toBe(true);
          await shiftTabTo(page, above, "Recording and retention link");
          await expectNotUnderTopBar(page, "Recording and retention link reached with Shift+Tab");
        } finally {
          await setRecording(page, true);
        }
      });

      test("Tab to a transcript timestamp on a recorded call is not under the top bar", async ({ page }) => {
        const recorded = readManifest().owners[0].showcase?.recorded;
        if (!recorded) throw new Error("showcase manifest names no recorded call");
        await signInAsVisualUser(page);
        await ensureRecordingOn(page);
        await page.goto(`/calls/${recorded}`);
        await expect(page.getByRole("heading", { level: 2, name: "Transcript" })).toBeVisible();
        await waitForRecordingSettled(page);
        await tabTo(page, page.locator("button.ch-seek").first(), "first transcript timestamp");
        await expectNotUnderTopBar(page, "transcript timestamp");
      });
    });
  }
});

/**
 * Fails when the focused element's box overlaps the phone top bar (`.ch-topbar`). Both boxes are
 * viewport coordinates, so the check is on what the user can see at the moment of focus.
 */
async function expectNotUnderTopBar(page: Page, label: string) {
  const boxes = await page.evaluate(() => {
    const focused = document.activeElement as HTMLElement | null;
    const bar = document.querySelector<HTMLElement>(".ch-topbar");
    if (!focused || !bar) return null;
    const f = focused.getBoundingClientRect();
    const b = bar.getBoundingClientRect();
    return {
      focused: { top: Math.round(f.top), bottom: Math.round(f.bottom), left: Math.round(f.left), right: Math.round(f.right) },
      bar: { top: Math.round(b.top), bottom: Math.round(b.bottom), left: Math.round(b.left), right: Math.round(b.right) },
    };
  });
  expect(boxes, `${label}: a focused element and the top bar exist`).not.toBeNull();
  const { focused, bar } = boxes!;
  const overlaps = focused.top < bar.bottom && focused.bottom > bar.top && focused.left < bar.right && focused.right > bar.left;
  expect(overlaps, `${label} is under the top bar: focused ${JSON.stringify(focused)}, bar ${JSON.stringify(bar)}`).toBe(false);
}

// The phone Menu is a disclosure: Menu opens the panel, Escape closes it and returns focus to Menu.
test.describe("phone Menu disclosure", () => {
  test.use({ viewport: WIDTH_PHONE, isMobile: true, hasTouch: true, timezoneId: "UTC", locale: "en-US" });

  test("Menu opens the navigation, Escape closes it and returns focus to Menu", async ({ page }) => {
    await signInAsVisualUser(page);
    const menu = menuButton(page);
    await expect(menu).toHaveAttribute("aria-expanded", "false");
    await expect(page.getByRole("navigation", { name: "Sections", exact: true })).toBeHidden();

    await menu.tap();
    await expect(menu).toHaveAttribute("aria-expanded", "true");
    await expect(page.getByRole("navigation", { name: "Sections", exact: true })).toBeVisible();

    await page.keyboard.press("Escape");
    await expect(menu).toHaveAttribute("aria-expanded", "false");
    await expect(menu).toBeFocused();
  });

  test("the top bar and the Menu panel fit at 320px with no horizontal scroll", async ({ page }) => {
    await page.setViewportSize({ width: 320, height: 720 });
    await signInAsVisualUser(page);
    await menuButton(page).click();
    await expect(page.getByRole("navigation", { name: "Sections", exact: true })).toBeVisible();
    await expectNoHorizontalScroll(page);
  });
});

/** Asserts the focused element has a visible outline or box-shadow, which is the design system's focus ring. */
async function assertFocusVisible(page: Page) {
  const style = await page.evaluate(() => {
    const el = document.activeElement as HTMLElement | null;
    if (!el) return null;
    const cs = getComputedStyle(el);
    return {
      outlineStyle: cs.outlineStyle,
      outlineWidth: cs.outlineWidth,
      boxShadow: cs.boxShadow,
    };
  });
  expect(style, "a focused element exists").not.toBeNull();
  const outlined = style!.outlineStyle !== "none" && parseFloat(style!.outlineWidth) > 0;
  const shadowed = style!.boxShadow !== "none" && style!.boxShadow !== "";
  expect(outlined || shadowed, `focus indicator visible (${JSON.stringify(style)})`).toBeTruthy();
}
