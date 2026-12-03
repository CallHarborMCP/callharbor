import { expect, test, type Page } from "@playwright/test";
import { captureChecked, openSettingsSettled, waitForRecordingSettled, waitForStableHeight, widths, type WidthName } from "./visual-helpers";
import { readManifest } from "./visual-fixture";
import { LIGHT, applyAppearance, openCalls, setRecording, signInAsVisualUser, type Appearance } from "./visual-session";

// Visual states of the signed-in product that the screen matrix does not cover: AI
// profiles, the recording consent step, the error and not-found states, and the
// visual-server sign-in form. Each capture runs the viewport, overflow and axe checks
// first, through captureChecked.

const WIDTH_NAMES = Object.keys(widths) as WidthName[];

async function openAt(page: Page, width: WidthName, appearance: Appearance) {
  const size = widths[width];
  await page.setViewportSize(size);
  await signInAsVisualUser(page);
  await applyAppearance(page, appearance);
  return size;
}

async function openProfiles(page: Page) {
  await page.getByRole("button", { name: "AI profiles", exact: true }).click();
  await expect(page.getByRole("heading", { level: 2, name: "Your AI profiles" })).toBeVisible();
  // The seeded profile list is ready when its first item is in the document.
  await expect(page.getByRole("list", { name: "AI profiles" })).toBeVisible();
}

test.describe("AI profiles", () => {
  // The showcase gives the owner fixed profile names ("Telnyx main line", "Appointment assistant"),
  // so the list is captured unmasked: every value on the page is the same on every run.
  for (const width of WIDTH_NAMES) {
    test(`AI profiles at ${width}px`, async ({ page }) => {
      const size = await openAt(page, width, LIGHT);
      await openProfiles(page);
      await expect(page.getByRole("list", { name: "AI profiles" })).toBeVisible();
      // The Telnyx section loads on its own request and shows "Loading Telnyx profiles..." until it
      // finishes. Waiting for its list keeps the capture from landing in that loading state.
      await expect(page.getByText("Loading Telnyx profiles...")).toHaveCount(0);
      await expect(page.getByRole("list", { name: "Telnyx profiles" })).toBeVisible();
      await captureChecked(page, size, `ai-profiles-${width}`);
    });
  }
});

test.describe("recording consent", () => {
  // Opening the consent dialog only: the switch is turned on, the dialog appears, and the
  // test captures it. Recording is never confirmed. The seeder leaves recording on for the
  // visual user, so each test turns it off through the API first (turning off needs no
  // dialog). Cancel then leaves the switch off. The finally block restores the seeded state
  // (recording on), so a failing test cannot leak "off" into later specs such as the README.
  for (const width of WIDTH_NAMES) {
    test(`recording consent dialog open at ${width}px`, async ({ page }) => {
      const size = await openAt(page, width, LIGHT);
      try {
        // Settings is opened only once every section has loaded (the same wait the other Settings captures
        // use), with recording off, which is the state this test needs.
        await openSettingsSettled(page, "off");
        const recordingSwitch = page.getByRole("switch", { name: "Record my calls" });
        // Centre the switch explicitly, once the page has stopped changing height. Playwright's click would
        // otherwise choose the scroll itself: at phone widths the fixed bottom navigation covers a switch that
        // is inside the viewport, so the click recentres the page (measured: 0 to 493px at 768, 0 to 629 at 1024
        // when the switch was off screen). Centring first makes the scroll position a known value before the click.
        await waitForStableHeight(page);
        await recordingSwitch.evaluate((el) => el.scrollIntoView({ block: "center", inline: "nearest" }));
        await waitForStableHeight(page);
        const scrollBeforeClick = await page.evaluate(() => window.scrollY);

        await recordingSwitch.click();
        // The consent step is an alertdialog: it interrupts the user, so it asserts rather than offers.
        const dialog = page.getByRole("alertdialog", { name: "Turn on call recording?" });
        await expect(dialog).toBeVisible();
        // The dialog opening must not move the page. A different offset here is the flake this guards against.
        expect(await page.evaluate(() => window.scrollY), "scroll position behind the consent dialog").toBe(scrollBeforeClick);

        // The consent step is a fixed modal with a viewport-sized scrim. A full-page capture would
        // show the scrim over only the first screen and leave the rest of the page undimmed, which
        // is not what a user sees. So this one image is the viewport, not the whole page.
        await captureChecked(page, size, `recording-consent-${width}`, { viewportOnly: true });

        await dialog.getByRole("button", { name: "Cancel", exact: true }).click();
        await expect(dialog).toHaveCount(0);
        await expect(recordingSwitch).not.toBeChecked();
        const pref = await page.request.get("/api/preferences/recording");
        expect(((await pref.json()) as { enabled: boolean }).enabled, "recording stays off after cancel").toBe(false);
      } finally {
        await setRecording(page, true);
      }
    });
  }
});

