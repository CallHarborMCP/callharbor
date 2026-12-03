import { createHash, randomBytes } from "node:crypto";
import { expect, test, type APIRequestContext, type Page, type Playwright } from "@playwright/test";
import { captureChecked, widths } from "./visual-helpers";

// Visual regression of the main server (4173), which is the only server with OAuth, MCP and
// OIDC sign-in in the visual matrix. The visual server has no public URL, so OAuth and MCP
// routes do not exist there, and it has no OIDC provider either.
//
// Covered here: the OAuth consent screen, the Connected apps list, and the sign-in form with
// its "Continue with Sim" OIDC link, signed out in a fresh context.
//
// Each test that needs an account creates its own user through the admin API, so a connected
// apps capture always shows exactly the one grant that test made, whatever order the tests run in.

const ORIGIN = "http://127.0.0.1:4173";
const RESOURCE = `${ORIGIN}/mcp`;
// The client callback is a distinct origin that nothing serves. The test answers it locally,
// so the authorization redirect completes instead of aborting.
const CALLBACK_ORIGIN = "http://127.0.0.1:48124";
const CALLBACK = `${CALLBACK_ORIGIN}/cb`;
const ROOT_USERNAME = "root";
const ROOT_PASSWORD = "correct horse battery root";
const CONSENT_HEADING = "Allow app access to CallHarbor";

function pkceChallenge(): string {
  return createHash("sha256").update(randomBytes(32).toString("base64url")).digest("base64url");
}

async function ensureAdministrator(api: APIRequestContext) {
  const status = await api.get(`${ORIGIN}/api/setup`);
  expect(status.ok()).toBeTruthy();
  const body = (await status.json()) as { setup_required: boolean };
  if (body.setup_required) {
    const created = await api.post(`${ORIGIN}/api/setup`, { data: { username: ROOT_USERNAME, password: ROOT_PASSWORD } });
    expect(created.status()).toBe(201);
  }
}

/** Creates a user with a per-run name and password through the admin API. */
async function createUser(playwright: Playwright): Promise<{ username: string; password: string }> {
  const api = await playwright.request.newContext({ baseURL: ORIGIN });
  await ensureAdministrator(api);
  const login = await api.post("/api/session", { data: { username: ROOT_USERNAME, password: ROOT_PASSWORD } });
  expect(login.status()).toBe(200);
  const csrf = ((await login.json()) as { csrf_token: string }).csrf_token;
  const token = randomBytes(5).toString("hex");
  const user = { username: `visual-app-${token}`, password: `visual-app-pass-${token}-long` };
  const created = await api.post("/api/users", {
    headers: { "X-CSRF-Token": csrf },
    data: { ...user, role: "user" },
  });
  expect(created.status()).toBe(201);
  await api.dispose();
  return user;
}

/** Registers a public client with the real dynamic registration endpoint. */
async function registerClient(playwright: Playwright, clientName: string): Promise<string> {
  const api = await playwright.request.newContext({ baseURL: ORIGIN });
  const response = await api.post(`${ORIGIN}/oauth/register`, {
    data: {
      client_name: clientName,
      redirect_uris: [CALLBACK],
      token_endpoint_auth_method: "none",
      grant_types: ["authorization_code", "refresh_token"],
      response_types: ["code"],
    },
  });
  expect(response.status(), `register ${clientName}`).toBe(201);
  const { client_id } = (await response.json()) as { client_id: string };
  await api.dispose();
  return client_id;
}

/** The authorization URL for a client. Opening it, once signed in, shows the consent screen. */
function authorizeURL(clientID: string): string {
  const params = new URLSearchParams({
    response_type: "code",
    client_id: clientID,
    redirect_uri: CALLBACK,
    code_challenge: pkceChallenge(),
    code_challenge_method: "S256",
    state: "visual-state",
    scope: "mcp:read mcp:call",
    resource: RESOURCE,
  });
  return `${ORIGIN}/oauth/authorize?${params.toString()}`;
}

async function signInAs(page: Page, user: { username: string; password: string }) {
  await page.goto(`${ORIGIN}/`);
  await expect(page.getByRole("heading", { name: "Sign in to CallHarbor" })).toBeVisible();
  await page.getByLabel("Username").fill(user.username);
  await page.getByLabel("Password").fill(user.password);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(page.getByText(`Signed in as ${user.username} (user)`)).toBeVisible();
}

