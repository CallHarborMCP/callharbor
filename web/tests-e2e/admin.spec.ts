import { randomBytes } from "node:crypto";
import { expect, test, type APIRequestContext, type BrowserContext, type Locator, type Page } from "@playwright/test";
import AxeBuilder from "@axe-core/playwright";
import { chooseNav, openMenuIfPhone } from "./visual-session";

// The administration console against the real Go server on the profile server (4177). That server
// holds the master key and the voice simulator allowlist, and has no public URL, so no call worker
// runs. Every user, profile, grant and prefix is created per run from a random token, so no spec
// order is assumed.
//
// Serialization: playwright.config.ts runs this file in the single-worker profile project, the same
// as profiles.spec.ts and settings.spec.ts (workers: 1, fullyParallel: false). The private-endpoint
// test changes a server-wide setting that the loopback profiles in profiles.spec.ts depend on. The
// setting starts at administrators on a fresh profile server, and profiles.spec.ts sets all_users
// in its setup. The private-endpoint test restores all_users in a finally block, so later tests find
// the value they expect.

const ROOT_USERNAME = "root";
const ROOT_PASSWORD = "correct horse battery root";
const SIM_REALTIME = "ws://127.0.0.1:4176/v1/realtime";
const WCAG_TAGS = ["wcag2a", "wcag2aa", "wcag21aa", "wcag22aa"];

type AdminArea = "users" | "policies" | "sharing" | "audit" | "diagnostics" | "content";
const AREA_LABELS: Record<AdminArea, string> = {
  users: "Users",
  policies: "Policies",
  sharing: "Sharing",
  audit: "Audit log",
  diagnostics: "Diagnostics",
  content: "Content access",
};

function simKey(): string {
  const key = process.env.CALLHARBOR_E2E_VOICESIM_KEY ?? "";
  if (key.length < 16) throw new Error("CALLHARBOR_E2E_VOICESIM_KEY is not set; playwright.config.ts sets it");
  return key;
}

/** A per-run token. Every name, password and prefix in this file derives from it. */
function runToken(): string {
  return randomBytes(5).toString("hex");
}

async function ensureRootAdministrator(api: APIRequestContext) {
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

async function createAccountAPI(
  api: APIRequestContext,
  csrf: string,
  username: string,
  password: string,
  role: "user" | "admin",
): Promise<string> {
  const response = await api.post("/api/users", { headers: { "X-CSRF-Token": csrf }, data: { username, password, role } });
  expect(response.status(), `create ${username}`).toBe(201);
  return ((await response.json()) as { id: string }).id;
}

interface Run {
  readonly t: string;
  readonly admin: { readonly username: string; readonly password: string };
  readonly user: { readonly username: string; readonly password: string; readonly id: string };
}

/** Creates this run's administrator and plain user through the API, as the root administrator. */
async function prepareRun(api: APIRequestContext): Promise<Run> {
  const t = runToken();
  await ensureRootAdministrator(api);
  const root = await signInAPI(api, ROOT_USERNAME, ROOT_PASSWORD);
  const adminPassword = `adm-pass-${t}-long`;
  const userPassword = `usr-pass-${t}-long`;
  const adminName = `adm-${t}`;
  const userName = `usr-${t}`;
  await createAccountAPI(api, root, adminName, adminPassword, "admin");
  const userId = await createAccountAPI(api, root, userName, userPassword, "user");
  return {
    t,
    admin: { username: adminName, password: adminPassword },
    user: { username: userName, password: userPassword, id: userId },
  };
}

async function signIn(page: Page, username: string, password: string) {
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "Sign in to CallHarbor" })).toBeVisible();
  await page.getByLabel("Username", { exact: true }).fill(username);
  await page.getByLabel("Password", { exact: true }).fill(password);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
}

async function signInUI(page: Page, username: string, password: string, role: "administrator" | "user") {
  await signIn(page, username, password);
  await expect(page.getByText(`Signed in as ${username} (${role})`)).toBeAttached();
}

