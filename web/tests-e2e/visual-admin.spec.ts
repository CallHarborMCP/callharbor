import { expect, test, type Page } from "@playwright/test";
import { captureChecked, widths, type WidthName } from "./visual-helpers";
import { EMPTY_USER, ROOT_USERNAME, VISUAL_USER, visualPassword } from "./visual-fixture";
import { DARK, LIGHT, openDashboardAllTime, type Appearance } from "./visual-session";

const WIDTH_NAMES = Object.keys(widths) as WidthName[];

// Administration screens on the visual server, signed in as root. They capture the users
// list and the audit log, and the empty state for a user who has no calls.
//
// Masks: the audit Resource id <code> holds the target's random user id, so only that <code> is
// masked, in both the 1440 table and the 390 card. The users
// table's session and connected-app counts change with each run's sign-ins, so they are masked.
// The empty-state user has a fixed name, so its header is not masked.
//
// Dashboard captures here use "All time", never "Last 7 days", which depends on the live clock.
// The audit capture uses a window at the fixed seed clock, so it never depends on the live clock.

const ADMIN_TIMEOUT_MS = 60_000;

async function signInAsRoot(page: Page) {
  await page.goto("/");
  await expect(page.getByRole("heading", { level: 1, name: "Sign in to CallHarbor" })).toBeVisible();
  await page.getByLabel("Username").fill(ROOT_USERNAME);
  await page.getByLabel("Password", { exact: true }).fill(visualPassword("root"));
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(page.getByText(`Signed in as ${ROOT_USERNAME} (administrator)`)).toBeVisible();
}

async function openAdminArea(page: Page, label: string) {
  await page.getByRole("navigation", { name: "Sections" }).getByRole("button", { name: "Administration", exact: true }).click();
  await page.getByRole("navigation", { name: "Administration sections" }).getByRole("link", { name: label, exact: true }).click();
  await expect(page.getByRole("heading", { level: 1, name: label })).toBeVisible();
}

/** Applies an appearance for the signed-in administrator through the real preferences API. */
async function applyRootAppearance(page: Page, appearance: Appearance) {
  const session = await page.request.get("/api/session");
  const { csrf_token } = (await session.json()) as { csrf_token: string };
  const saved = await page.request.put("/api/preferences/appearance", {
    headers: { "X-CSRF-Token": csrf_token },
    data: appearance,
  });
  expect(saved.status(), "save administrator appearance").toBe(200);
  await page.reload();
  await expect(page.getByText(`Signed in as ${ROOT_USERNAME} (administrator)`)).toBeVisible();
}