test.beforeEach(async ({ page }) => {
  await page.context().route(`${CALLBACK_ORIGIN}/**`, async (route) => {
    await route.fulfill({ status: 200, contentType: "text/plain", body: "callback received" });
  });
});

for (const width of [390, 1440] as const) {
  test.describe(`consent screen at ${width}px`, () => {
    test(`consent screen at ${width}px`, async ({ page, playwright }) => {
      const size = widths[width];
      await page.setViewportSize(size);
      const user = await createUser(playwright);
      const clientID = await registerClient(playwright, "Harbor Assistant");
      await signInAs(page, user);
      await page.goto(authorizeURL(clientID));
      await expect(page.getByRole("heading", { level: 1, name: CONSENT_HEADING })).toBeVisible();
      // The client id and the signed-in user name are generated per run, so they are masked.
      await captureChecked(page, size, `oauth-consent-${width}`, {
        mask: [page.locator(".ch-identity-value"), page.locator(".ch-consent-footer")],
      });
    });
  });

  test(`connected apps lists an approved client at ${width}px`, async ({ page, playwright }) => {
    const size = widths[width];
    await page.setViewportSize(size);
    const user = await createUser(playwright);
    const clientID = await registerClient(playwright, "Notes Sync");
    await signInAs(page, user);
    // The grant is created through the product's own consent screen: the user allows the client.
    await page.goto(authorizeURL(clientID));
    await expect(page.getByRole("heading", { level: 1, name: CONSENT_HEADING })).toBeVisible();
    // Wait for the decision request to finish before leaving the page, so the grant is stored.
    const decided = page.waitForResponse((r) => r.url().includes("/api/oauth/requests/") && r.url().endsWith("/decision"));
    await page.getByRole("button", { name: "Allow", exact: true }).click();
    expect((await decided).status(), "consent decision accepted").toBe(200);
    await page.goto(`${ORIGIN}/`);
    await expect(page.getByText(`Signed in as ${user.username} (user)`)).toBeVisible();
    await page.getByRole("button", { name: "Connected apps", exact: true }).click();
    await expect(page.getByRole("heading", { level: 1, name: "Connected apps" })).toBeVisible();
    await expect(page.getByRole("button", { name: "Revoke access" }).first()).toBeVisible();
    await expect(page.locator(".ch-grant-list").getByText("Notes Sync", { exact: true })).toBeVisible();
    // The client id is generated per run, the grant dates come from the run's clock, and the
    // signed-in header names the per-run user, so all three are masked. Only the client id's
    // <code> is masked. The scope codes (mcp:read, mcp:call) are fixed and stay visible.
    await captureChecked(page, size, `connected-apps-${width}`, {
      mask: [
        page.locator(".ch-grant-main > .ch-break > code"),
        page.locator(".ch-grant-dates"),
        page.getByText(`Signed in as ${user.username} (user)`),
      ],
    });
  });

  // The sign-in form on the main server shows the OIDC provider link. It is captured signed out,
  // in a fresh context, so no session from another test can change the screen.
  test(`sign-in with the Sim OIDC link at ${width}px`, async ({ page, playwright }) => {
    const size = widths[width];
    await page.setViewportSize(size);
    const api = await playwright.request.newContext({ baseURL: ORIGIN });
    await ensureAdministrator(api);
    await api.dispose();
    await page.goto(`${ORIGIN}/`);
    await expect(page.getByRole("heading", { name: "Sign in to CallHarbor" })).toBeVisible();
    const link = page.getByRole("link", { name: "Continue with Sim" });
    await expect(link).toBeVisible();
    // Regression: the provider link was a bare inline link about 17px high, under the 24px WCAG 2.2
    // target minimum, and it sat against the Sign in button. It must be a 24px-minimum box with
    // space above it, clear of the button.
    const linkBox = await link.boundingBox();
    const button = await page.getByRole("button", { name: "Sign in", exact: true }).boundingBox();
    expect(linkBox, "provider link is rendered").toBeTruthy();
    expect(button, "sign-in button is rendered").toBeTruthy();
    expect(linkBox!.height, "provider link height").toBeGreaterThanOrEqual(24);
    expect(linkBox!.y - (button!.y + button!.height), "space between the button and the provider link").toBeGreaterThanOrEqual(8);
    await captureChecked(page, size, `oidc-sign-in-${width}`);
  });
}
