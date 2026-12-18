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

/** Names that appear more than once in a list. */
function duplicates(names: string[]): string[] {
  const seen = new Set<string>();
  const repeated = new Set<string>();
  for (const name of names) {
    if (seen.has(name)) repeated.add(name);
    else seen.add(name);
  }
  return [...repeated];
}

/** Added to a README drift failure, so the message names the regeneration step. */
const DRIFT_HINT =
  "README screenshot drift. If the UI change is intended, regenerate with `cd web && npx playwright test --project=readme --update-snapshots --retries=0 --workers=1`, review the changed PNG and commit it in the same PR (docs/development/browser-e2e.md, README images).";

// This block runs before the captures. A capture of a missing PNG writes the actual image into
// docs/assets/screenshots (default update mode), so checking the disk afterwards would hide the gap.
test.describe("README screenshot references", () => {
  test("README references, committed PNGs and the images registry match one-to-one", () => {
    const readme = readFileSync(README, "utf8");
    const referenced = [...readme.matchAll(/!\[[^\]]*\]\(docs\/assets\/screenshots\/([^)\s]+\.png)\)/g)].map((m) => m[1]);
    // Every mention of the folder must be one of those markdown images. An HTML <img>, a link or a
    // reference definition is a mention that is not counted, so it fails here instead of hiding a PNG.
    const mentions = [...readme.matchAll(/docs\/assets\/screenshots\/[^\s"'<>()[\]]*/g)].map((m) => m[0]);
    const onDisk = existsSync(SCREENSHOT_DIR) ? readdirSync(SCREENSHOT_DIR).filter((f) => f.endsWith(".png")) : [];
    const registered = images.map((i) => i.file);
    expect(referenced.length, "README image references").toBeGreaterThan(0);

    const problems: string[] = [];
    if (mentions.length !== referenced.length) {
      problems.push(
        `README.md mentions docs/assets/screenshots ${mentions.length} time(s), but only ${referenced.length} are markdown images. Write each README screenshot as ![alt text](docs/assets/screenshots/<name>.png), with no HTML <img>, link or other syntax. Found: ${mentions.join(", ")}`,
      );
    }
    for (const file of duplicates(referenced)) problems.push(`${file}: referenced more than once in README.md. Reference each screenshot once.`);
    for (const file of duplicates(registered)) problems.push(`${file}: has more than one entry in the images registry. Keep one entry per PNG.`);

    const referencedSet = new Set(referenced);
    const diskSet = new Set(onDisk);
    const registeredSet = new Set(registered);
    for (const file of new Set([...referenced, ...onDisk, ...registered])) {
      if (!diskSet.has(file)) {
        problems.push(`${file}: missing from docs/assets/screenshots. Regenerate it (docs/development/browser-e2e.md, README images), or remove its README reference and images entry.`);
      }
      if (!referencedSet.has(file)) {
        problems.push(`${file}: not referenced from README.md. Add ![alt text](docs/assets/screenshots/${file}) to the README, or delete the PNG and its images entry.`);
      }
      if (!registeredSet.has(file)) {
        problems.push(`${file}: no entry in the images registry (web/tests-e2e/readme.spec.ts). Add { file, width, appearance, screen } there and regenerate the PNG, or delete the PNG and its README reference.`);
      }
    }
    expect(
      problems,
      "README screenshots must match one-to-one: README.md references, PNGs in docs/assets/screenshots and the images registry in readme.spec.ts. See docs/development/browser-e2e.md (README images).",
    ).toEqual([]);
  });

  test("every README screenshot has alt text", () => {
    const readme = readFileSync(README, "utf8");
    const withoutAlt = [...readme.matchAll(/!\[([^\]]*)\]\(docs\/assets\/screenshots\/[^)]+\)/g)].filter((m) => m[1].trim() === "");
    expect(withoutAlt.map((m) => m[0]), "screenshots without alt text").toEqual([]);
  });
});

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
    await captureChecked(page, size, image.file.replace(/\.png$/, ""), { callId, hint: DRIFT_HINT });
  });
}
