import { execFileSync } from "node:child_process";
import { randomBytes } from "node:crypto";
import { resolve } from "node:path";
import AxeBuilder from "@axe-core/playwright";
import { expect, test, type APIRequestContext, type Locator, type Page } from "@playwright/test";

// The server is shared by every spec in this run, so this spec creates its own
// users and never relies on spec order. The root administrator is created the
// same way oauth.spec.ts creates it, and reused when it already exists.
const ORIGIN = "http://127.0.0.1:4173";
const ROOT_USERNAME = "root";
const ROOT_PASSWORD = "correct horse battery root";
// package.json is "type": "module", so __dirname is not defined. Playwright runs
// from web/, the same assumption playwright.config.ts makes for serve-e2e.sh.
const REPO_ROOT = resolve(process.cwd(), "..");
const SEED_TIMEOUT_MS = 180_000;

interface ManifestOwner {
  readonly username: string;
  readonly user_id: string;
  readonly call_ids: readonly string[];
  readonly search_number?: string;
  readonly expect: ManifestExpect;
}

interface ManifestExpect {
  readonly total_calls: number;
  readonly connected_calls: number;
  readonly technical_status: Record<string, number>;
  readonly task_outcome: Record<string, number>;
  readonly cost: {
    readonly confirmed: readonly { readonly currency: string; readonly amount: string; readonly calls: number }[];
    readonly estimated: readonly { readonly currency: string; readonly amount: string; readonly calls: number }[];
    readonly unavailable_calls: number;
  };
}

interface Manifest {
  readonly token: string;
  readonly owners: readonly ManifestOwner[];
}

interface Fixture {
  readonly token: string;
  readonly a: ManifestOwner;
  readonly b: ManifestOwner;
  readonly aName: string;
  readonly bName: string;
  /** The password both fixture users share. */
  readonly password: string;
}

// Explicit options rather than a device descriptor, because a descriptor carries
// defaultBrowserType, which test.use does not accept.
const viewports = {
  desktop: { viewport: { width: 1440, height: 900 }, isMobile: false, hasTouch: false },
  phone: { viewport: { width: 412, height: 915 }, isMobile: true, hasTouch: true, deviceScaleFactor: 2.625 },
} as const;

async function ensureAdministrator(api: APIRequestContext) {
  const status = await api.get("/api/setup");
  expect(status.ok()).toBeTruthy();
  const body = (await status.json()) as { setup_required: boolean };
  if (body.setup_required) {
    const created = await api.post("/api/setup", { data: { username: ROOT_USERNAME, password: ROOT_PASSWORD } });
    expect(created.status()).toBe(201);
  }
}

async function signInAPI(api: APIRequestContext, username: string, password: string): Promise<string> {
  const response = await api.post("/api/session", { data: { username, password } });
  expect(response.status(), `sign in as ${username}`).toBe(200);
  return ((await response.json()) as { csrf_token: string }).csrf_token;
}

async function createUser(api: APIRequestContext, csrf: string, username: string, password: string): Promise<void> {
  const response = await api.post("/api/users", {
    headers: { "X-CSRF-Token": csrf },
    data: { username, password, role: "user" },
  });
  expect(response.status(), `create user ${username}`).toBe(201);
}

function runSeeder(dataDir: string, token: string, owners: readonly string[]): Manifest {
  const args = ["run", "./scripts/e2eseed", "--data-dir", dataDir, "--token", token];
  for (const owner of owners) args.push("--owner", owner);
  const stdout = execFileSync("go", args, { cwd: REPO_ROOT, encoding: "utf8", timeout: SEED_TIMEOUT_MS });
  return JSON.parse(stdout) as Manifest;
}

/**
 * Creates two users unique to this run, seeds their calls through the seeder,
 * and returns the manifest. Passwords are generated so no user is ever shared.
 */
