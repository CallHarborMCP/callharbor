import { expect, test, type Page } from "@playwright/test";
import { captureChecked, widths } from "./visual-helpers";
import { readManifest } from "./visual-fixture";
import { LIGHT, applyAppearance, openCalls, signInAsVisualUser, type Appearance } from "./visual-session";

// Visual states of the signed-in product that the screen matrix does not cover: AI
// profiles, the recording consent step, the error and not-found states, and the
// visual-server sign-in form. Each capture runs the viewport, overflow and axe checks
// first, through captureChecked.

async function openAt(page: Page, width: 390 | 1440, appearance: Appearance) {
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
  for (const width of [390, 1440] as const) {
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

/** Turns recording off through the real preferences API. Turning off needs no consent dialog. */
async function setRecordingOff(page: Page) {
  const session = await page.request.get("/api/session");
  const { csrf_token } = (await session.json()) as { csrf_token: string };
  const saved = await page.request.put("/api/preferences/recording", {
    headers: { "X-CSRF-Token": csrf_token },
    data: { enabled: false, acknowledged: false },
  });
  expect(saved.status(), "turn recording off").toBe(200);
}

test.describe("recording consent", () => {
  // Opening the consent dialog only: the switch is turned on, the dialog appears, and the
  // test captures it. Recording is never confirmed. The seeder turns recording on for the
  // visual user, so each test first turns it off through the API (turning off needs no
  // dialog). Cancel then leaves the switch off, and the test checks the stored value.
  for (const width of [390, 1440] as const) {
    test(`recording consent dialog open at ${width}px`, async ({ page }) => {
      const size = await openAt(page, width, LIGHT);
      await setRecordingOff(page);
      await page.getByRole("button", { name: "Settings", exact: true }).click();
      await expect(page.getByRole("heading", { level: 2, name: "Appearance" })).toBeVisible();
      const recordingSwitch = page.getByRole("switch", { name: "Record my calls" });
      await expect(recordingSwitch).not.toBeChecked();

      await recordingSwitch.click();
      // The consent step is an alertdialog: it interrupts the user, so it asserts rather than offers.
      const dialog = page.getByRole("alertdialog", { name: "Turn on call recording?" });
      await expect(dialog).toBeVisible();

      // The consent step is a fixed modal with a viewport-sized scrim. A full-page capture would
      // show the scrim over only the first screen and leave the rest of the page undimmed, which
      // is not what a user sees. So this one image is the viewport, not the whole page.
      await captureChecked(page, size, `recording-consent-${width}`, { viewportOnly: true });

      await dialog.getByRole("button", { name: "Cancel", exact: true }).click();
      await expect(dialog).toHaveCount(0);
      await expect(recordingSwitch).not.toBeChecked();
      const pref = await page.request.get("/api/preferences/recording");
      expect(((await pref.json()) as { enabled: boolean }).enabled, "recording stays off after cancel").toBe(false);
    });
  }
});

test.describe("error and not-found states", () => {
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

    await captureChecked(page, size, "call-detail-section-error-1440");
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
  test("sign-in form without OIDC at 1440px", async ({ page }) => {
    await page.setViewportSize(widths[1440]);
    await page.goto("/");
    await expect(page.getByRole("heading", { level: 1, name: "Sign in to CallHarbor" })).toBeVisible();
    await expect(page.getByRole("link", { name: /Continue with/ })).toHaveCount(0);
    // Regression: the signed-out screens once rendered a bare main element, so the form ran to
    // the viewport edges at desktop width. The form must sit inside the gate's padding.
    const form = await page.locator("form").first().boundingBox();
    expect(form, "sign-in form is rendered").toBeTruthy();
    expect(form!.x, "left inset from the viewport edge").toBeGreaterThanOrEqual(16);
    expect(form!.x + form!.width, "right inset from the viewport edge").toBeLessThanOrEqual(widths[1440].width - 16);
    await captureChecked(page, widths[1440], "sign-in-no-oidc-1440");
  });
});

test.describe("empty and compact screens", () => {
  test("calls list in compact density at 1440px", async ({ page }) => {
    const size = await openAt(page, 1440, { ...LIGHT, density: "compact" });
    await openCalls(page);
    await captureChecked(page, size, "calls-compact-1440");
  });

  test("call detail in light theme at 390px", async ({ page }) => {
    const size = await openAt(page, 390, LIGHT);
    const showcase = readManifest().owners[0].showcase;
    if (!showcase) throw new Error("showcase manifest names no recorded call");
    await page.goto(`/calls/${showcase.recorded}`);
    await expect(page.getByRole("heading", { level: 2, name: "Transcript" })).toBeVisible();
    await captureChecked(page, size, "call-detail-light-390");
  });
});
