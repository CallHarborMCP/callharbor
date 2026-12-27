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
// They run in the functional-gaps project, in the pinned browser container in full
// verification and on the local browser in quick verification, so quick verification runs them too. Each test uses its own browser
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
      // A short viewport at 768px makes the Settings page scroll, so reverse focus has a link to bring back under the bar.
      test.use({ viewport: { width, height: width === 390 ? WIDTH_PHONE.height : 600 }, timezoneId: "UTC", locale: "en-US" });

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

      // The page must scroll for this to test anything: a link that fits above the fold is never under the
      // bar. The scroll range is asserted before the check relies on it.
      test("Shift+Tab back to a control above the switch is not under the top bar", async ({ page }) => {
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

  // WCAG 2.4.11: the open Menu panel is fixed over the page, so Tab past its last control must not leave
  // focus under it. Focus leaving the panel closes the Menu and keeps focus on the element it reached.
  // The administrator's panel is taller (the admin group), so it is checked too.
  for (const role of ["user", "administrator"] as const) {
    test(`Tab past the last Menu control closes the Menu and keeps focus visible at 390px, as ${role}`, async ({ page }) => {
      if (role === "user") await signInAsVisualUser(page);
      else await signIn(page, ROOT_USERNAME, visualPassword("root"), "administrator");
      const menu = menuButton(page);
      await menu.tap();
      await expect(menu).toHaveAttribute("aria-expanded", "true");

      // Sign out is the last focusable control in the panel. Focus it, then Tab past it.
      await page.getByRole("button", { name: "Sign out", exact: true }).focus();
      await page.keyboard.press("Tab");

      await expect(menu).toHaveAttribute("aria-expanded", "false");
      const inView = await page.evaluate(() => {
        const el = document.activeElement as HTMLElement | null;
        if (!el || el === document.body) return { exists: false, inViewport: false };
        const r = el.getBoundingClientRect();
        return { exists: true, inViewport: r.top >= 0 && r.bottom <= window.innerHeight && r.left >= 0 && r.right <= window.innerWidth };
      });
      expect(inView.exists, "a control holds focus after Tab").toBe(true);
      expect(inView.inViewport, "the focused control is inside the viewport").toBe(true);
      await expectNotUnderTopBar(page, `focus after Tab past Sign out, as ${role}`);
    });
  }

  test("the top bar and the Menu panel fit at 320px with no horizontal scroll", async ({ page }) => {
    await page.setViewportSize({ width: 320, height: 720 });
    await signInAsVisualUser(page);
    await menuButton(page).click();
    await expect(page.getByRole("navigation", { name: "Sections", exact: true })).toBeVisible();
    await expectNoHorizontalScroll(page);
  });

  test("the Menu opens in view after scrolling to the bottom of Calls, and its own content scrolls", async ({ page }) => {
    await signInAsVisualUser(page);
    await openCalls(page);
    // Scroll the page so the sticky bar is the only thing at the top. The Menu panel must still open in view.
    await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
    const scrolled = await page.evaluate(() => window.scrollY);
    expect(scrolled, "the Calls page scrolls at 390px, so the check below means something").toBeGreaterThan(0);

    const menu = menuButton(page);
    await menu.tap();
    const sections = page.getByRole("navigation", { name: "Sections", exact: true });
    await expect(sections).toBeInViewport();
    await expect(menu).toHaveAttribute("aria-expanded", "true");

    // A panel taller than the viewport scrolls itself, so its last item (the account block's Sign out) is reachable.
    // At 390x844 the whole panel fits, so the test first makes it taller than the viewport by a short viewport,
    // then checks that its own scroll range carries the account block's Sign out into view.
    await page.setViewportSize({ width: 390, height: 420 });
    await expect(sections).toBeInViewport();
    const panel = page.locator("#primary-navigation");
    const panelScrolls = await panel.evaluate((el) => el.scrollHeight > el.clientHeight);
    expect(panelScrolls, "the Menu panel is taller than the viewport at 390x420").toBe(true);
    await panel.evaluate((el) => {
      el.scrollTop = el.scrollHeight;
    });
    await expect(panel.getByRole("button", { name: "Sign out", exact: true })).toBeInViewport();
  });

  // The sticky bar must fit inside the scroll padding, or a control scrolled into view is still under it.
  // Each width and role gets its own page, so one sign-in cannot carry into the next measurement.
  for (const width of [320, 390, 768] as const) {
    test(`the top bar fits the scroll padding at ${width}px, as user and as administrator`, async ({ browser }) => {
      const context = await browser.newContext({ viewport: { width, height: 700 }, isMobile: width < 768, hasTouch: width < 768 });
      const page = await context.newPage();
      try {
        const measure = () =>
          page.evaluate(() => ({
            bar: document.querySelector<HTMLElement>(".ch-topbar")!.getBoundingClientRect().height,
            padding: parseFloat(getComputedStyle(document.documentElement).scrollPaddingTop),
          }));
        await signInAsVisualUser(page);
        const user = await measure();
        expect(user.padding, `scroll-padding-top is set at ${width}px`).toBeGreaterThan(0);
        expect(user.bar, `top bar height at ${width}px as user (${JSON.stringify(user)})`).toBeLessThanOrEqual(user.padding);

        await context.clearCookies();
        await signIn(page, ROOT_USERNAME, visualPassword("root"), "administrator");
        const admin = await measure();
        expect(admin.bar, `top bar height at ${width}px as administrator (${JSON.stringify(admin)})`).toBeLessThanOrEqual(admin.padding);
      } finally {
        await context.close();
      }
    });
  }
});