/** Opens one administration area from the Administration navigation. */
async function openAdmin(page: Page, area: AdminArea) {
  await chooseNav(page, "Administration");
  await page.getByRole("navigation", { name: "Administration sections" }).getByRole("link", { name: AREA_LABELS[area], exact: true }).click();
  await expect(page.getByRole("heading", { level: 1, name: AREA_LABELS[area] })).toBeVisible();
}

async function csrfFromPage(page: Page): Promise<string> {
  const response = await page.request.get("/api/session");
  expect(response.status()).toBe(200);
  return ((await response.json()) as { csrf_token: string }).csrf_token;
}

/** Axe, filtered to serious and critical findings, so a failure names each violation. */
async function expectNoSeriousA11y(page: Page, context: string) {
  const results = await new AxeBuilder({ page }).withTags(WCAG_TAGS).analyze();
  const serious = results.violations.filter((v) => v.impact === "critical" || v.impact === "serious");
  expect(serious, `${context}: ${JSON.stringify(serious, null, 2)}`).toEqual([]);
}

/** No horizontal scrolling of the document. Same check as settings.spec.ts. */
async function expectNoHorizontalOverflow(page: Page) {
  const overflow = await page.evaluate(() => document.scrollingElement!.scrollWidth - document.scrollingElement!.clientWidth);
  expect(overflow, "document scrollWidth minus clientWidth").toBeLessThanOrEqual(0);
}

/** The status line of the current view. Success and loading use role="status". */
function statusLine(page: Page, text: string | RegExp): Locator {
  return page.getByRole("status").filter({ hasText: text });
}

// --- Users, roles, deactivation and sessions ----------------------------------------------------

test.describe("admin: users", () => {
  test("creates a user, promotes a user to administrator, and demotes them again", async ({ browser, request }) => {
    const run = await prepareRun(request);
    const context = await browser.newContext();
    const page = await context.newPage();
    try {
      await signInUI(page, run.admin.username, run.admin.password, "administrator");
      await openAdmin(page, "users");

      const created = `new-${run.t}`;
      await page.getByLabel("Username", { exact: true }).fill(created);
      await page.getByLabel("Initial password", { exact: true }).fill(`new-pass-${run.t}-long`);
      await page.getByRole("button", { name: "Create user", exact: true }).click();
      await expect(page.getByRole("button", { name: `Make admin: ${created}` })).toBeVisible();

      await page.getByRole("button", { name: `Make admin: ${run.user.username}` }).click();
      await expect(page.getByRole("button", { name: `Make user: ${run.user.username}` })).toBeVisible();

      await page.getByRole("button", { name: `Make user: ${run.user.username}` }).click();
      await expect(page.getByRole("button", { name: `Make admin: ${run.user.username}` })).toBeVisible();
    } finally {
      await context.close();
    }
  });

  test("deactivating a user stops sign-in, and reactivating restores it", async ({ browser, request }) => {
    const run = await prepareRun(request);
    const adminContext = await browser.newContext();
    const adminPage = await adminContext.newPage();
    const userContext = await browser.newContext();
    const userPage = await userContext.newPage();
    try {
      await signInUI(adminPage, run.admin.username, run.admin.password, "administrator");
      await openAdmin(adminPage, "users");

      await adminPage.getByRole("button", { name: `Deactivate ${run.user.username}` }).click();
      await expect(adminPage.getByRole("button", { name: `Activate ${run.user.username}` })).toBeVisible();

      await signIn(userPage, run.user.username, run.user.password);
      await expect(userPage.getByRole("alert")).toBeVisible();
      await expect(userPage.getByText(`Signed in as ${run.user.username}`)).toHaveCount(0);

      await adminPage.getByRole("button", { name: `Activate ${run.user.username}` }).click();
      await expect(adminPage.getByRole("button", { name: `Deactivate ${run.user.username}` })).toBeVisible();

      await signInUI(userPage, run.user.username, run.user.password, "user");
    } finally {
      await adminContext.close();
      await userContext.close();
    }
  });

  test("revoking sessions makes the user's existing session return 401", async ({ browser, request }) => {
    const run = await prepareRun(request);
    const adminContext = await browser.newContext();
    const adminPage = await adminContext.newPage();
    const userContext = await browser.newContext();
    const userPage = await userContext.newPage();
    try {
      await signInUI(userPage, run.user.username, run.user.password, "user");
      expect((await userPage.request.get("/api/session")).status()).toBe(200);

      await signInUI(adminPage, run.admin.username, run.admin.password, "administrator");
      await openAdmin(adminPage, "users");
      await adminPage.getByRole("button", { name: `Revoke sessions and app access for ${run.user.username}` }).click();
      const confirm = adminPage.getByRole("group", { name: `Revoke sessions and app access for ${run.user.username}` });
      await confirm.getByRole("button", { name: "Revoke sessions and app access", exact: true }).click();
      await expect(statusLine(adminPage, /Revoked .* for /)).toBeVisible();

      expect((await userPage.request.get("/api/session")).status()).toBe(401);
    } finally {
      await adminContext.close();
      await userContext.close();
    }
  });

  test("the users screen has no serious accessibility violations", async ({ page, request }) => {
    const run = await prepareRun(request);
    await signInUI(page, run.admin.username, run.admin.password, "administrator");
    await openAdmin(page, "users");
    await expectNoSeriousA11y(page, "users");
  });
});

