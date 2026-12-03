import { createHash, randomBytes } from "node:crypto";
import { expect, test, type APIRequestContext, type Page, type Playwright } from "@playwright/test";
import { captureChecked, expectNoHorizontalScroll, expectNoSeriousA11y, expectViewport, widths } from "./visual-helpers";
import { OAUTH_USER, visualPassword } from "./visual-fixture";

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

/**
 * The OAuth user has a fixed name, so the "Signed in as" header is the same on every run and needs no
 * mask. Its password is derived from the run key, like the other visual accounts, so it is the same in
 * every process of the run: a restarted worker signs in with the same password. Each test calls
 * createUser, and the first call creates the user. Later calls, from this process or a restarted
 * worker, get 409 username_taken, which means the user already exists, so the test continues. Each test
 * revokes the user's existing grants before it grants its own client (see clearGrants), so the
 * connected-apps list shows exactly that test's row on every width and repeat.
 */
async function createUser(playwright: Playwright): Promise<{ username: string; password: string }> {
  const user = { username: OAUTH_USER, password: visualPassword(OAUTH_USER) };
  const api = await playwright.request.newContext({ baseURL: ORIGIN });
  await ensureAdministrator(api);
  const login = await api.post("/api/session", { data: { username: ROOT_USERNAME, password: ROOT_PASSWORD } });
  expect(login.status()).toBe(200);
  const csrf = ((await login.json()) as { csrf_token: string }).csrf_token;
  const created = await api.post("/api/users", {
    headers: { "X-CSRF-Token": csrf },
    data: { ...user, role: "user" },
  });
  if (created.status() === 409) {
    const body = (await created.json()) as { error?: { code?: string } };
    expect(body.error?.code, `create ${OAUTH_USER} conflict`).toBe("username_taken");
  } else {
    expect(created.status(), `create ${OAUTH_USER}`).toBe(201);
  }
  await api.dispose();
  return user;
}

/**
 * Revokes every grant the user holds, through the product's grant API, so the next capture lists only
 * the grant it makes. The user signs in first, and the revoke is sent with the CSRF token from the
 * session, as the product's own Connected apps screen does.
 */