test.describe("error and not-found states", () => {
  // The call detail capture fills the recording by playback, so it needs more than the default timeout.
  test.setTimeout(90_000);
  test("a call section error shows its message and a Retry button at 1440px", async ({ page }) => {
    const size = await openAt(page, 1440, LIGHT);
    const showcase = readManifest().owners[0].showcase;
    if (!showcase) throw new Error("showcase manifest names no recorded call");

    // Fail the transcript API for this test only, so the rest of the page loads normally.
    await page.route(`**/api/v1/calls/${showcase.recorded}/transcript**`, (route) => route.abort("failed"));
    await page.goto(`/calls/${showcase.recorded}`);
    // The Retry belongs to the transcript section, not to the call-level error.
    const transcript = page.locator("section", { has: page.getByRole("heading", { level: 2, name: "Transcript" }) });
    const retry = transcript.getByRole("button", { name: "Retry", exact: true });
    await expect(retry).toBeVisible();
    await expect(transcript.getByRole("alert")).toBeVisible();
    // The recording section loads on its own request, so the capture waits for it as well.
    await waitForRecordingSettled(page);

    await captureChecked(page, size, "call-detail-section-error-1440", { callId: showcase.recorded });
    await page.unroute(`**/api/v1/calls/${showcase.recorded}/transcript**`);
  });

  test("an unknown call shows the call-not-found message at 390px", async ({ page }) => {
    const size = await openAt(page, 390, LIGHT);
    await page.goto("/calls/call_doesnotexist");
    await expect(page.getByText("Call not found.", { exact: true })).toBeVisible();
    await captureChecked(page, size, "call-not-found-390");
  });
});

test.describe("sign-in form on the visual server", () => {
  // The visual server has no public URL, so it has no OIDC provider: only the username
  // and password form is shown. The OIDC link is captured on the main server instead.
  for (const width of [390, 768, 1440] as const) {
    test(`sign-in form without OIDC at ${width}px`, async ({ page }) => {
      await page.setViewportSize(widths[width]);
      await page.goto("/");
      await expect(page.getByRole("heading", { level: 1, name: "Sign in to CallHarbor" })).toBeVisible();
      await expect(page.getByRole("link", { name: /Continue with/ })).toHaveCount(0);
      // Regression: the signed-out screens once rendered a bare main element, so the form ran to
      // the viewport edges at desktop width. The form must sit inside the gate's padding.
      const form = await page.locator("form").first().boundingBox();
      expect(form, "sign-in form is rendered").toBeTruthy();
      expect(form!.x, "left inset from the viewport edge").toBeGreaterThanOrEqual(16);
      expect(form!.x + form!.width, "right inset from the viewport edge").toBeLessThanOrEqual(widths[width].width - 16);
      await captureChecked(page, widths[width], `sign-in-no-oidc-${width}`);
    });
  }
});

test.describe("empty and compact screens", () => {
  test("calls list in compact density at 1440px", async ({ page }) => {
    const size = await openAt(page, 1440, { ...LIGHT, density: "compact" });
    await openCalls(page);
    await captureChecked(page, size, "calls-compact-1440");
  });
});