// --- Call policy: global default deny prefix and per-user override -----------------------------

test.describe("admin: call policy", () => {
  test("a global default deny prefix survives reload and reaches the user's effective policy; defaults are restored", async ({ browser, request }) => {
    const run = await prepareRun(request);
    // Unique per run: the prefix is built from the run token's hex digits mapped to decimal.
    const prefix = `+1${[...run.t.slice(0, 7)].map((c) => String(parseInt(c, 16) % 10)).join("")}`;
    const adminContext = await browser.newContext();
    const adminPage = await adminContext.newPage();
    const userContext = await browser.newContext();
    const userPage = await userContext.newPage();
    try {
      await signInUI(adminPage, run.admin.username, run.admin.password, "administrator");
      await openAdmin(adminPage, "policies");

      await adminPage.getByLabel("Denied prefixes", { exact: true }).first().fill(prefix);
      await adminPage.getByRole("button", { name: "Save guardrails", exact: true }).click();
      await expect(statusLine(adminPage, "Global call guardrails saved.")).toBeVisible();

      await adminPage.reload();
      await openAdmin(adminPage, "policies");
      await expect(adminPage.getByLabel("Denied prefixes", { exact: true }).first()).toHaveValue(prefix);

      await signInUI(userPage, run.user.username, run.user.password, "user");
      const effective = await userPage.request.get("/api/v1/call-policy");
      expect(effective.status()).toBe(200);
      const body = (await effective.json()) as { deny_prefixes: string[] };
      expect(body.deny_prefixes).toContain(prefix);
    } finally {
      // Restore the defaults so no later test sees this run's deny prefix.
      const csrf = await csrfFromPage(adminPage);
      const restored = await adminPage.request.put("/api/v1/admin/call-policy-defaults", {
        headers: { "X-CSRF-Token": csrf },
        data: {
          max_concurrent_calls: null,
          max_calls_per_hour: null,
          max_duration_seconds: null,
          max_cost_amount: null,
          allow_prefixes: [],
          deny_prefixes: [],
        },
      });
      expect(restored.status(), "restore default call policy").toBe(200);
      await adminContext.close();
      await userContext.close();
    }
  });

  test("a per-user override applies to that user, and removing it restores inheritance", async ({ browser, request }) => {
    const run = await prepareRun(request);
    const context = await browser.newContext();
    const page = await context.newPage();
    try {
      await signInUI(page, run.admin.username, run.admin.password, "administrator");
      await openAdmin(page, "policies");
      await page.getByLabel("User", { exact: true }).last().selectOption({ label: run.user.username });
      await page.getByLabel("Calls per hour", { exact: true }).fill("7");
      await page.getByRole("button", { name: "Save user policy", exact: true }).click();
      await expect(statusLine(page, `Call policy saved for ${run.user.username}.`)).toBeVisible();

      const stored = (await (await page.request.get(`/api/v1/users/${run.user.id}/call-policy`)).json()) as {
        overrides: { max_calls_per_hour: number | null };
        effective: { max_calls_per_hour: number };
      };
      expect(stored.overrides.max_calls_per_hour).toBe(7);
      expect(stored.effective.max_calls_per_hour).toBe(7);

      await page.getByRole("button", { name: "Remove all overrides", exact: true }).click();
      await expect(statusLine(page, `Overrides removed for ${run.user.username}.`)).toBeVisible();
      const cleared = (await (await page.request.get(`/api/v1/users/${run.user.id}/call-policy`)).json()) as {
        overrides: { max_calls_per_hour: number | null };
      };
      expect(cleared.overrides.max_calls_per_hour).toBeNull();
    } finally {
      await context.close();
    }
  });
});