async function clearGrants(page: Page, user: { username: string; password: string }) {
  const response = await page.request.get(`${ORIGIN}/api/oauth/grants`);
  expect(response.status(), "list grants").toBe(200);
  const body = (await response.json()) as { grants?: { id: string }[] };
  if (!body.grants?.length) return;
  const session = await page.request.get(`${ORIGIN}/api/session`);
  const csrf = ((await session.json()) as { csrf_token: string }).csrf_token;
  for (const grant of body.grants) {
    const revoked = await page.request.delete(`${ORIGIN}/api/oauth/grants/${encodeURIComponent(grant.id)}`, {
      headers: { "X-CSRF-Token": csrf },
    });
    expect(revoked.status(), `revoke grant ${grant.id} for ${user.username}`).toBe(204);
  }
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

// The consent and connected-apps screens at 390, 768 and 1440 have baselines. 320 and 360 have no
// baseline: at those widths the consent card is one column with the same controls as at 390. They
// get the layout checks without a screenshot, in the test below the loop.
test.describe("OAuth consent and connected apps", () => {
  // Two clients are registered once for this group, not once per width. Their names are the ones the
  // baselines show: "Harbor Assistant" on the consent screen, "Notes Sync" in the connected-apps list.
  // A consent test only opens an authorization request and never allows it, and the consent screen has
  // no path that skips it for an existing grant, so one client serves every width. The connected-apps
  // tests need a grant: each one revokes the user's grants first (clearGrants), then allows the client,
  // so its list shows only that grant. The ids are held in this describe's variables and set in
  // beforeAll, so a restarted worker registers again rather than reusing stale state.
  let consentClientID = "";
  let notesClientID = "";

  test.beforeAll(async ({ playwright }) => {
    consentClientID = await registerClient(playwright, "Harbor Assistant");
    notesClientID = await registerClient(playwright, "Notes Sync");
  });

  for (const width of [390, 768, 1440] as const) {
    test(`consent screen at ${width}px`, async ({ page, playwright }) => {
      const size = widths[width];
      await page.setViewportSize(size);
      const user = await createUser(playwright);
      await signInAs(page, user);
      await page.goto(authorizeURL(consentClientID));
      await expect(page.getByRole("heading", { level: 1, name: CONSENT_HEADING })).toBeVisible();
      // The client id is generated per run, so it is masked. The user name is fixed, so the footer
      // is not masked: its layout and its "Not you? Sign out" button are part of the baseline.
      await captureChecked(page, size, `oauth-consent-${width}`, {
        mask: [page.locator(".ch-identity-value")],
      });
    });

    test(`connected apps lists an approved client at ${width}px`, async ({ page, playwright }) => {
      const size = widths[width];
      await page.setViewportSize(size);
      const user = await createUser(playwright);
      await signInAs(page, user);
      // Earlier widths and repeats leave grants on this user. Revoke them, so this capture lists only
      // the grant it makes below.
      await clearGrants(page, user);
      // The grant is created through the product's own consent screen: the user allows the client.
      await page.goto(authorizeURL(notesClientID));
      await expect(page.getByRole("heading", { level: 1, name: CONSENT_HEADING })).toBeVisible();
      // Wait for the decision request to finish before leaving the page, so the grant is stored.
      const decided = page.waitForResponse((r) => r.url().includes("/api/oauth/requests/") && r.url().endsWith("/decision"));
      await page.getByRole("button", { name: "Allow", exact: true }).click();
      expect((await decided).status(), "consent decision accepted").toBe(200);
      // The decision redirects the browser to the client callback. Wait for that redirect to finish, so the
      // next navigation is not aborted by it (the same wait as the deny test in oauth.spec.ts).
      await page.waitForURL(`${CALLBACK_ORIGIN}/**`);
      await page.goto(`${ORIGIN}/`);
      await expect(page.getByText(`Signed in as ${user.username} (user)`)).toBeVisible();
      await page.getByRole("button", { name: "Connected apps", exact: true }).click();
      await expect(page.getByRole("heading", { level: 1, name: "Connected apps" })).toBeVisible();
      await expect(page.getByRole("button", { name: "Revoke access" }).first()).toBeVisible();
      await expect(page.locator(".ch-grant-list").getByText("Notes Sync", { exact: true })).toBeVisible();
      // The client id is generated per run and the grant dates come from the run's clock, so both are
      // masked. The user name is fixed, so the signed-in header is not masked. The scope codes
      // (mcp:read, mcp:call) are fixed and stay visible.
      await captureChecked(page, size, `connected-apps-${width}`, {
        mask: [page.locator(".ch-grant-main > .ch-break > code"), page.locator(".ch-grant-dates")],
      });
    });
  }

  // The consent screen at the two narrowest phone widths. No screenshot: the 390 baseline already
  // covers the layout, and this checks what a baseline cannot fail on by itself: the viewport, no
  // horizontal scroll, the Allow control in view, and the axe rules.
  for (const width of [320, 360] as const) {
    test(`consent screen at ${width}px has no horizontal scroll and no serious accessibility violations`, async ({ page, playwright }) => {
      const size = widths[width];
      await page.setViewportSize(size);
      const user = await createUser(playwright);
      await signInAs(page, user);
      await page.goto(authorizeURL(consentClientID));
      await expect(page.getByRole("heading", { level: 1, name: CONSENT_HEADING })).toBeVisible();
      await expectViewport(page, size.width, size.height);
      await expectNoHorizontalScroll(page);
      // The Allow control is below the first screen on a phone, so the check scrolls it into view and
      // then asserts it is in the viewport. That proves it can be reached at this width.
      const allow = page.getByRole("button", { name: "Allow", exact: true });
      await allow.scrollIntoViewIfNeeded();
      await expect(allow).toBeInViewport();
      await expectNoSeriousA11y(page);
    });
  }
});

// The sign-in form on the main server shows the OIDC provider link. It is captured signed out,
// in a fresh context, so no session from another test can change the screen.
for (const width of [390, 768, 1440] as const) {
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