async function prepareFixture(playwright: { request: { newContext(options: { baseURL: string }): Promise<APIRequestContext> } }): Promise<Fixture> {
  const dataDir = process.env.CALLHARBOR_E2E_DATA_DIR;
  if (!dataDir) throw new Error("CALLHARBOR_E2E_DATA_DIR is not set; playwright.config.ts sets it");
  // The "cl" prefix keeps the token out of phone numbers, so a token search
  // cannot match a number, and it always contains letters.
  const token = `cl${randomBytes(5).toString("hex")}`;
  const aName = `calls-a-${token}`;
  const bName = `calls-b-${token}`;
  const password = `calls-pass-${token}-long`;

  const api = await playwright.request.newContext({ baseURL: ORIGIN });
  await ensureAdministrator(api);
  const csrf = await signInAPI(api, ROOT_USERNAME, ROOT_PASSWORD);
  await createUser(api, csrf, aName, password);
  await createUser(api, csrf, bName, password);
  await api.dispose();

  const manifest = runSeeder(dataDir, token, [aName, bName]);
  const [a, b] = manifest.owners;
  return { token, a, b, aName, bName, password };
}

/** Signs a browser context in as a user through the real sign-in form. */
async function signIn(page: Page, username: string, password: string) {
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "Sign in to CallHarbor" })).toBeVisible();
  await page.getByLabel("Username").fill(username);
  await page.getByLabel("Password").fill(password);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByText(`Signed in as ${username} (user)`)).toBeAttached();
}

async function selectAllTime(page: Page) {
  await page.getByRole("group", { name: "Time window" }).getByRole("button", { name: "All time" }).click();
}

/** Asserts the numbers shown on the dashboard match the manifest's expected statistics. */
async function expectDashboardMatches(page: Page, expected: ManifestExpect) {
  const stats = page.locator(".ch-stat-grid");
  await expect(stats.getByText("Total calls", { exact: true })).toBeVisible();
  await expect(stats.locator(".ch-stat").filter({ hasText: "Total calls" }).locator(".ch-stat-value")).toHaveText(String(expected.total_calls));
  await expect(stats.locator(".ch-stat").filter({ hasText: "Connected calls" }).locator(".ch-stat-value")).toHaveText(String(expected.connected_calls));

  const outcomes = page.getByRole("region", { name: "Task outcomes", exact: true });
  for (const [key, label] of [
    ["success", "Success"],
    ["partial", "Partial success"],
    ["failed", "Failed"],
    ["unknown", "Unknown"],
    ["pending", "Pending assessment"],
  ] as const) {
    await expect(outcomes.getByText(label, { exact: true }).locator("xpath=following-sibling::dd")).toHaveText(
      String(expected.task_outcome[key]),
    );
  }

  // The confirmed group is first and the estimated group second; each lists its
  // currencies in the order the server sorts them, so rows are compared by index.
  const cost = page.getByRole("region", { name: "Cost", exact: true });
  const groups = cost.locator(".ch-cost-group");
  await expectCostRows(groups.nth(0), expected.cost.confirmed);
  await expectCostRows(groups.nth(1), expected.cost.estimated);
  const unavailable = expected.cost.unavailable_calls;
  await expect(cost.getByText(unavailable === 1 ? "1 call without cost data" : `${unavailable} calls without cost data`)).toBeVisible();
}

async function expectCostRows(group: Locator, totals: ManifestExpect["cost"]["confirmed"]) {
  const rows = group.locator("li");
  await expect(rows).toHaveCount(totals.length);
  for (const [index, total] of totals.entries()) {
    const row = rows.nth(index).locator("span");
    await expect(row.nth(0)).toHaveText(total.currency);
    await expect(row.nth(1)).toHaveText(total.amount);
    await expect(row.nth(2)).toHaveText(total.calls === 1 ? "1 call" : `${total.calls} calls`);
  }
}

async function expectNoHorizontalScroll(page: Page) {
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  expect(overflow).toBeLessThanOrEqual(0);
}

async function expectNoSeriousA11y(page: Page) {
  const results = await new AxeBuilder({ page })
    .withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"])
    .analyze();
  const serious = results.violations.filter((v) => v.impact === "critical" || v.impact === "serious");
  expect(serious, JSON.stringify(serious, null, 2)).toEqual([]);
}