// --- Audit log ----------------------------------------------------------------------------------

test.describe("admin: audit log", () => {
  test("rows show usernames, and a filter narrows them to the matching action", async ({ browser, request }) => {
    const run = await prepareRun(request);
    const context = await browser.newContext();
    const page = await context.newPage();
    try {
      // Deactivating then reactivating the run's user writes two user.update rows that name them.
      const csrf = await signInAPI(request, run.admin.username, run.admin.password);
      const off = await request.patch(`/api/users/${run.user.id}`, { headers: { "X-CSRF-Token": csrf }, data: { active: false } });
      expect(off.status()).toBe(204);
      const on = await request.patch(`/api/users/${run.user.id}`, { headers: { "X-CSRF-Token": csrf }, data: { active: true } });
      expect(on.status()).toBe(204);

      await signInUI(page, run.admin.username, run.admin.password, "administrator");
      await openAdmin(page, "audit");

      const list = page.getByRole("region", { name: "Audit events. Scroll sideways to see more." }).or(page.getByRole("list", { name: "Audit events" }));
      await expect(list.getByText(run.admin.username).first()).toBeVisible();
      await expect(statusLine(page, /events shown\.|All matching events are shown\./)).toBeVisible();

      await page.getByLabel("Action", { exact: true }).fill("user.update");
      await page.getByRole("button", { name: "Apply filters", exact: true }).click();
      await expect(statusLine(page, /events shown\.|All matching events are shown\./)).toBeVisible();
      await expect(list.getByText("user.update").first()).toBeVisible();
      await expect(list.getByText("call_policy_defaults.update")).toHaveCount(0);
    } finally {
      await context.close();
    }
  });
});

// --- Diagnostics --------------------------------------------------------------------------------

test.describe("admin: diagnostics", () => {
  test("diagnostics shows the same active user count the server reports", async ({ browser, request }) => {
    const run = await prepareRun(request);
    const context = await browser.newContext();
    const page = await context.newPage();
    try {
      await signInUI(page, run.admin.username, run.admin.password, "administrator");
      const server = (await (await page.request.get("/api/v1/admin/diagnostics")).json()) as { users: { active: number } };

      await openAdmin(page, "diagnostics");
      const stat = page.locator(".ch-stat").filter({ has: page.getByText("Active users", { exact: true }) }).locator(".ch-stat-value");
      await expect(stat).toHaveText(String(server.users.active));
    } finally {
      await context.close();
    }
  });
});

// --- Content access -----------------------------------------------------------------------------

test.describe("admin: content access", () => {
  test("View calls stays disabled until a reason is entered, and a read records an admin.content_access row", async ({ browser, request }) => {
    const run = await prepareRun(request);
    const context = await browser.newContext();
    const page = await context.newPage();
    try {
      await signInUI(page, run.admin.username, run.admin.password, "administrator");
      await openAdmin(page, "content");
      await page.getByLabel("User", { exact: true }).selectOption({ label: run.user.username });

      const view = page.getByRole("button", { name: "View calls", exact: true });
      await expect(view).toBeDisabled();

      const reason = `Ticket ${run.t} for the test`;
      await page.getByLabel("Reason for access", { exact: true }).fill(reason);
      await expect(view).toBeEnabled();
      const listed = page.waitForResponse((r) => new URL(r.url()).pathname === `/api/v1/admin/users/${run.user.id}/calls` && r.request().method() === "GET");
      await view.click();
      expect((await listed).status()).toBe(200);
      await expect(page.getByRole("heading", { level: 2, name: `Calls for ${run.user.username}` })).toBeVisible();

      // The audit filter shows the content-access row for the owner, written by this administrator.
      await openAdmin(page, "audit");
      await page.getByLabel("Action", { exact: true }).fill("admin.content_access");
      await page.getByRole("button", { name: "Apply filters", exact: true }).click();
      const list = page.getByRole("region", { name: "Audit events. Scroll sideways to see more." }).or(page.getByRole("list", { name: "Audit events" }));
      await expect(list.getByText("admin.content_access").first()).toBeVisible();
      await expect(list.getByText(run.user.username).first()).toBeVisible();
    } finally {
      await context.close();
    }
  });
});

