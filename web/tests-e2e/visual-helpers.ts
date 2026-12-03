import AxeBuilder from "@axe-core/playwright";
import { expect, type Locator, type Page } from "@playwright/test";
import { ensureRecordingOn } from "./visual-session";

// Shared checks for the visual regression projects. Every screenshot in those
// projects goes through captureChecked, so the viewport, overflow and accessibility
// checks run for each state before its image is compared.

/** Viewports the visual matrix covers. Each width is asserted before its capture. */
export const widths = {
  320: { width: 320, height: 720 },
  360: { width: 360, height: 780 },
  390: { width: 390, height: 844 },
  768: { width: 768, height: 1024 },
  1024: { width: 1024, height: 768 },
  1440: { width: 1440, height: 900 },
} as const;

export type WidthName = keyof typeof widths;

/**
 * The tolerated number of differing pixels, with Playwright's default colour threshold. A
 * ratio grows with the page: at 0.2% a 1440 by 2000 page allowed about 5,000 pixels, enough to
 * hide a moved control. An absolute budget keeps the same margin on every capture.
 * MEASURED_NOISE_PIXELS below records the largest difference seen between two identical runs.
 */
export const maxDiffPixels = 100;
/** Largest run-to-run difference measured on an identical build, in pixels. See browser-e2e.md. */
export const MEASURED_NOISE_PIXELS = 0;

/**
 * Opens Settings and waits until the recording section has loaded. The section fetches its
 * preference separately from the heading, and shows "Loading recording setting..." until then. A
 * capture taken during that fetch catches a different layout, so it waits for the loaded switch, the
 * final busy state and the animations to end.
 */
export async function openSettingsSettled(page: Page) {
  // Set the precondition first, through the API, so the page loads the seeded state.
  await ensureRecordingOn(page);
  await page.reload();
  await page.getByRole("button", { name: "Settings", exact: true }).click();
  await expect(page.getByRole("heading", { level: 2, name: "Appearance" })).toBeVisible();
  await expect(page.getByRole("switch", { name: "Record my calls" })).toBeVisible();
  await expect(page.locator("[aria-busy='true']")).toHaveCount(0);
  await expect(page.getByText("Loading recording setting...")).toHaveCount(0);
  // The seeded state is recording on. Asserting it here means a capture can never show a state a
  // spec before it left behind.
  await expect(page.getByRole("switch", { name: "Record my calls" })).toBeChecked();
  await expect(page.getByText("Recording on", { exact: true })).toBeVisible();
  await page.evaluate(() => Promise.all(document.getAnimations().map((a) => a.finished)));
}

/**
 * Waits until the recording section of a call detail has settled. Its metadata loads in its own
 * request, and the audio element then takes its real controls size, so a capture during either step
 * changes the text and player height. The wait ends when the loading note is gone and the audio
 * metadata is loaded.
 */
export async function waitForRecordingSettled(page: Page) {
  // The call detail loads five sections in separate requests: the call, its brief, its transcript,
  // its timeline and its recording. Each shows a loading note until it arrives, and the page height
  // changes as each one fills in. The transcript is the last of them, so the capture waits for every
  // note to clear and for the transcript's turns and the timeline's events to be in the document.
  for (const note of ["Loading call…", "Loading brief…", "Loading transcript…", "Loading timeline…", "Loading recording…"]) {
    await expect(page.getByText(note, { exact: true })).toHaveCount(0);
  }
  await expect(page.locator("[aria-busy='true']")).toHaveCount(0);
  const audio = page.getByLabel("Call recording", { exact: true });
  await expect(audio).toBeVisible();
  await expect
    .poll(() => audio.evaluate((el: HTMLAudioElement) => el.readyState >= HTMLMediaElement.HAVE_METADATA))
    .toBe(true);
  await page.evaluate(() => Promise.all(document.getAnimations().map((a) => a.finished)));
}

