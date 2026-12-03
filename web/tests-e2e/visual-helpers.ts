import AxeBuilder from "@axe-core/playwright";
import { expect, type Locator, type Page } from "@playwright/test";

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
 * The tolerated fraction of differing pixels. A full-page capture at 1440 by 900 is
 * over a million pixels, so 0.2% still allows about two thousand differing pixels.
 * That margin covers sub-pixel anti-aliasing noise from the pinned container, and it
 * is still far too small for a moved control, a changed word or a shifted column,
 * which change hundreds of pixels at once.
 */
export const maxDiffPixelRatio = 0.002;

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
      maxDiffPixelRatio,
      // Only values generated per run are masked, such as random client ids and user names.
      mask: options.mask,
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