// --- Sharing AI profiles and the private-endpoint policy --------------------------------------

test.describe("admin: sharing and private endpoints", () => {
  test("a shared AI profile appears read-only for the user, with no key in the page", async ({ browser, request }) => {
    const run = await prepareRun(request);
    const adminContext = await browser.newContext();
    const adminPage = await adminContext.newPage();
    const userContext = await browser.newContext();
    const userPage = await userContext.newPage();
    const profileName = `Shared ${run.t}`;
    const secret = `shared-key-${run.t}`;
    try {
      await signInUI(adminPage, run.admin.username, run.admin.password, "administrator");
      const csrf = await csrfFromPage(adminPage);
      const created = await adminPage.request.post("/api/v1/ai-profiles", {
        headers: { "X-CSRF-Token": csrf },
        data: { name: profileName, protocol: "realtime_ws", endpoint_url: SIM_REALTIME, model: "sim-model", voice: "alloy", api_key: secret },
      });
      expect(created.status(), "create the shared AI profile").toBe(201);
      const profileId = ((await created.json()) as { id: string }).id;

      const granted = await adminPage.request.put(`/api/v1/ai-profiles/${profileId}/grants/${run.user.id}`, { headers: { "X-CSRF-Token": csrf } });
      expect(granted.status()).toBeLessThan(300);

      await signInUI(userPage, run.user.username, run.user.password, "user");
      await userPage.getByRole("button", { name: "AI profiles", exact: true }).click();
      const shared = userPage.getByRole("list", { name: "Shared with you" });
      await expect(shared.getByText(profileName, { exact: true })).toBeVisible();

      // Read-only: no edit or delete controls in the shared list, and the key never reaches the page.
      await expect(shared.getByRole("button", { name: /Edit|Delete/ })).toHaveCount(0);
      expect(await userPage.content()).not.toContain(secret);
    } finally {
      await adminContext.close();
      await userContext.close();
    }
  });

  test("with private endpoints set to administrators, a user's loopback profile validates as blocked; the setting is restored", async ({ browser, request }) => {
    const run = await prepareRun(request);
    const adminApi = await signInAPI(request, run.admin.username, run.admin.password);
    const context = await browser.newContext();
    const page = await context.newPage();
    try {
      const set = await request.put("/api/v1/admin/ai-endpoint-policy", { headers: { "X-CSRF-Token": adminApi }, data: { access: "administrators" } });
      expect(set.status()).toBe(200);

      await signInUI(page, run.user.username, run.user.password, "user");
      const userCsrf = await csrfFromPage(page);
      const created = await page.request.post("/api/v1/ai-profiles", {
        headers: { "X-CSRF-Token": userCsrf },
        data: { name: `Loopback ${run.t}`, protocol: "realtime_ws", endpoint_url: SIM_REALTIME, model: "sim-model", voice: "alloy", api_key: simKey() },
      });
      expect(created.status()).toBe(201);
      const profileId = ((await created.json()) as { id: string }).id;

      const validated = await page.request.post(`/api/v1/ai-profiles/${profileId}/validate`, { headers: { "X-CSRF-Token": userCsrf } });
      expect(validated.status()).toBe(200);
      const result = (await validated.json()) as { connectivity_status: string; connectivity_reason: string };
      expect(result.connectivity_status).toBe("failed");
      expect(result.connectivity_reason).toBe("endpoint_blocked");
    } finally {
      // Restore the default in finally, so profiles.spec.ts and later tests find the server as it started.
      const restoreCsrf = await signInAPI(request, run.admin.username, run.admin.password);
      const restored = await request.put("/api/v1/admin/ai-endpoint-policy", { headers: { "X-CSRF-Token": restoreCsrf }, data: { access: "all_users" } });
      expect(restored.status(), "restore private endpoint access to all_users").toBe(200);
      await context.close();
    }
  });
});