/**
 * Checks the call recording player when the page has one, and returns the locator to mask in the
 * capture. A call with no recording has no player, so this returns no masks.
 *
 * The mask is needed because the player is Chromium's native audio control, which the product does
 * not style. With preload="metadata" the browser fetches the file in ranges, and the progress track
 * paints whatever part it has buffered. How much that is when the capture runs depends on network
 * timing, so the same page produced diffs of 250 to 320 pixels on the track between runs. A wait
 * cannot fix that, so the player is masked, and the assertions below cover what the mask hides:
 * its presence and controls, its size and fit, its duration against the seeded recording, and the
 * duration the product shows.
 */
export async function checkRecordingPlayer(page: Page): Promise<Locator[]> {
  // Only the product's recording section. The prototype pages have their own audio controls, which
  // are not part of the product and are masked or captured by their own spec.
  const player = page.getByRole("region", { name: "Recording" }).getByLabel("Call recording", { exact: true });
  if ((await player.count()) === 0) return [];

  await expect(player).toBeVisible();
  await expect.poll(() => player.evaluate((el: HTMLAudioElement) => el.controls)).toBe(true);

  // The control must be at least the product's touch target (--control-min, 44px) tall.
  const box = await player.boundingBox();
  expect(box?.height ?? 0, "player height in px").toBeGreaterThanOrEqual(44);

  // The player fills its column and stays inside it, so it cannot overflow on a narrow screen.
  const fit = await player.evaluate((el: HTMLAudioElement) => {
    const parent = el.parentElement;
    if (!parent) return null;
    const style = getComputedStyle(parent);
    const inner = parent.clientWidth - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight);
    const rect = el.getBoundingClientRect();
    return { width: rect.width, inner, right: rect.right, parentRight: parent.getBoundingClientRect().right };
  });
  expect(fit, "player has a containing column").not.toBeNull();
  expect(Math.abs((fit?.width ?? 0) - (fit?.inner ?? 0)), "player width against its column").toBeLessThanOrEqual(1);
  expect(fit?.right ?? 0, "player right edge against its column").toBeLessThanOrEqual((fit?.parentRight ?? 0) + 1);

  // The duration the audio element reports must match the seeded recording's metadata.
  const callId = decodeURIComponent(new URL(page.url()).pathname.split("/").pop() ?? "");
  const meta = await page.request.get(`/api/v1/calls/${encodeURIComponent(callId)}/recording`);
  expect(meta.status(), "recording metadata").toBe(200);
  const { duration_ms } = (await meta.json()) as { duration_ms: number };
  await expect
    .poll(() => player.evaluate((el: HTMLAudioElement) => el.readyState >= HTMLMediaElement.HAVE_METADATA))
    .toBe(true);
  const seconds = await player.evaluate((el: HTMLAudioElement) => el.duration);
  expect(Math.abs(seconds - duration_ms / 1000), `audio duration ${seconds}s against seeded ${duration_ms}ms`).toBeLessThanOrEqual(1);

  // The product's visible duration uses m:ss, the same as the clock in detailFormat.ts.
  const total = Math.floor(duration_ms / 1000);
  const shown = `${Math.floor(total / 60)}:${String(total % 60).padStart(2, "0")}`;
  await expect(
    page.locator(".ch-recording-facts > div", { has: page.locator("dt", { hasText: /^Duration$/ }) }).locator("dd"),
  ).toHaveText(shown);

  return [player];
}

/** Fails unless the page is exactly the viewport size the test asked for. */
export async function expectViewport(page: Page, width: number, height: number) {
  const size = await page.evaluate(() => ({ w: window.innerWidth, h: window.innerHeight }));
  expect(size, `viewport ${width}x${height}`).toEqual({ w: width, h: height });
}

/** Fails unless the document is no wider than the window, so no horizontal scroll exists. */
export async function expectNoHorizontalScroll(page: Page) {
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
  );
  expect(overflow, "horizontal overflow in px").toBeLessThanOrEqual(0);
}

/**
 * Fails on any critical or serious WCAG 2.2 A/AA violation (wcag2a, wcag2aa, wcag21a,
 * wcag21aa, wcag22aa). Moderate and minor findings are not gating, but the failure
 * message carries the full axe JSON for any serious one.
 */