test.describe("administration screens on the visual server", () => {
  test.setTimeout(ADMIN_TIMEOUT_MS);

  // Every width in light: the users table at 1024 and up, and the card list below it.
  for (const width of WIDTH_NAMES) {
    test(`admin users at ${width}px, light`, async ({ page }) => {
      await page.setViewportSize(widths[width]);
      await signInAsRoot(page);
      await applyRootAppearance(page, LIGHT);
      await openAdminArea(page, "Users");
      await captureChecked(page, widths[width], `admin-users-light-${width}`, { mask: sessionCounts(page) });
    });
  }

  // Dark users at 1440 stays as the desktop dark reference; the other widths are light only.
  test("admin users in dark at 1440px", async ({ page }) => {
    await page.setViewportSize(widths[1440]);
    await signInAsRoot(page);
    await applyRootAppearance(page, DARK);
    await openAdminArea(page, "Users");
    await captureChecked(page, widths[1440], "admin-users-dark-1440", { mask: sessionCounts(page) });
  });

  // Regression: the Create user and password reset forms once rendered their labels inline beside
  // the inputs, because the forms had no form classes. Each label must sit above its input.
  test("admin user forms put labels above their inputs at 390px", async ({ page }) => {
    await page.setViewportSize(widths[390]);
    await signInAsRoot(page);
    await applyRootAppearance(page, LIGHT);
    await openAdminArea(page, "Users");
    for (const name of ["Username", "Initial password", "Role"]) {
      const label = await page.getByText(name, { exact: true }).first().boundingBox();
      const input = await page.getByLabel(name, { exact: true }).first().boundingBox();
      expect(label && input, `${name} is rendered`).toBeTruthy();
      expect(input!.y, `${name} control is below its label`).toBeGreaterThanOrEqual(label!.y + label!.height - 1);
    }
  });

  // Regression: long unbreakable ids (the Resource column) must not overflow their cells. The
  // table wraps in a scrolling region, so content that is too wide scrolls inside the region.
  // A cell whose content is wider than its box would overlap the next column. Phones show the
  // events as cards instead, which have no table cells, so the check runs at the table widths.
  for (const width of [900, 1024, 1440] as const) {
    test(`audit cells hold their content without overflow at ${width}px`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await signInAsRoot(page);
      await applyRootAppearance(page, LIGHT);
      await openAdminArea(page, "Audit log");
      await expect(page.getByRole("table")).toBeVisible();
      const overflowing = await page.getByRole("table").locator("tbody td").evaluateAll((cells) =>
        cells
          .filter((td) => td.scrollWidth > td.clientWidth + 1)
          .map((td) => (td.textContent ?? "").trim().slice(0, 60)),
      );
      expect(overflowing, "audit cells whose content is wider than the cell").toEqual([]);
    });
  }

  // The type word ("user") sits before the id in the Resource cell. The id is an inline-block, so its
  // box must not cover the word: the word's text range and the id's box must not intersect. The check
  // runs on whichever layout is shown at each width (the table, or the phone cards).
  for (const width of WIDTH_NAMES) {
    test(`audit resource type stays outside the id box at ${width}px`, async ({ page }) => {
      await page.setViewportSize(widths[width]);
      await signInAsRoot(page);
      await applyRootAppearance(page, LIGHT);
      await openAdminArea(page, "Audit log");
      await filterToSeededEvent(page);
      const boxes = await page.evaluate(() => {
        const code = Array.from(document.querySelectorAll("code")).find((c) => /^usr_/.test(c.textContent ?? "")) as HTMLElement | undefined;
        if (!code) return null;
        const holder = code.parentElement as HTMLElement;
        const word = Array.from(holder.childNodes).find((n) => n.nodeType === Node.TEXT_NODE && (n.textContent ?? "").trim() !== "") as Text | undefined;
        if (!word) return null;
        const range = document.createRange();
        range.selectNodeContents(word);
        const text = Array.from(range.getClientRects()).map((r) => ({ left: r.left, right: r.right, top: r.top, bottom: r.bottom }));
        const id = code.getBoundingClientRect();
        return {
          word: word.textContent?.trim() ?? "",
          text,
          id: { left: id.left, right: id.right, top: id.top, bottom: id.bottom },
          idScrollWidth: code.scrollWidth,
          idClientWidth: code.clientWidth,
          scrollWidth: document.documentElement.scrollWidth,
          clientWidth: document.documentElement.clientWidth,
        };
      });
      expect(boxes, "the audit id and its type word are rendered").not.toBeNull();
      expect(boxes!.word, "type word before the id").toBe("user");
      expect(boxes!.scrollWidth, "no horizontal page scroll").toBeLessThanOrEqual(boxes!.clientWidth);
      // The id's own content fits its box, so the id is not clipped.
      expect(boxes!.idScrollWidth, "the id's content is not clipped").toBeLessThanOrEqual(boxes!.idClientWidth + 1);
      for (const r of boxes!.text) {
        const intersects = r.left < boxes!.id.right && r.right > boxes!.id.left && r.top < boxes!.id.bottom && r.bottom > boxes!.id.top;
        expect(intersects, `the word "user" (${JSON.stringify(r)}) must not intersect the id box (${JSON.stringify(boxes!.id)})`).toBe(false);
      }
    });
  }

  // The same single seeded event at every width: the table from 1024 up, and the card list below
  // it (the product switches layout at its phone breakpoint). The only per-run value is the
  // target's random id, in its <code>, so that is the only mask at every width.
  for (const width of WIDTH_NAMES) {
    test(`admin audit log at ${width}px, light`, async ({ page }) => {
      await page.setViewportSize(widths[width]);
      await signInAsRoot(page);
      await applyRootAppearance(page, LIGHT);
      await openAdminArea(page, "Audit log");
      await filterToSeededEvent(page);
      await captureChecked(page, widths[width], `admin-audit-light-${width}`, {
        mask: [page.locator("code").filter({ hasText: /^usr_/ })],
      });
    });
  }

  // The cell texts of the same row are asserted as text, so the table is covered without an image
  // alone. Its column layout is not compared pixel by pixel here.
  test("audit events show the seeded row's cell texts at 1440px", async ({ page }) => {
    await page.setViewportSize(widths[1440]);
    await signInAsRoot(page);
    await applyRootAppearance(page, LIGHT);
    await openAdminArea(page, "Audit log");
    await filterToSeededEvent(page);
    const row = page.getByRole("table").getByRole("row").nth(1);
    const cells = row.getByRole("cell");
    await expect(cells.nth(0)).toContainText("Nov 28, 2026, 12:00 PM");
    await expect(cells.nth(1)).toHaveText(VISUAL_USER);
    await expect(cells.nth(2)).toHaveText(VISUAL_USER);
    await expect(cells.nth(3)).toHaveText("recording.preference_changed");
    await expect(cells.nth(5)).toHaveText("Success");
  });

});

