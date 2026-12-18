import { existsSync, readFileSync, readdirSync } from "node:fs";
import { join, resolve } from "node:path";
import { expect, test, type Page } from "@playwright/test";
import { captureChecked, openAppearanceSettled, waitForRecordingSettled, widths } from "./visual-helpers";
import { VISUAL_USER, readManifest } from "./visual-fixture";
import { DARK, LIGHT, applyAppearance, ensureRecordingOn, openCalls, openDashboardAllTime, signInAsVisualUser, type Appearance } from "./visual-session";

// README screenshots. Each image is a real capture of the production build on the
// visual server, with synthetic showcase data. The committed PNGs in
// docs/assets/screenshots are the baselines: CI compares every run against them with
// toHaveScreenshot, so a README image that drifts from the product fails the build.
// Updating an image goes through --update-snapshots, reviewed like any baseline.
//
// Each capture uses the same checks as the visual baselines: viewport, no horizontal
// scroll, and no serious accessibility violations. All captures use the All time
// window, so they do not depend on the live clock.

const REPO_ROOT = resolve(process.cwd(), "..");
const SCREENSHOT_DIR = join(REPO_ROOT, "docs", "assets", "screenshots");
const README = join(REPO_ROOT, "README.md");

type Screen = "dashboard" | "call-detail" | "calls" | "settings";

/** The README images. File, width, appearance and screen are fixed, so the set is reproducible. */
const images: { file: string; width: keyof typeof widths; appearance: Appearance; screen: Screen }[] = [
  { file: "dashboard-desktop.png", width: 1440, appearance: LIGHT, screen: "dashboard" },
  { file: "call-detail-desktop.png", width: 1440, appearance: LIGHT, screen: "call-detail" },
  { file: "call-history-phone.png", width: 390, appearance: LIGHT, screen: "calls" },
  { file: "appearance-settings-desktop.png", width: 1440, appearance: LIGHT, screen: "settings" },
  { file: "dashboard-phone-dark.png", width: 390, appearance: DARK, screen: "dashboard" },
];

/** Opens the screen. Returns the call id when the screen is a call detail, so the capture can check its player. */
async function openScreen(page: Page, screen: Screen): Promise<string | undefined> {
  if (screen === "dashboard") {
    await openDashboardAllTime(page);
    return undefined;
  }
  if (screen === "calls") {
    await openCalls(page);
    return undefined;
  }
  if (screen === "settings") {
    await openAppearanceSettled(page);
    return undefined;
  }
  const recorded = readManifest().owners[0].showcase?.recorded;
  if (!recorded) throw new Error("showcase manifest names no recorded call");
  // The call detail's recording section reflects the stored preference at capture time, so the
  // precondition is set before the page loads.
  await ensureRecordingOn(page);
  await page.goto(`/calls/${recorded}`);
  await expect(page.getByRole("heading", { level: 2, name: "Transcript" })).toBeVisible();
  await waitForRecordingSettled(page);
  return recorded;
}

// Images of the call detail fill the recording by playback before the capture, so they need more than the default timeout.
test.setTimeout(90_000);

for (const image of images) {
  test(`README image ${image.file}`, async ({ page }) => {
    const size = widths[image.width];
    await page.setViewportSize(size);
    await signInAsVisualUser(page);
    await applyAppearance(page, image.appearance, `Signed in as ${VISUAL_USER} (user)`);
    const callId = await openScreen(page, image.screen);

    // The shared capture path runs the viewport, overflow and axe checks, and compares against
    // docs/assets/screenshots. The phone Menu is closed, so the capture needs no navigation change.
    // README images are never masked: the call detail's player is filled by playback and checked instead.
    await captureChecked(page, size, image.file.replace(/\.png$/, ""), { callId });
  });
}

test.describe("README screenshot references", () => {
  test("every README image reference names a file that exists, and every PNG is referenced", () => {
    const readme = readFileSync(README, "utf8");
    const referenced = [...readme.matchAll(/!\[[^\]]*\]\((docs\/assets\/screenshots\/[^)\s]+\.png)\)/g)].map((m) => m[1]);
    expect(referenced.length, "README image references").toBeGreaterThan(0);
    for (const relPath of referenced) {
      expect(existsSync(join(REPO_ROOT, relPath)), `referenced file ${relPath} exists`).toBeTruthy();
    }
    const onDisk = existsSync(SCREENSHOT_DIR) ? readdirSync(SCREENSHOT_DIR).filter((f) => f.endsWith(".png")) : [];
    const referencedNames = new Set(referenced.map((p) => p.split("/").pop()));
    for (const file of onDisk) {
      expect(referencedNames.has(file), `${file} is referenced from README.md`).toBeTruthy();
    }
  });

  test("every README screenshot has alt text", () => {
    const readme = readFileSync(README, "utf8");
    const withoutAlt = [...readme.matchAll(/!\[([^\]]*)\]\(docs\/assets\/screenshots\/[^)]+\)/g)].filter((m) => m[1].trim() === "");
    expect(withoutAlt.map((m) => m[0]), "screenshots without alt text").toEqual([]);
  });
});