test.describe("desktop sidebar stays reachable", () => {
  test.use({ viewport: WIDTH_DESKTOP, timezoneId: "UTC", locale: "en-US" });

  test("on a long Calls page at 1440x900 the sidebar stays in view and Sign out is reachable", async ({ page }) => {
    await signInAsVisualUser(page);
    await openCalls(page);
    await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
    const scrolled = await page.evaluate(() => window.scrollY);
    expect(scrolled, "the Calls page scrolls at 1440x900").toBeGreaterThan(0);

    const signOut = page.getByRole("button", { name: "Sign out", exact: true });
    await expect(signOut).toBeInViewport();

    // The inner column is the part that sticks. It is the viewport's height or less, so it never runs past the
    // bottom of the window, and the account block sits inside it.
    const column = await page.locator(".ch-sidebar-inner").boundingBox();
    expect(column?.height ?? Infinity, "sticky column height is at most the viewport height").toBeLessThanOrEqual(WIDTH_DESKTOP.height);

    // The surface is the outer aside, the grid track. It must run the full height of the shell, so it never ends
    // in a bare strip beside a long main column. Compare it with the main column, the tallest track on a long page.
    const surface = await page.locator(".ch-sidebar").boundingBox();
    const main = await page.locator(".ch-main").boundingBox();
    expect(main, "main column is rendered").not.toBeNull();
    expect(surface?.height ?? 0, "sidebar surface spans the main column's height").toBeGreaterThanOrEqual((main?.height ?? 0) - 1);
    const surfaceEnd = (surface?.y ?? 0) + (surface?.height ?? 0);
    const mainEnd = (main?.y ?? 0) + (main?.height ?? 0);
    expect(surfaceEnd, "sidebar surface reaches the bottom of the main column").toBeGreaterThanOrEqual(mainEnd - 1);
  });

  test("at 1024px the page does not scroll sideways, and the sidebar's content is reachable", async ({ page }) => {
    await page.setViewportSize({ width: 1024, height: 700 });
    await signInAsVisualUser(page);
    await openCalls(page);
    await expectNoHorizontalScroll(page);
    const signOut = page.getByRole("button", { name: "Sign out", exact: true });
    await signOut.scrollIntoViewIfNeeded();
    await expect(signOut).toBeInViewport();
  });

  // The calls table at 1024 fits its wrapper with no sideways scroll, every name breaks only between words, and the
  // Started and Cost cells stay within two lines so each row stays compact.
  test("at 1024px the calls table fits without sideways scroll and keeps names whole", async ({ page }) => {
    await page.setViewportSize({ width: 1024, height: 700 });
    await signInAsVisualUser(page);
    await openCalls(page);
    const wrap = page.locator(".ch-table-wrap").first();
    const measured = await wrap.evaluate((el) => {
      const table = el.querySelector<HTMLTableElement>("table");
      const links = Array.from(el.querySelectorAll<HTMLElement>(".ch-row-link"));
      const anywhere = links.filter((a) => getComputedStyle(a).overflowWrap === "anywhere").length;
      const linkOverflow = links.filter((a) => a.scrollWidth > a.clientWidth + 1).length;
      // Lines are counted from where each text box starts, not from the cell's height: the row stretches to its
      // tallest cell (the outcome badges), so a cell's own height says nothing about its line count.
      const lines = (cell: HTMLElement) => {
        const tops = new Set<number>();
        const walker = document.createTreeWalker(cell, NodeFilter.SHOW_TEXT);
        for (let node = walker.nextNode(); node; node = walker.nextNode()) {
          if (!node.textContent?.trim()) continue;
          const range = document.createRange();
          range.selectNodeContents(node);
          for (const rect of Array.from(range.getClientRects())) tops.add(Math.round(rect.top));
        }
        return tops.size;
      };
      const started = Array.from(el.querySelectorAll<HTMLElement>("td.ch-started-cell"));
      const cost = Array.from(el.querySelectorAll<HTMLElement>("td.ch-cost-cell"));
      return {
        links: links.length,
        anywhere,
        linkOverflow,
        wrapperScroll: el.scrollWidth,
        wrapperClient: el.clientWidth,
        tableWidth: table?.getBoundingClientRect().width ?? -1,
        maxStartedLines: Math.max(0, ...started.map(lines)),
        maxCostLines: Math.max(0, ...cost.map(lines)),
      };
    });
    expect(measured.links, "the calls table has rows at 1024px").toBeGreaterThan(0);
    expect(measured.anywhere, "no recipient link uses overflow-wrap: anywhere").toBe(0);
    expect(measured.linkOverflow, `no recipient link overflows its own box: ${JSON.stringify(measured)}`).toBe(0);
    expect(measured.wrapperScroll, `the table is no wider than its wrapper at 1024px: ${JSON.stringify(measured)}`).toBeLessThanOrEqual(measured.wrapperClient);
    expect(measured.maxStartedLines, `Started is at most two lines: ${JSON.stringify(measured)}`).toBeLessThanOrEqual(2);
    expect(measured.maxCostLines, `Cost is at most two lines: ${JSON.stringify(measured)}`).toBeLessThanOrEqual(2);
    await expectNoHorizontalScroll(page);
  });

  // Administration users at 1024: every per-row action is visible inside the row, none is clipped, and the
  // 44px target rule holds for each.
  test("admin users at 1024px show every row action in full, each at least 44px", async ({ browser }) => {
    const context = await browser.newContext({ viewport: { width: 1024, height: 900 }, timezoneId: "UTC", locale: "en-US" });
    const page = await context.newPage();
    try {
      await signIn(page, ROOT_USERNAME, visualPassword("root"), "administrator");
      await openAdminArea(page, "Users");
      const resetButtons = page.getByRole("button", { name: /^Reset password for / });
      const count = await resetButtons.count();
      expect(count, "the users table lists at least one row with Reset password").toBeGreaterThan(0);
      // The table wrapper scrolls sideways, so a button pushed past its edge is clipped without leaving the viewport.
      // Compare each button with the wrapper's visible box, not only the window.
      for (let i = 0; i < count; i += 1) {
        const button = resetButtons.nth(i);
        await expect(button, `Reset password row ${i} is visible`).toBeVisible();
        const clip = await button.evaluate((el) => {
          const wrap = el.closest<HTMLElement>(".ch-table-wrap");
          const b = el.getBoundingClientRect();
          const w = wrap?.getBoundingClientRect();
          return {
            left: Math.round(b.left),
            right: Math.round(b.right),
            height: Math.round(b.height),
            wrapLeft: w ? Math.round(w.left) : -1,
            wrapRight: w ? Math.round(w.right) : -1,
          };
        });
        expect(clip.left >= clip.wrapLeft - 1 && clip.right <= clip.wrapRight + 1, `Reset password row ${i} is inside its table wrapper: ${JSON.stringify(clip)}`).toBe(true);
        expect(clip.height, `Reset password row ${i} is at least 44px tall`).toBeGreaterThanOrEqual(44);
      }
      await expectNoHorizontalScroll(page);
    } finally {
      await context.close();
    }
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
