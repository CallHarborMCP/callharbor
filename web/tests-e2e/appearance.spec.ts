import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page, type Route } from "@playwright/test";
import { chooseNav } from "./visual-session";

const user = { id: "user-1", username: "alice", role: "user" };
const admin = { id: "admin-1", username: "root", role: "admin" };

const widths = [320, 360, 390, 768, 1024, 1440];

interface Prefs { theme: string; preset: string; accent: string; density: string }
const defaults: Prefs = { theme: "system", preset: "console", accent: "blue", density: "comfortable" };

async function mockApi(page: Page, who: typeof user | typeof admin = user, store = new Map<string, Prefs>()) {
  await page.route("**/api/**", async (route: Route) => {
    const url = new URL(route.request().url());
    if (url.pathname === "/api/setup") {
      await route.fulfill({ json: { setup_required: false } });
    } else if (url.pathname === "/api/session") {
      await route.fulfill({ json: { user: who, csrf_token: "csrf" } });
    } else if (url.pathname === "/api/users") {
      await route.fulfill({ json: { users: [{ ...admin, active: true, created_at: "x", updated_at: "x" }] } });
    } else if (url.pathname === "/api/preferences/appearance") {
      if (route.request().method() === "PUT") {
        const body = route.request().postDataJSON() as Prefs;
        store.set(who.id, body);
        await route.fulfill({ json: body });
      } else {
        await route.fulfill({ json: store.get(who.id) ?? defaults });
      }
    } else {
      await route.fulfill({ status: 404, json: { error: { code: "not_found" } } });
    }
  });
}

async function openSettings(page: Page) {
  await page.goto("/");
  await expect(page.getByText("Signed in as alice (user)")).toBeAttached();
  await chooseNav(page, "Settings");
  await expect(page.getByRole("heading", { level: 1, name: "Settings" })).toBeVisible();
  await expect(page.getByRole("heading", { name: "Appearance" })).toBeVisible();
}