/**
 * Filters the audit log to the one event the showcase seeder writes: recording.preference_changed
 * for maya.chen at the seed clock. The window is the seed clock only. visual-states.spec.ts also
 * turns recording off for maya.chen, at the live clock, which the window excludes.
 */
async function filterToSeededEvent(page: Page) {
  await page.getByLabel("Action", { exact: true }).fill("recording.preference_changed");
  await page.getByLabel("Target", { exact: true }).selectOption({ label: VISUAL_USER });
  await page.getByLabel("From", { exact: true }).fill("2026-11-28T11:00");
  await page.getByLabel("To", { exact: true }).fill("2026-11-28T13:00");
  await page.getByRole("button", { name: "Apply filters", exact: true }).click();
  // The filter is in the URL once applied, the list has finished loading, and exactly one row or card
  // is shown. Waiting for each one means the capture cannot run between the filter and its result.
  await expect(page).toHaveURL(/[?&]action=recording\.preference_changed(&|$)/);
  await expect(page.getByRole("status").filter({ hasText: "Loading audit events" })).toHaveCount(0);
  await expect(page.locator("table tbody tr, ul[aria-label='Audit events'] > li")).toHaveCount(1);
  await expect(page.getByText("recording.preference_changed", { exact: true })).toHaveCount(1);
  // The filter's focus ring would be captured in the Action field, so focus moves to the page
  // body before the image. The control keeps its value; only the ring is removed.
  await page.locator("body").click({ position: { x: 1, y: 1 } });
}

/**
 * The session and connected-app counts. They reflect each run's sign-ins. The table shows them in
 * columns four and five; the phone layout shows them as definition values in each user's card.
 */
function sessionCounts(page: Page) {
  return [
    page.locator("table tbody tr td:nth-child(4), table tbody tr td:nth-child(5), .ch-profile-facts dd"),
  ];
}

test.describe("empty state for a user with no calls", () => {
  // EMPTY_USER is created once by visual-setup.spec.ts, so the empty dashboard and calls list are
  // a real, fresh account. The specs here only sign in as it.
  for (const width of [390, 1440] as const) {
    test(`dashboard with no calls at ${width}px`, async ({ page }) => {
      await page.setViewportSize(widths[width]);
      await signInAs(page, EMPTY_USER, visualPassword(EMPTY_USER));
      await applyEmptyAppearance(page);
      // The dashboard defaults to "Last 7 days", which is computed from the live clock. Baselines use
      // All time only, so the window is switched before the capture.
      await page.getByRole("button", { name: "Dashboard", exact: true }).click();
      await openDashboardAllTime(page);
      await expect(page.getByText("No calls yet. Calls placed through MCP or the API appear here.")).toBeVisible();
      await captureChecked(page, widths[width], `empty-dashboard-${width}`);
    });

    test(`calls list with no calls at ${width}px`, async ({ page }) => {
      await page.setViewportSize(widths[width]);
      await signInAs(page, EMPTY_USER, visualPassword(EMPTY_USER));
      await applyEmptyAppearance(page);
      await page.getByRole("button", { name: "Calls", exact: true }).click();
      await expect(page.getByRole("heading", { level: 1, name: "Calls" })).toBeVisible();
      await expect(page.getByText("No calls yet.", { exact: true })).toBeVisible();
      await captureChecked(page, widths[width], `empty-calls-${width}`);
    });
  }
});

async function signInAs(page: Page, username: string, password: string) {
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "Sign in to CallHarbor" })).toBeVisible();
  await page.getByLabel("Username").fill(username);
  await page.getByLabel("Password", { exact: true }).fill(password);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(page.getByText(`Signed in as ${username} (user)`)).toBeVisible();
}

/** The empty user's appearance is set to the default light, so the image does not depend on a prior run. */
async function applyEmptyAppearance(page: Page) {
  const session = await page.request.get("/api/session");
  const { csrf_token } = (await session.json()) as { csrf_token: string };
  const saved = await page.request.put("/api/preferences/appearance", {
    headers: { "X-CSRF-Token": csrf_token },
    data: LIGHT,
  });
  expect(saved.status(), "save empty-user appearance").toBe(200);
  await page.reload();
}