async function setTheme(page: Page, theme: "light" | "dark") {
  await page.getByRole("button", { name: "Settings" }).click();
  await page.getByRole("button", { name: theme === "light" ? "Light" : "Dark", exact: true }).click();
  await page.getByRole("button", { name: "Dashboard", exact: true }).click();
}

async function openCalls(page: Page) {
  await page.goto("/calls");
  await expect(page.getByRole("heading", { level: 1, name: "Calls" })).toBeVisible();
  await expect(page.getByText("Loading calls…", { exact: true })).toHaveCount(0);
}

/** Selects the all-time window and waits for the statistics to finish loading. */
async function openDashboardAllTime(page: Page) {
  await selectAllTime(page);
  await expect(page.getByRole("button", { name: "All time", exact: true })).toHaveAttribute("aria-pressed", "true");
  await expect(page.getByText("Loading statistics…", { exact: true })).toHaveCount(0);
}

/** Table rows on desktop, cards on phone. Both are one row per call. */
function callRows(page: Page, phone: boolean): Locator {
  return phone ? page.locator(".ch-card") : page.locator(".ch-table-wrap tbody tr");
}

function callLinks(page: Page, phone: boolean): Locator {
  return phone ? page.locator(".ch-card-link") : page.locator(".ch-row-link");
}

/** The recipient text of each call, which is the link's whole text only on desktop. */
function callTitles(page: Page, phone: boolean): Locator {
  return phone ? page.locator(".ch-card-title") : page.locator(".ch-row-link");
}

async function searchFor(page: Page, text: string) {
  await page.getByLabel("Search by recipient or number", { exact: true }).fill(text);
  await page.getByRole("button", { name: "Search", exact: true }).click();
}

/**
 * Waits for the first page, then clicks Load more until it is gone, waiting for
 * each page response. Bounded so a stuck list fails instead of looping.
 */
async function loadAllCalls(page: Page) {
  await expect(page.getByText("Loading calls…", { exact: true })).toHaveCount(0);
  const more = page.getByRole("button", { name: "Load more", exact: true });
  for (let i = 0; i < 10; i++) {
    if ((await more.count()) === 0) return;
    const nextPage = page.waitForResponse((r) => r.url().includes("cursor="));
    await more.click();
    await nextPage;
    await expect(page.getByText("Loading more calls…", { exact: true })).toHaveCount(0);
  }
  throw new Error("Load more did not run out of pages");
}

/** Changes a select and waits for the list request it causes, so the next step sees the filtered list. */
async function selectFilter(page: Page, label: string, value: string, param: string) {
  const listed = page.waitForResponse((r) => r.url().includes("/api/v1/calls?") && r.url().includes(`${param}=${value}`));
  await page.getByLabel(label, { exact: true }).selectOption(value);
  await listed;
}

/**
 * The same number written with spaces, as a person might type it. The search
 * must match it without the spaces, so "+442071838750" becomes "+44 20 7183 8750".
 */
function spacedNumber(number: string): string {
  const cc = number.slice(0, 3);
  const rest = number.slice(3);
  return `${cc} ${rest.slice(0, 2)} ${rest.slice(2, 6)} ${rest.slice(6)}`;
}

let fixture: Fixture;

test.beforeAll(async ({ playwright }) => {
  test.setTimeout(SEED_TIMEOUT_MS + 60_000);
  fixture = await prepareFixture(playwright);
});

