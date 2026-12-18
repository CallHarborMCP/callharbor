import { expect, test, type Page } from "@playwright/test";
import { captureChecked, expectNoHorizontalScroll, expectViewport, waitForRecordingSettled } from "./visual-helpers";
import { ROOT_USERNAME, VISUAL_USER, readManifest, visualPassword } from "./visual-fixture";
import { LIGHT, applyAppearance, chooseNav, openCalls, openDashboardAllTime, signIn, signInAsVisualUser } from "./visual-session";

// Browser zoom, simulated as a smaller CSS viewport at a higher device scale factor.
// A 200% zoom on a 1280 by 800 display is a 640 by 400 CSS viewport at device scale 2, and a
// 400% zoom is a 320 by 256 CSS viewport at device scale 4. Scale "css" keeps the image
// size in CSS pixels, so the baselines are 640 by 400 and 320 by 256.
//
// Every screen here must reflow: no horizontal scroll, and the Sections navigation must stay
// reachable. Those are asserted as their own tests, so a reflow failure is never hidden inside
// an image diff.

const ZOOMS = {
  200: { viewport: { width: 640, height: 400 }, deviceScaleFactor: 2 },
  400: { viewport: { width: 320, height: 256 }, deviceScaleFactor: 4 },
} as const;

type ZoomName = keyof typeof ZOOMS;

/**
 * The navigation must be reachable: the Sections list is visible, or at phone width the Menu button
 * is, so the list can be opened from it. The sticky top bar stays at the top while the page scrolls.
 */
async function expectSectionsReachable(page: Page) {
  const menu = page.getByRole("button", { name: "Menu", exact: true });
  if (await menu.isVisible()) {
    await expect(menu).toBeVisible();
    return;
  }
  const nav = page.getByRole("navigation", { name: "Sections", exact: true });
  await nav.scrollIntoViewIfNeeded();
  await expect(nav).toBeVisible();
}

async function signInAtZoom(page: Page, zoom: ZoomName) {
  await signInAsVisualUser(page);
  await applyAppearance(page, LIGHT, `Signed in as ${VISUAL_USER} (user)`);
  await expectViewport(page, ZOOMS[zoom].viewport.width, ZOOMS[zoom].viewport.height);
}

function recordedCallId(): string {
  const owner = readManifest().owners.find((o) => o.username === VISUAL_USER);
  const recorded = owner?.showcase?.recorded;
  if (!recorded) throw new Error("showcase manifest names no recorded call");
  return recorded;
}

function recordedCallPath(): string {
  return `/calls/${recordedCallId()}`;
}

for (const zoom of [200, 400] as const) {
  test.describe(`zoom ${zoom}% captures`, () => {
    // The call detail capture fills the recording by playback, so it needs more than the default timeout.
    test.setTimeout(90_000);
    test.use({ viewport: ZOOMS[zoom].viewport, deviceScaleFactor: ZOOMS[zoom].deviceScaleFactor });

    test(`dashboard at ${zoom}% zoom`, async ({ page }) => {
      await signInAtZoom(page, zoom);
      await openDashboardAllTime(page);
      await captureChecked(page, ZOOMS[zoom].viewport, `zoom-${zoom}-dashboard`);
    });

    test(`call detail at ${zoom}% zoom`, async ({ page }) => {
      await signInAtZoom(page, zoom);
      await page.goto(recordedCallPath());
      await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
      await waitForRecordingSettled(page);
      await captureChecked(page, ZOOMS[zoom].viewport, `zoom-${zoom}-call-detail`, { callId: recordedCallId() });
    });
  });

  test.describe(`zoom ${zoom}% reflow`, () => {
    test.use({ viewport: ZOOMS[zoom].viewport, deviceScaleFactor: ZOOMS[zoom].deviceScaleFactor });

    test(`dashboard reflows at ${zoom}% zoom`, async ({ page }) => {
      await signInAtZoom(page, zoom);
      await openDashboardAllTime(page);
      await expectNoHorizontalScroll(page);
      await expectSectionsReachable(page);
    });

    test(`calls list reflows at ${zoom}% zoom`, async ({ page }) => {
      await signInAtZoom(page, zoom);
      await openCalls(page);
      await expectNoHorizontalScroll(page);
      await expectSectionsReachable(page);
    });

    test(`call detail reflows at ${zoom}% zoom`, async ({ page }) => {
      await signInAtZoom(page, zoom);
      await page.goto(recordedCallPath());
      await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
      await expectNoHorizontalScroll(page);
      await expectSectionsReachable(page);
    });

    test(`settings reflow at ${zoom}% zoom`, async ({ page }) => {
      await signInAtZoom(page, zoom);
      await chooseNav(page, "Settings");
      await expect(page.getByRole("heading", { level: 1, name: "Settings", exact: true })).toBeVisible();
      await expect(page.getByRole("heading", { name: "Appearance", exact: true }).first()).toBeVisible();
      await expectNoHorizontalScroll(page);
      await expectSectionsReachable(page);
    });

    test(`admin users reflow at ${zoom}% zoom`, async ({ page }) => {
      await signIn(page, ROOT_USERNAME, visualPassword("root"), "administrator");
      await expectViewport(page, ZOOMS[zoom].viewport.width, ZOOMS[zoom].viewport.height);
      await chooseNav(page, "Administration");
      await page.getByRole("navigation", { name: "Administration sections" }).getByRole("link", { name: "Users", exact: true }).click();
      await expect(page.getByRole("heading", { level: 1, name: "Users" })).toBeVisible();
      await expectNoHorizontalScroll(page);
      await expectSectionsReachable(page);
    });
  });
}
