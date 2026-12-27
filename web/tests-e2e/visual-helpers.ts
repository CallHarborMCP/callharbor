import AxeBuilder from "@axe-core/playwright";
import { expect, type Locator, type Page } from "@playwright/test";
import { ensureRecordingOn, setRecording } from "./visual-session";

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

// Object.keys returns strings, so the name type is the string form of each key (for example "390").
export type WidthName = `${keyof typeof widths}`;

/**
 * The tolerated number of differing pixels, with Playwright's default colour threshold. A ratio grows
 * with the page: at 0.2% a 1440 by 2000 page allowed about 5,000 pixels, enough to hide a moved
 * control, so the budget is absolute. It is 20 because two clean local runs measured 0 differing
 * pixels. CI runs the same pinned image on a different host CPU, where Skia's SIMD paths can change
 * anti-aliasing slightly, so the budget leaves room for that. One changed short word or digit changes
 * about 30 to 90 pixels, so 20 still catches it. Do not raise it to make a diff pass.
 */
export const maxDiffPixels = 20;

/**
 * Opens Settings and waits until the recording section has loaded. The section fetches its
 * preference separately from the heading, and shows "Loading recording setting..." until then. A
 * capture taken during that fetch catches a different layout, so it waits for the loaded switch, the
 * final busy state and the animations to end.
 */
export async function openSettingsSettled(page: Page, recording: "on" | "off" = "on") {
  // Set the precondition first, through the API, so the page loads the requested state.
  if (recording === "on") await ensureRecordingOn(page);
  else await setRecording(page, false);
  await page.reload();
  // The recording switch lives on its own sub-page, so this goes there directly.
  await settleSettingsPage(page, "/settings/recording", async () => {
    await expect(page.getByRole("heading", { level: 2, name: "Call recording" })).toBeVisible();
    await expect(page.getByRole("switch", { name: "Record my calls" })).toBeVisible();
    await expect(page.getByText("Loading recording setting...")).toHaveCount(0);
    // The requested state is asserted here, so a capture can never show a state a spec before it left behind.
    const on = recording === "on";
    if (on) await expect(page.getByRole("switch", { name: "Record my calls" })).toBeChecked();
    else await expect(page.getByRole("switch", { name: "Record my calls" })).not.toBeChecked();
    await expect(page.getByText(on ? "Recording on" : "Recording off", { exact: true })).toBeVisible();
  });
}

/**
 * Opens the Appearance settings page (/settings) and waits until its theme, preset, accent and density
 * controls are in the document. The recording preference is not part of this page, so no precondition is set.
 */
export async function openAppearanceSettled(page: Page) {
  await settleSettingsPage(page, "/settings", async () => {
    await expect(page.getByRole("heading", { level: 2, name: "Appearance" })).toBeVisible();
    await expect(page.getByRole("group", { name: "Theme", exact: true })).toBeVisible();
    await expect(page.getByRole("group", { name: "Design preset", exact: true })).toBeVisible();
    await expect(page.getByRole("group", { name: "Accent color", exact: true })).toBeVisible();
    await expect(page.getByRole("link", { name: "Appearance", exact: true })).toHaveAttribute("aria-current", "page");
  });
}

/**
 * The shared part of opening a settings sub-page: navigate, wait for the Settings heading and the
 * page's own checks, then wait for no page to be busy and for animations to finish.
 */
async function settleSettingsPage(page: Page, path: string, ready: () => Promise<void>) {
  await page.goto(path);
  await expect(page.getByRole("heading", { level: 1, name: "Settings" })).toBeVisible();
  await ready();
  await expect(page.locator("[aria-busy='true']")).toHaveCount(0);
  await page.evaluate(() => Promise.all(document.getAnimations().map((a) => a.finished)));
}

/**
 * Waits until the page height is the same across three consecutive animation frames. Late layout
 * changes move everything below them, so a capture or a click made before this can see a different
 * scroll position. The poll times out after 10 seconds.
 */