export async function expectNoSeriousA11y(page: Page) {
  const results = await new AxeBuilder({ page })
    .withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"])
    .analyze();
  const serious = results.violations.filter((v) => v.impact === "critical" || v.impact === "serious");
  expect(serious, JSON.stringify(serious, null, 2)).toEqual([]);
}

/**
 * Runs every check for one captured state, then compares a full-page screenshot.
 * The checks run first, so a state that is wrong fails with its reason, not as a
 * image diff. Animations are disabled by Playwright and the caret is hidden. The
 * CSS pixel scale keeps the image size the same on any device scale factor.
 */
export async function captureChecked(
  page: Page,
  size: { width: number; height: number },
  name: string,
  options: { mask?: Locator[]; viewportOnly?: boolean } = {},
) {
  await expectViewport(page, size.width, size.height);
  await expectNoHorizontalScroll(page);
  await expectNoSeriousA11y(page);
  // The recording player is masked in every capture where it appears, and its checks run here.
  const playerMask = await checkRecordingPlayer(page);
  // A web font that finishes loading after the first paint reflows the text, so the capture waits
  // for the document's font set to settle.
  await page.evaluate(() => document.fonts.ready);
  // A backstop for layout that still changes after the named waits: the capture waits until the
  // page height is the same across three consecutive animation frames. The named waits in each spec
  // remain the primary guard, so this only catches a change they do not name.
  await expect
    .poll(
      () =>
        page.evaluate(
          () =>
            new Promise<boolean>((resolve) => {
              let last = document.documentElement.scrollHeight;
              let stable = 0;
              const tick = () => {
                const now = document.documentElement.scrollHeight;
                stable = now === last ? stable + 1 : 0;
                last = now;
                if (stable >= 3) resolve(true);
                else requestAnimationFrame(tick);
              };
              requestAnimationFrame(tick);
            }),
        ),
      { timeout: 10_000 },
    )
    .toBe(true);
  // On phones the primary navigation is a fixed bar at the bottom of the viewport. In a tall
  // full-page capture that bar would sit at the first screen's position and cover the content, so
  // setPhoneNavPosition makes it static for the capture. It does this only when the page is taller
  // than the viewport. The rule is removed after the capture.
  const phoneNav = size.width <= 768 && !options.viewportOnly;
  if (phoneNav) await setPhoneNavPosition(page, "static");
  try {
    await expect(page).toHaveScreenshot(`${name}.png`, {
      fullPage: !options.viewportOnly,
      animations: "disabled",
      caret: "hide",
      scale: "css",
      maxDiffPixels,
      // Only values that change between runs are masked: per-run client ids and grant dates, and the
      // native recording player, whose buffered range depends on network timing (see checkRecordingPlayer).
      mask: [...(options.mask ?? []), ...playerMask],
    });
  } finally {
    if (phoneNav) await setPhoneNavPosition(page, null);
  }
}

/**
 * Sets the phone navigation's position inline, or clears the inline value when given null.
 * Used around any full-page capture at phone width, including the README captures.
 *
 * A static navigation is needed only when the document is taller than the viewport. On a page
 * that fits, the fixed bar covers nothing, so the product's own layout is captured unchanged.
 */
export async function setPhoneNavPosition(page: Page, value: "static" | null) {
  await page.evaluate((position) => {
    const nav = document.querySelector<HTMLElement>(".ch-sidebar");
    if (!nav) return;
    if (position === null) {
      nav.style.removeProperty("position");
      nav.style.removeProperty("align-self");
      nav.parentElement?.style.removeProperty("align-content");
    } else {
      if (document.documentElement.scrollHeight <= window.innerHeight) return;
      nav.style.setProperty("position", position, "important");
      // The shell is a grid that stretches its items to the height of the main column. Once the
      // navigation is in flow, that stretch makes it as tall as a short page, which leaves an
      // empty band under its links. align-self keeps it at its own height.
      nav.style.setProperty("align-self", "start", "important");
      // The shell's min-height is the viewport, so on a short page its spare height is shared out
      // between the two grid rows, and the navigation's row grows with it. Packing the rows at the
      // start keeps the navigation at its own height.
      nav.parentElement?.style.setProperty("align-content", "start", "important");
    }
  }, value);
}
