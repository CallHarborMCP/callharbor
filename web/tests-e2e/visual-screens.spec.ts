import { expect, test, type Page } from "@playwright/test";
import { captureChecked, openSettingsSettled, waitForRecordingSettled, widths, type WidthName } from "./visual-helpers";
import { readManifest } from "./visual-fixture";
import { DARK, LIGHT, applyAppearance, ensureRecordingOn, openCalls, openDashboardAllTime, signInAsVisualUser, type Appearance } from "./visual-session";

// Production-build visual regression of the signed-in screens on the visual server.
//
// Each test signs in through the real form, sets its own appearance through the real
// preferences API, opens its screen, then runs checkAndCapture. The dashboard is always
// the All time window. Calls are seeded at a fixed clock, so their text does not drift.

const WIDTH_NAMES = Object.keys(widths) as WidthName[];

async function openAt(page: Page, width: WidthName, appearance: Appearance) {
  const size = widths[width];
  await page.setViewportSize(size);
  await signInAsVisualUser(page);
  await applyAppearance(page, appearance);
  return size;
}

// Every width, both themes, for the dashboard and the calls list, plus the settings
// screen in light at each width. That is 6 widths x (2 + 2 + 1) = 30 captures.
for (const width of WIDTH_NAMES) {
  test.describe(`signed-in screens at ${width}px`, () => {
    test(`dashboard light ${width}px`, async ({ page }) => {
      const size = await openAt(page, width, LIGHT);
      await openDashboardAllTime(page);
      await captureChecked(page, size, `dashboard-light-${width}`);
    });

    test(`dashboard dark ${width}px`, async ({ page }) => {
      const size = await openAt(page, width, DARK);
      await openDashboardAllTime(page);
      await captureChecked(page, size, `dashboard-dark-${width}`);
    });

    test(`calls light ${width}px`, async ({ page }) => {
      const size = await openAt(page, width, LIGHT);
      await openCalls(page);
      await captureChecked(page, size, `calls-light-${width}`);
    });

    test(`calls dark ${width}px`, async ({ page }) => {
      const size = await openAt(page, width, DARK);
      await openCalls(page);
      await captureChecked(page, size, `calls-dark-${width}`);
    });

    test(`settings light ${width}px`, async ({ page }) => {
      const size = await openAt(page, width, LIGHT);
      await openSettingsSettled(page);
      await captureChecked(page, size, `settings-light-${width}`);
    });

    // Dark settings are captured at the two widths the README and the design review use most.
    if (width === "390" || width === "1440") {
      test(`settings dark ${width}px`, async ({ page }) => {
        const size = await openAt(page, width, DARK);
        await openSettingsSettled(page);
        await captureChecked(page, size, `settings-dark-${width}`);
      });
    }
  });
}

test.describe("presets, states and detail at 1440px", () => {
  // The call detail captures fill the recording by playback (about 8.5 seconds), so they need more than the default.
  test.setTimeout(90_000);
  test("dashboard with the harbor preset, teal accent and compact density, dark", async ({ page }) => {
    const size = await openAt(page, "1440", { theme: "dark", preset: "harbor", accent: "teal", density: "compact" });
    await openDashboardAllTime(page);
    await captureChecked(page, size, "dashboard-harbor-teal-compact-dark-1440");
  });

  test("dashboard with the console preset, violet accent and comfortable density, light", async ({ page }) => {
    const size = await openAt(page, "1440", { theme: "light", preset: "console", accent: "violet", density: "comfortable" });
    await openDashboardAllTime(page);
    await captureChecked(page, size, "dashboard-console-violet-light-1440");
  });

  test("calls search with no matches shows the empty state", async ({ page }) => {
    const size = await openAt(page, "1440", LIGHT);
    await openCalls(page);
    await page.getByLabel("Search by recipient or number").fill("no-such-recipient-zz");
    await page.getByRole("button", { name: "Search", exact: true }).click();
    await expect(page.getByText("No calls match these filters.", { exact: true })).toBeVisible();
    await captureChecked(page, size, "calls-empty-search-1440");
  });

  // The recorded call detail at every width, in light, plus dark at 390 (the phone reading case).
  for (const width of WIDTH_NAMES) {
    test(`call detail with the recording, transcript and outcome at ${width}px`, async ({ page }) => {
      const size = await openAt(page, width, LIGHT);
      const showcase = readManifest().owners[0].showcase;
      if (!showcase) throw new Error("showcase manifest names no recorded call");
      await ensureRecordingOn(page);
      await page.goto(`/calls/${showcase.recorded}`);
      await expect(page.getByRole("heading", { level: 2, name: "Transcript" })).toBeVisible();
      await expect(page.locator("li[id^='turn-']")).toHaveCount(showcase.transcript_turns);
      await waitForRecordingSettled(page);
      await captureChecked(page, size, `call-detail-recorded-${width}`, { callId: showcase.recorded });
    });
  }

  test("call detail with the recording, transcript and outcome in dark at 390px", async ({ page }) => {
    const size = await openAt(page, "390", DARK);
    const showcase = readManifest().owners[0].showcase;
    if (!showcase) throw new Error("showcase manifest names no recorded call");
    await ensureRecordingOn(page);
    await page.goto(`/calls/${showcase.recorded}`);
    await expect(page.getByRole("heading", { level: 2, name: "Transcript" })).toBeVisible();
    await waitForRecordingSettled(page);
    await captureChecked(page, size, "call-detail-recorded-dark-390", { callId: showcase.recorded });
  });

  test("admin screen for a non-admin user shows the restricted message at 1440px", async ({ page }) => {
    const size = await openAt(page, "1440", LIGHT);
    await page.goto("/admin/users");
    await expect(page.getByText("This page is available to administrators only.", { exact: true })).toBeVisible();
    await captureChecked(page, size, "admin-restricted-1440");
  });
});