export async function waitForStableHeight(page: Page) {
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
 * Checks the call recording player when the page has one. A page with no player (a call with no
 * recording, or any non-call screen) returns at once. A page with a player must name its call id,
 * so the duration is checked against that call's own metadata.
 *
 * The player is Chromium's native audio control, which the product does not style. The product
 * renders it with preload="metadata", so the browser buffers only part of the file, and the progress
 * track paints the buffered part. How much is buffered depends on network timing, which made the
 * same page differ by 250 to 320 pixels between runs. The fix is a playback fill (see below): the
 * whole file is buffered before the capture, so the track is the same on every run and the player is
 * captured unmasked. The playback is a test-time step only, and the product's markup and styles are
 * unchanged.
 */
export async function checkRecordingPlayer(page: Page, callId: string | undefined) {
  // Only the product's recording section. The prototype pages have their own audio controls, which
  // are not part of the product and are captured by their own spec.
  const player = page.getByRole("region", { name: "Recording", exact: true }).getByLabel("Call recording", { exact: true });
  if ((await player.count()) === 0) return;
  if (!callId) throw new Error("this capture shows a recording player, so it must name its call id (captureChecked options.callId)");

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

  // Fill the buffer by playing the file through at 16x, muted, then rewind to 0:00. Chromium stops
  // buffering ahead of a paused element, so a paused load never buffers the whole file (measured: it
  // stopped at 100 of 134 seconds). Playback fills it: the 134 second recording takes about 8.5 seconds.
  // The element's src is the product's own, and the reset restores its muted state and rate.
  await player.evaluate(async (el: HTMLAudioElement) => {
    el.muted = true;
    el.playbackRate = 16;
    await el.play();
    if (!el.ended) {
      await new Promise<void>((resolve, reject) => {
        const timer = setTimeout(() => reject(new Error("playback did not reach the end")), 15_000);
        el.addEventListener("ended", () => { clearTimeout(timer); resolve(); }, { once: true });
      });
    }
    el.currentTime = 0;
    await new Promise<void>((resolve) => el.addEventListener("seeked", () => resolve(), { once: true }));
    el.playbackRate = 1;
    el.muted = false;
  });
  const buffer = await player.evaluate((el: HTMLAudioElement) => ({
    duration: el.duration,
    paused: el.paused,
    time: el.currentTime,
    seeking: el.seeking,
    ranges: Array.from({ length: el.buffered.length }, (_, i) => [el.buffered.start(i), el.buffered.end(i)]),
  }));
  expect(buffer.ranges.length, `buffered ranges ${JSON.stringify(buffer.ranges)}`).toBe(1);
  expect(buffer.ranges[0][0], "buffer starts at 0").toBe(0);
  expect(buffer.ranges[0][1], "buffer reaches the end of the file").toBeGreaterThanOrEqual(buffer.duration - 0.05);
  expect(buffer.paused, "player is paused after the fill").toBe(true);
  expect(buffer.time, "playhead is at 0:00").toBe(0);
  expect(buffer.seeking, "the rewind has finished").toBe(false);

  // The duration the audio element reports must match the seeded recording's metadata.
  const meta = await page.request.get(`/api/v1/calls/${encodeURIComponent(callId)}/recording`);
  expect(meta.status(), "recording metadata").toBe(200);
  const { duration_ms } = (await meta.json()) as { duration_ms: number };
  const seconds = await player.evaluate((el: HTMLAudioElement) => el.duration);
  expect(Math.abs(seconds - duration_ms / 1000), `audio duration ${seconds}s against seeded ${duration_ms}ms`).toBeLessThanOrEqual(1);

  // The product's visible duration uses m:ss, the same as the clock in detailFormat.ts.
  const total = Math.floor(duration_ms / 1000);
  const shown = `${Math.floor(total / 60)}:${String(total % 60).padStart(2, "0")}`;
  await expect(
    page.locator(".ch-recording-facts > div", { has: page.locator("dt", { hasText: /^Duration$/ }) }).locator("dd"),
  ).toHaveText(shown);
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
  options: { mask?: Locator[]; viewportOnly?: boolean; callId?: string; hint?: string } = {},
) {
  await expectViewport(page, size.width, size.height);
  await expectNoHorizontalScroll(page);
  await expectNoSeriousA11y(page);
  // A captured recording player is checked and fully buffered first, so it is not masked.
  await checkRecordingPlayer(page, options.callId);
  // A web font that finishes loading after the first paint reflows the text, so the capture waits
  // for the document's font set to settle.
  await page.evaluate(() => document.fonts.ready);
  // A backstop for layout that still changes after the named waits. The named waits in each spec
  // remain the primary guard, so this only catches a change they do not name.
  await waitForStableHeight(page);
  // The phone top bar is sticky and the Menu panel is closed at phone widths, so a full-page capture
  // needs no adjustment: the bar sits at the top of the page and the panel is not drawn.
  // A hint is prepended to a failure message, so a caller can say how to fix a drift.
  await expect(page, options.hint).toHaveScreenshot(`${name}.png`, {
    fullPage: !options.viewportOnly,
    animations: "disabled",
    caret: "hide",
    scale: "css",
    maxDiffPixels,
    // Only values that change between runs are masked, each by its caller: per-run client ids, grant
    // dates, and the session counts. The recording player is not masked (see checkRecordingPlayer).
    mask: options.mask ?? [],
  });
}