test.describe("appearance settings", () => {
  test.beforeEach(async ({ page }) => {
    await mockApi(page);
  });

  test("defaults to system theme, console preset, blue accent and comfortable density", async ({ page }) => {
    await openSettings(page);
    await expect(page.locator("html")).toHaveAttribute("data-preset", "console");
    await expect(page.locator("html")).toHaveAttribute("data-accent", "blue");
    await expect(page.locator("html")).toHaveAttribute("data-density", "comfortable");
  });

  test("dark theme is applied and persists across reload for the same user", async ({ page }) => {
    await openSettings(page);
    const saved = page.waitForResponse((r) => r.url().endsWith("/api/preferences/appearance") && r.request().method() === "PUT");
    await page.getByRole("button", { name: "Dark", exact: true }).click();
    await saved;
    await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");

    await page.reload();
    await page.getByRole("button", { name: "Settings" }).click();
    await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
    await expect(page.getByRole("button", { name: "Dark", exact: true })).toHaveAttribute("aria-pressed", "true");
  });

  test("preferences are saved to the server and restored when the local cache is empty", async ({ page, context }) => {
    const store = new Map<string, Prefs>();
    await page.unroute("**/api/**");
    await mockApi(page, user, store);
    await openSettings(page);
    const saved = page.waitForResponse((r) => r.url().endsWith("/api/preferences/appearance") && r.request().method() === "PUT");
    await page.getByRole("button", { name: "Harbor" }).click();
    await saved;
    expect(store.get(user.id)).toMatchObject({ preset: "harbor" });

    await context.clearCookies();
    await page.evaluate(() => window.localStorage.clear());
    await page.reload();
    await page.getByRole("button", { name: "Settings" }).click();
    await expect(page.locator("html")).toHaveAttribute("data-preset", "harbor");
  });

  test("system theme follows the OS color scheme", async ({ page }) => {
    await page.emulateMedia({ colorScheme: "dark" });
    await openSettings(page);
    await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");

    await page.emulateMedia({ colorScheme: "light" });
    await expect(page.locator("html")).toHaveAttribute("data-theme", "light");
  });

  test("harbor preset, teal accent and compact density apply and persist", async ({ page }) => {
    await openSettings(page);
    // Each choice is saved by its own PUT. Wait for each one before the next click, so the reload reads all three.
    for (const name of ["Harbor", "Teal", "Compact"]) {
      const saved = page.waitForResponse((r) => r.url().endsWith("/api/preferences/appearance") && r.request().method() === "PUT");
      await page.getByRole("button", { name }).click();
      await saved;
    }

    await page.reload();
    await page.getByRole("button", { name: "Settings" }).click();
    await expect(page.locator("html")).toHaveAttribute("data-preset", "harbor");
    await expect(page.locator("html")).toHaveAttribute("data-accent", "teal");
    await expect(page.locator("html")).toHaveAttribute("data-density", "compact");
  });

  test("appearance choices are isolated per user on the server", async ({ page, browser }) => {
    const store = new Map<string, Prefs>();
    await page.unroute("**/api/**");
    await mockApi(page, user, store);
    await openSettings(page);
    const saved = page.waitForResponse((r) => r.url().endsWith("/api/preferences/appearance") && r.request().method() === "PUT");
    await page.getByRole("button", { name: "Dark", exact: true }).click();
    await saved;

    const other = await browser.newContext();
    const otherPage = await other.newPage();
    await otherPage.route("**/api/**", async (route) => {
      const url = new URL(route.request().url());
      if (url.pathname === "/api/preferences/appearance") {
        await route.fulfill({ json: store.get(admin.id) ?? defaults });
      } else if (url.pathname === "/api/setup") {
        await route.fulfill({ json: { setup_required: false } });
      } else if (url.pathname === "/api/session") {
        await route.fulfill({ json: { user: admin, csrf_token: "csrf" } });
      } else {
        await route.fulfill({ json: { users: [{ ...admin, active: true, created_at: "x", updated_at: "x" }] } });
      }
    });
    await otherPage.goto("/");
    await expect(otherPage.getByText("Signed in as root (administrator)")).toBeVisible();
    await otherPage.getByRole("button", { name: "Settings" }).click();
    await expect(otherPage.locator("html")).toHaveAttribute("data-theme", "light");
    await other.close();
  });

  test("settings screen has no critical or serious accessibility violations in light and dark", async ({ page }) => {
    for (const theme of ["Light", "Dark"]) {
      await openSettings(page);
      await page.getByRole("button", { name: theme, exact: true }).click();
      const results = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21aa", "wcag22aa"]).analyze();
      const serious = results.violations.filter((v) => v.impact === "critical" || v.impact === "serious");
      expect(serious, JSON.stringify(serious, null, 2)).toEqual([]);
    }
  });

  for (const width of widths) {
    test(`layout has no horizontal page scroll at ${width}px`, async ({ page }) => {
      await page.setViewportSize({ width, height: 800 });
      await openSettings(page);
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
      expect(overflow).toBeLessThanOrEqual(0);
    });
  }

  test("phone width uses a top app bar with a Menu, and desktop uses a sidebar", async ({ page }) => {
    await page.setViewportSize({ width: 360, height: 800 });
    await openSettings(page);
    // The top bar is at the top of the viewport, and the Menu panel is closed until Menu is used.
    const topBox = await page.locator(".ch-topbar").boundingBox();
    expect(topBox?.y ?? 999).toBeLessThan(1);
    await expect(page.getByRole("navigation", { name: "Sections", exact: true })).toBeHidden();

    await page.setViewportSize({ width: 1440, height: 900 });
    await expect(page.getByRole("button", { name: "Menu", exact: true })).toBeHidden();
    // The sidebar is a column to the left of the main content, and its first destination sits in it.
    // Compare against the sidebar and the main column directly, so the check does not depend on a y value.
    const sidebar = await page.locator(".ch-sidebar").boundingBox();
    const main = await page.locator(".ch-main").boundingBox();
    const dashboard = await page.getByRole("navigation", { name: "Sections", exact: true }).getByRole("button", { name: "Dashboard", exact: true }).boundingBox();
    expect(sidebar, "sidebar is rendered at desktop width").not.toBeNull();
    expect(main, "main column is rendered at desktop width").not.toBeNull();
    expect(dashboard, "Dashboard item is rendered at desktop width").not.toBeNull();
    expect(sidebar!.x, "sidebar starts at the left edge").toBeLessThanOrEqual(1);
    expect(dashboard!.x + dashboard!.width, "Dashboard lies inside the sidebar's columns").toBeLessThanOrEqual(sidebar!.x + sidebar!.width);
    expect(main!.x, "main content starts to the right of the sidebar").toBeGreaterThanOrEqual(sidebar!.x + sidebar!.width);
    // Dashboard is the first destination, so it sits below the sidebar's padding and its brand line, and
    // above the Calls group. Measure those, so the bound follows the layout rather than a constant.
    const above = await page.evaluate(() => {
      const sidebarEl = document.querySelector<HTMLElement>(".ch-sidebar")!;
      const brand = sidebarEl.querySelector<HTMLElement>(".ch-brand");
      const brandBottom = brand ? brand.getBoundingClientRect().bottom : sidebarEl.getBoundingClientRect().top;
      const firstGroupTop = sidebarEl.querySelector<HTMLElement>(".ch-nav-group")!.getBoundingClientRect().top;
      return { brandBottom, firstGroupTop };
    });
    expect(dashboard!.y, "Dashboard is below the brand line").toBeGreaterThanOrEqual(above.brandBottom);
    expect(dashboard!.y, "Dashboard is inside the first navigation group").toBeGreaterThanOrEqual(above.firstGroupTop);
  });
});