// --- Non-administrators ---------------------------------------------------------------------------

test.describe("admin: access for a non-administrator", () => {
  test("no Administration navigation, a restricted message on /admin, and 403 from admin APIs", async ({ browser, request }) => {
    const run = await prepareRun(request);
    const context = await browser.newContext();
    const page = await context.newPage();
    try {
      await signInUI(page, run.user.username, run.user.password, "user");
      await expect(page.getByRole("navigation", { name: "Sections" }).getByRole("button", { name: "Administration", exact: true })).toHaveCount(0);

      await page.goto("/admin/audit");
      await expect(page.getByText("This page is available to administrators only.", { exact: true })).toBeVisible();

      expect((await page.request.get("/api/v1/admin/diagnostics")).status()).toBe(403);
      expect((await page.request.get("/api/v1/audit-events")).status()).toBe(403);
    } finally {
      await context.close();
    }
  });
});

// --- Layout and accessibility at each required width ----------------------------------------------

for (const width of [
  { name: "320x640", viewport: { width: 320, height: 640 } },
  { name: "360x800", viewport: { width: 360, height: 800 } },
  { name: "768x1024", viewport: { width: 768, height: 1024 } },
  { name: "1440x900", viewport: { width: 1440, height: 900 } },
]) {
  test.describe(`admin layout ${width.name}`, () => {
    test.use({ viewport: width.viewport });

    test("every admin page avoids horizontal scrolling and has no serious accessibility violations", async ({ browser, request }) => {
      const run = await prepareRun(request);
      const context: BrowserContext = await browser.newContext({ viewport: width.viewport });
      const page = await context.newPage();
      try {
        await signInUI(page, run.admin.username, run.admin.password, "administrator");
        for (const area of Object.keys(AREA_LABELS) as AdminArea[]) {
          await openAdmin(page, area);
          await expectNoHorizontalOverflow(page);
          await expectNoSeriousA11y(page, `${area} at ${width.name}`);
        }
        // The Administration item is in the Administration group of the sidebar, which is the Menu panel on phones.
        await openMenuIfPhone(page);
        // The administration group is unnamed so "Administration" is announced once: select its item in Sections.
        const adminItem = page.getByRole("navigation", { name: "Sections", exact: true }).locator("li").filter({ has: page.getByRole("button", { name: "Administration", exact: true }) });
        if (width.viewport.width === 360) {
          // Six destinations for an administrator: Dashboard, Calls, AI profiles, Connected apps, Settings and Administration.
          await expect(page.getByRole("navigation", { name: "Sections" }).locator("li")).toHaveCount(6);
        }
        // The full label at every width, including 320px. Its visible text is also its accessible name
        // (no aria-label), so the two cannot differ. An earlier short label with an aria-label for the
        // full word left them different.
        const adminButton = adminItem.locator("button");
        await expect(adminButton).toHaveText("Administration");
        await expect(adminButton).toHaveAccessibleName("Administration");
        // The label must fit its button: no clipping, and no horizontal scroll inside the button.
        const clipped = await adminButton.evaluate((el) => el.scrollWidth - el.clientWidth);
        expect(clipped, "Administration label width minus button width").toBeLessThanOrEqual(0);
        // scrollWidth alone passes when the word breaks across lines, which is the case this check
        // must catch. The label is one word, so its text range must be one line box: a range over the
        // text node has one client rect when it does not wrap.
        const lines = await adminButton.evaluate((el) => {
          const text = el.firstChild;
          if (!text || text.nodeType !== Node.TEXT_NODE) return -1;
          const range = document.createRange();
          range.selectNodeContents(text);
          return range.getClientRects().length;
        });
        expect(lines, "Administration label lines at this width").toBe(1);
      } finally {
        await context.close();
      }
    });
  });
}