for (const [name, options] of Object.entries(viewports)) {
  test.describe(`calls history on ${name}`, () => {
    test.use({ ...options, reducedMotion: "reduce" });

    test("dashboard totals equal the seeded statistics", async ({ page }) => {
      await signIn(page, fixture.aName, fixture.password);
      await selectAllTime(page);
      await expectDashboardMatches(page, fixture.a.expect);
    });

    test("connected calls and successful calls are shown as different numbers", async ({ page }) => {
      await signIn(page, fixture.aName, fixture.password);
      await selectAllTime(page);
      const connected = fixture.a.expect.connected_calls;
      const successes = fixture.a.expect.task_outcome.success;
      expect(connected).not.toBe(successes);
      await expect(page.getByText("Reached the recipient — not the same as task success")).toBeVisible();
      await expect(page.getByRole("heading", { level: 2, name: "Task outcomes" })).toBeVisible();
    });

    test("shows the expected layout: a table on desktop, a card list on phone", async ({ page }) => {
      await signIn(page, fixture.aName, fixture.password);
      await openCalls(page);
      const phone = name === "phone";
      await expect(callRows(page, phone).first()).toBeVisible();
      await expect(page.locator("table")).toHaveCount(phone ? 0 : 1);
      await expect(page.locator("ul.ch-cards")).toHaveCount(phone ? 1 : 0);
    });

    test("the first page holds 20 calls, and Load more reaches all 23 with no further button", async ({ page }) => {
      const phone = name === "phone";
      await signIn(page, fixture.aName, fixture.password);
      await openCalls(page);
      await expect(callRows(page, phone)).toHaveCount(20);
      await expect(page.getByRole("button", { name: "Load more", exact: true })).toBeVisible();

      await loadAllCalls(page);

      await expect(callRows(page, phone)).toHaveCount(fixture.a.expect.total_calls);
      await expect(page.getByRole("button", { name: "Load more", exact: true })).toHaveCount(0);
    });

    test("searching by the token returns only this user's calls", async ({ page }) => {
      const phone = name === "phone";
      await signIn(page, fixture.aName, fixture.password);
      await openCalls(page);
      await searchFor(page, fixture.token);
      await loadAllCalls(page);

      await expect(callRows(page, phone)).toHaveCount(fixture.a.expect.total_calls);
      await expect(page).toHaveURL(new RegExp(`q=${fixture.token}`));
    });

    test("searching by a spaced number finds exactly the matching call", async ({ page }) => {
      const phone = name === "phone";
      const number = fixture.a.search_number;
      expect(number).toBeTruthy();
      await signIn(page, fixture.aName, fixture.password);
      await openCalls(page);
      await searchFor(page, spacedNumber(number ?? ""));
      await loadAllCalls(page);

      await expect(callRows(page, phone)).toHaveCount(1);
      await expect(callTitles(page, phone)).toContainText(`${fixture.token} Searchable`);
    });

    test("the status filter shows the failed calls from the manifest", async ({ page }) => {
      const phone = name === "phone";
      await signIn(page, fixture.aName, fixture.password);
      await openCalls(page);
      await selectFilter(page, "Status", "failed", "status");
      await loadAllCalls(page);

      await expect(callRows(page, phone)).toHaveCount(fixture.a.expect.technical_status.failed);
      await expect(page).toHaveURL(/status=failed/);
    });

    test("the outcome filter shows the pending calls from the manifest", async ({ page }) => {
      const phone = name === "phone";
      await signIn(page, fixture.aName, fixture.password);
      await openCalls(page);
      await selectFilter(page, "Outcome", "pending", "outcome");
      await loadAllCalls(page);

      await expect(callRows(page, phone)).toHaveCount(fixture.a.expect.task_outcome.pending);
      await expect(page).toHaveURL(/outcome=pending/);
    });

    test("a search with no matches says so, and Show all calls restores the list", async ({ page }) => {
      const phone = name === "phone";
      await signIn(page, fixture.aName, fixture.password);
      await openCalls(page);
      await searchFor(page, `zz-no-match-${fixture.token}`);

      await expect(page.getByText("No calls match these filters.", { exact: true })).toBeVisible();
      await page.getByRole("button", { name: "Show all calls", exact: true }).click();

      await expect(callRows(page, phone)).toHaveCount(20);
    });

    test("the search and filters survive a reload", async ({ page }) => {
      await signIn(page, fixture.aName, fixture.password);
      await openCalls(page);
      await searchFor(page, fixture.token);
      await selectFilter(page, "Outcome", "pending", "outcome");

      await page.reload();

      await expect(page.getByLabel("Search by recipient or number", { exact: true })).toHaveValue(fixture.token);
      await expect(page.getByLabel("Outcome", { exact: true })).toHaveValue("pending");
      await expect(page).toHaveURL(new RegExp(`q=${fixture.token}`));
    });
  });
}

test.describe("call detail, navigation and history", () => {
  test("a call opens its detail, Back to calls returns, and browser back and forward work", async ({ page }) => {
    const callId = fixture.a.call_ids.at(-1) ?? "";
    expect(callId).not.toBe("");
    await signIn(page, fixture.aName, fixture.password);
    await openCalls(page);
    await searchFor(page, spacedNumber(fixture.a.search_number ?? ""));
    await loadAllCalls(page);

    await callLinks(page, false).first().click();
    await expect(page).toHaveURL(new RegExp(`/calls/${callId}$`));
    await expect(page.getByRole("heading", { level: 1, name: "Call details" })).toBeVisible();
    // The recipient also appears in the brief, so an unscoped text match finds
    // two elements (strict-mode violation). Scope it to the facts region.
    const facts = page.getByRole("region", { name: "Call facts", exact: true });
    await expect(facts.getByText(`${fixture.token} Searchable`, { exact: true })).toBeVisible();

    await page.getByRole("link", { name: "Back to calls", exact: true }).click();
    await expect(page.getByRole("heading", { level: 1, name: "Calls" })).toBeVisible();

    await page.goBack();
    await expect(page).toHaveURL(new RegExp(`/calls/${callId}$`));
    await expect(page.getByRole("heading", { level: 1, name: "Call details" })).toBeVisible();
    await page.goForward();
    await expect(page.getByRole("heading", { level: 1, name: "Calls" })).toBeVisible();
  });
});

test.describe("isolation between users", () => {
  test("user A never sees user B's recipients or calls", async ({ page }) => {
    await signIn(page, fixture.aName, fixture.password);
    await openCalls(page);
    await searchFor(page, fixture.token);
    await loadAllCalls(page);

    // Both users' seeded recipients carry the token; only B's contain "Isolation".
    await expect(page.getByText("Isolation", { exact: false })).toHaveCount(0);
    await expect(page.getByText(`${fixture.token} Isolation`, { exact: false })).toHaveCount(0);
    await expect(page.getByText(`${fixture.token} Caller 00`, { exact: false }).first()).toBeVisible();
  });

  test("a direct link to another user's call shows Call not found and the API returns 404", async ({ page }) => {
    const bCallId = fixture.b.call_ids[0];
    await signIn(page, fixture.aName, fixture.password);

    await page.goto(`/calls/${bCallId}`);
    await expect(page.getByText("Call not found.", { exact: true })).toBeVisible();
    await expect(page.getByRole("heading", { level: 1, name: "Call details" })).toBeVisible();

    const response = await page.request.get(`${ORIGIN}/api/v1/calls/${bCallId}`, { failOnStatusCode: false });
    expect(response.status()).toBe(404);
  });

  test("dashboard totals for A exclude B's calls", async ({ page }) => {
    await signIn(page, fixture.aName, fixture.password);
    await openDashboardAllTime(page);
    // B owns its own calls, so A's total is A's manifest figure alone, not A plus B.
    await expect(page.locator(".ch-stat").filter({ hasText: "Total calls" }).locator(".ch-stat-value")).toHaveText(
      String(fixture.a.expect.total_calls),
    );
  });
});

test.describe("responsive layout and accessibility", () => {
  const widths = [320, 360, 390, 768, 1024, 1440];

  for (const width of widths) {
    test(`dashboard and calls have no horizontal page scroll at ${width}px`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await signIn(page, fixture.aName, fixture.password);
      await openDashboardAllTime(page);
      await expectNoHorizontalScroll(page);
      await openCalls(page);
      await expectNoHorizontalScroll(page);
    });
  }

  for (const theme of ["light", "dark"] as const) {
    test(`dashboard and calls have no serious accessibility violations in ${theme}`, async ({ page }) => {
      await signIn(page, fixture.aName, fixture.password);
      await setTheme(page, theme);
      await openDashboardAllTime(page);
      await expectNoSeriousA11y(page);
      await openCalls(page);
      await expectNoSeriousA11y(page);
    });
  }
});
