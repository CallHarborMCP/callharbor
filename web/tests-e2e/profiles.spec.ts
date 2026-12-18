import { generateKeyPairSync, randomBytes } from "node:crypto";
import { expect, test, type APIRequestContext, type Locator, type Page } from "@playwright/test";
import AxeBuilder from "@axe-core/playwright";

// AI profile and Telnyx profile lifecycle against the real Go server and the
// loopback voice simulator (internal/voicesim). No paid provider is contacted:
// every AI endpoint is 127.0.0.1, admitted by CALLHARBOR_AI_PRIVATE_NETWORKS in
// playwright.config.ts. Telnyx profiles are created, edited and deleted only.
// Validate is never clicked for Telnyx, because the binary hard-codes the real
// Telnyx API base URL. Each run creates its own users, so no order is assumed.
const SIM_ORIGIN = "http://127.0.0.1:4176";
const ROOT_USERNAME = "root";
const ROOT_PASSWORD = "correct horse battery root";
const REALTIME_ENDPOINT = `ws://127.0.0.1:4176/v1/realtime`;
const LIVE_ENDPOINT = `ws://127.0.0.1:4176/v1/live/sessions`;

function simKey(): string {
  const key = process.env.CALLHARBOR_E2E_VOICESIM_KEY ?? "";
  if (key.length < 16) throw new Error("CALLHARBOR_E2E_VOICESIM_KEY is not set; playwright.config.ts sets it");
  return key;
}

/** A profile key the simulator accepts. Only profiles that must verify store it. */
function acceptedKey(): string {
  return simKey();
}

interface Observation {
  readonly path: string;
  readonly protocol: string;
  readonly model: string;
  readonly auth_ok: boolean;
}

/** GET /_sim/observations returns a bare JSON array of observations. */
async function observations(api: APIRequestContext): Promise<Observation[]> {
  const response = await api.get(`${SIM_ORIGIN}/_sim/observations`, {
    headers: { Authorization: `Bearer ${simKey()}` },
  });
  expect(response.status()).toBe(200);
  return (await response.json()) as Observation[];
}

async function resetSimulator(api: APIRequestContext): Promise<void> {
  const response = await api.put(`${SIM_ORIGIN}/_sim/reset`, {
    headers: { Authorization: `Bearer ${simKey()}` },
  });
  expect(response.status()).toBeLessThan(300);
}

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

async function createUser(api: APIRequestContext, csrf: string, username: string, password: string) {
  const response = await api.post("/api/users", {
    headers: { "X-CSRF-Token": csrf },
    data: { username, password, role: "user" },
  });
  expect(response.status(), `create user ${username}`).toBe(201);
}

/** Creates two users unique to this run and returns their names and shared password. */
async function prepareUsers(api: APIRequestContext) {
  const token = randomBytes(5).toString("hex");
  const password = `profiles-pass-${token}-long`;
  const a = `prof-a-${token}`;
  const b = `prof-b-${token}`;
  await ensureAdministrator(api);
  const csrf = await signInAPI(api, ROOT_USERNAME, ROOT_PASSWORD);
  await createUser(api, csrf, a, password);
  await createUser(api, csrf, b, password);
  // A fresh profile server defaults to administrators, which blocks the user-owned
  // loopback profiles this file validates. Set all_users here, before any test
  // creates a profile. admin.spec.ts changes the setting only inside its own test
  // and restores it in finally, and this single-worker project never runs the two
  // files at the same time.
  const policy = await api.put("/api/v1/admin/ai-endpoint-policy", { headers: { "X-CSRF-Token": csrf }, data: { access: "all_users" } });
  expect(policy.status(), "set private endpoint access to all_users for loopback profiles").toBe(200);
  return { a, b, password };
}

async function csrfFromPage(page: Page): Promise<string> {
  const response = await page.request.get("/api/session");
  expect(response.status()).toBe(200);
  return ((await response.json()) as { csrf_token: string }).csrf_token;
}

async function signIn(page: Page, username: string, password: string) {
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "Sign in to CallHarbor" })).toBeVisible();
  await page.getByLabel("Username", { exact: true }).fill(username);
  await page.getByLabel("Password", { exact: true }).fill(password);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(page.getByText(`Signed in as ${username} (user)`)).toBeAttached();
}

async function openProfiles(page: Page) {
  await page.getByRole("button", { name: "AI profiles", exact: true }).click();
  await expect(page.getByRole("heading", { level: 2, name: "Your AI profiles" })).toBeVisible();
  await expect(page.getByRole("heading", { level: 2, name: "Telnyx profiles" })).toBeVisible();
}

/** The AI profiles section, in list mode. Its heading names the region. */
function aiRegion(page: Page): Locator {
  return page.getByRole("region", { name: "Your AI profiles", exact: true });
}

/** The Telnyx profiles section, in list mode. */
function telnyxRegion(page: Page): Locator {
  return page.getByRole("region", { name: "Telnyx profiles", exact: true });
}

function aiItem(page: Page, name: string): Locator {
  return aiRegion(page).locator("li.ch-profile").filter({ has: page.getByText(name, { exact: true }) });
}

function telnyxItem(page: Page, name: string): Locator {
  return telnyxRegion(page).locator("li.ch-profile").filter({ has: page.getByText(name, { exact: true }) });
}

/** Fills and submits the AI profile form. The form is not in the list region, so this runs after the form opens. */
async function createProfile(
  page: Page,
  fields: { name: string; protocol: "Realtime (WebSocket)" | "GPT-Live (WebSocket)"; endpoint: string; model: string; voice: string; apiKey?: string },
) {
  await page.getByRole("button", { name: "New AI profile", exact: true }).click();
  await page.getByLabel("Name", { exact: true }).fill(fields.name);
  await page.getByLabel("Protocol", { exact: true }).selectOption({ label: fields.protocol });
  await page.getByLabel("Endpoint URL", { exact: true }).fill(fields.endpoint);
  await page.getByLabel("Model", { exact: true }).fill(fields.model);
  await page.getByLabel("Voice", { exact: true }).fill(fields.voice);
  if (fields.apiKey !== undefined) {
    await page.getByLabel("API key", { exact: true }).fill(fields.apiKey);
  }
  await page.getByRole("button", { name: "Create profile", exact: true }).click();
  await expect(aiRegion(page).getByRole("status")).toHaveText(`Created ${fields.name}.`);
}

/** Opens the edit form for an AI profile by its name. */
async function editAIProfile(page: Page, name: string) {
  await aiItem(page, name).getByRole("button", { name: "Edit", exact: true }).click();
  await expect(page.getByRole("heading", { level: 2, name: `Edit ${name}` })).toBeVisible();
}

test.describe("AI profiles", () => {
  test("the AI profile form has no axe violations", async ({ page, request }) => {
    const users = await prepareUsers(request);
    await signIn(page, users.a, users.password);
    await openProfiles(page);

    await page.getByRole("button", { name: "New AI profile", exact: true }).click();
    await expect(page.getByRole("button", { name: "Create profile", exact: true })).toBeVisible();
    const results = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21aa", "wcag22aa"]).analyze();
    expect(results.violations).toEqual([]);
  });

  test("a Realtime profile verifies through the simulator, and the key never reaches the page or the list", async ({ page, request }) => {
    const users = await prepareUsers(request);
    const key = acceptedKey();

    await signIn(page, users.a, users.password);
    await openProfiles(page);
    await createProfile(page, {
      name: "Realtime desk",
      protocol: "Realtime (WebSocket)",
      endpoint: REALTIME_ENDPOINT,
      model: "gpt-realtime-sim",
      voice: "marin",
      apiKey: acceptedKey(),
    });

    await aiItem(page, "Realtime desk").getByRole("button", { name: "Validate connection", exact: true }).click();
    await expect(aiRegion(page).getByRole("status")).toHaveText("Realtime desk is verified.");
    await expect(aiItem(page, "Realtime desk").getByText("Verified", { exact: true })).toBeVisible();

    const seen = await observations(request);
    expect(seen.some((o) => o.path === "/v1/realtime" && o.model === "gpt-realtime-sim" && o.auth_ok)).toBe(true);

    // The key is write-only: it must not be in the DOM or in the list response.
    expect(await page.content()).not.toContain(key);
    const list = await page.request.get("/api/v1/ai-profiles");
    expect(await list.text()).not.toContain(key);
  });

  test("a GPT-Live profile verifies through its own protocol route", async ({ page, request }) => {
    const users = await prepareUsers(request);
    await signIn(page, users.b, users.password);
    await openProfiles(page);
    await createProfile(page, {
      name: "Live desk",
      protocol: "GPT-Live (WebSocket)",
      endpoint: LIVE_ENDPOINT,
      model: "gpt-live-sim",
      voice: "alloy",
      apiKey: acceptedKey(),
    });

    await aiItem(page, "Live desk").getByRole("button", { name: "Validate connection", exact: true }).click();
    await expect(aiRegion(page).getByRole("status")).toHaveText("Live desk is verified.");
    const seen = await observations(request);
    expect(seen.some((o) => o.path === "/v1/live/sessions" && o.auth_ok)).toBe(true);
  });

  test("editing a Live endpoint to the Realtime route reports a protocol mismatch", async ({ page, request }) => {
    const users = await prepareUsers(request);
    await signIn(page, users.a, users.password);
    await openProfiles(page);
    await createProfile(page, {
      name: "Mismatch desk",
      protocol: "GPT-Live (WebSocket)",
      endpoint: LIVE_ENDPOINT,
      model: "gpt-live-sim",
      voice: "alloy",
      apiKey: acceptedKey(),
    });

    await editAIProfile(page, "Mismatch desk");
    await page.getByLabel("Endpoint URL", { exact: true }).fill(REALTIME_ENDPOINT);
    await page.getByRole("button", { name: "Save changes", exact: true }).click();
    await expect(aiRegion(page).getByRole("status")).toHaveText("Saved Mismatch desk.");

    await aiItem(page, "Mismatch desk").getByRole("button", { name: "Validate connection", exact: true }).click();
    await expect(aiItem(page, "Mismatch desk").getByText("The endpoint speaks a different protocol from the one this profile selects.")).toBeVisible();
  });

  test("an endpoint that is not a WebSocket reports the not-websocket message", async ({ page, request }) => {
    const users = await prepareUsers(request);
    await signIn(page, users.a, users.password);
    await openProfiles(page);
    await createProfile(page, {
      name: "Text desk",
      protocol: "Realtime (WebSocket)",
      endpoint: REALTIME_ENDPOINT,
      model: "gpt-realtime-sim",
      voice: "marin",
      apiKey: acceptedKey(),
    });

    await editAIProfile(page, "Text desk");
    await page.getByLabel("Endpoint URL", { exact: true }).fill("ws://127.0.0.1:4176/v1/text-only");
    await page.getByRole("button", { name: "Save changes", exact: true }).click();
    await expect(aiRegion(page).getByRole("status")).toHaveText("Saved Text desk.");

    await aiItem(page, "Text desk").getByRole("button", { name: "Validate connection", exact: true }).click();
    await expect(aiItem(page, "Text desk").getByText("The endpoint did not accept a WebSocket connection. Check the URL.")).toBeVisible();
  });

  test("keeping the stored key on edit still verifies, and a wrong key is rejected", async ({ page, request }) => {
    const users = await prepareUsers(request);
    await signIn(page, users.a, users.password);
    await openProfiles(page);
    const goodKey = acceptedKey();
    const wrongKey = `sk-wrong-${randomBytes(12).toString("hex")}`;
    await createProfile(page, {
      name: "Key desk",
      protocol: "Realtime (WebSocket)",
      endpoint: REALTIME_ENDPOINT,
      model: "gpt-realtime-sim",
      voice: "marin",
      apiKey: goodKey,
    });

    // Replace the stored key with a wrong one. The simulator rejects it.
    await editAIProfile(page, "Key desk");
    await page.getByLabel("API key", { exact: true }).fill(wrongKey);
    await page.getByRole("button", { name: "Save changes", exact: true }).click();
    await expect(aiRegion(page).getByRole("status")).toHaveText("Saved Key desk.");
    await aiItem(page, "Key desk").getByRole("button", { name: "Validate connection", exact: true }).click();
    await expect(aiItem(page, "Key desk").getByText("The provider rejected the API key.")).toBeVisible();

    // Restore the good key. Then edit again leaving the key blank: the kept
    // key must verify, and the simulator must record auth_ok for that attempt.
    await editAIProfile(page, "Key desk");
    await expect(page.getByText("Key stored. Leave the field blank to keep it.")).toBeVisible();
    await page.getByLabel("API key", { exact: true }).fill(goodKey);
    await page.getByRole("button", { name: "Save changes", exact: true }).click();
    await expect(aiRegion(page).getByRole("status")).toHaveText("Saved Key desk.");

    await editAIProfile(page, "Key desk");
    await page.getByRole("button", { name: "Save changes", exact: true }).click();
    await expect(aiRegion(page).getByRole("status")).toHaveText("Saved Key desk.");
    await resetSimulator(request);
    await aiItem(page, "Key desk").getByRole("button", { name: "Validate connection", exact: true }).click();
    await expect(aiRegion(page).getByRole("status")).toHaveText("Key desk is verified.");
    const kept = await observations(request);
    expect(kept.some((o) => o.path === "/v1/realtime" && o.auth_ok)).toBe(true);

    // No key value, original or wrong, ever reaches the page.
    const html = await page.content();
    expect(html).not.toContain(goodKey);
    expect(html).not.toContain(wrongKey);
  });

  test("invalid endpoints are refused in the form and by the server", async ({ page, request }) => {
    const users = await prepareUsers(request);
    await signIn(page, users.a, users.password);
    await openProfiles(page);
    await page.getByRole("button", { name: "New AI profile", exact: true }).click();
    await page.getByLabel("Name", { exact: true }).fill("Bad endpoint");
    await page.getByLabel("Model", { exact: true }).fill("gpt-realtime-sim");
    await page.getByLabel("Voice", { exact: true }).fill("marin");

    for (const endpoint of ["ws://example.com/x", "https://example.com/x"]) {
      await page.getByLabel("Endpoint URL", { exact: true }).fill(endpoint);
      await page.getByRole("button", { name: "Create profile", exact: true }).click();
      await expect(page.getByLabel("Endpoint URL", { exact: true })).toHaveAttribute("aria-invalid", "true");
    }

    // The server refuses the same endpoints when sent directly, with no profile created.
    const csrf = await csrfFromPage(page);
    for (const endpoint of ["ws://example.com/x", "https://example.com/x"]) {
      const refused = await page.request.post("/api/v1/ai-profiles", {
        headers: { "X-CSRF-Token": csrf },
        data: {
          name: "Refused by server",
          protocol: "realtime_ws",
          endpoint_url: endpoint,
          model: "gpt-realtime-sim",
          voice: "marin",
          api_key: `sk-refused-${randomBytes(8).toString("hex")}`,
        },
      });
      expect(refused.status(), endpoint).toBe(400);
    }
  });

  test("set default moves the default badge, and delete asks for confirmation", async ({ page, request }) => {
    const users = await prepareUsers(request);
    await signIn(page, users.a, users.password);
    await openProfiles(page);
    await createProfile(page, { name: "First", protocol: "Realtime (WebSocket)", endpoint: REALTIME_ENDPOINT, model: "gpt-realtime-sim", voice: "marin", apiKey: acceptedKey() });
    await createProfile(page, { name: "Second", protocol: "GPT-Live (WebSocket)", endpoint: LIVE_ENDPOINT, model: "gpt-live-sim", voice: "alloy", apiKey: acceptedKey() });

    // The first profile is the default, so no warning shows yet.
    await expect(aiRegion(page).getByText("Calls are refused until you choose a default AI profile.", { exact: true })).toHaveCount(0);

    await aiItem(page, "Second").getByRole("button", { name: "Set as default", exact: true }).click();
    await expect(aiRegion(page).getByRole("status")).toHaveText("Second is now your default AI profile.");
    await expect(aiItem(page, "Second").getByText("Default", { exact: true })).toBeVisible();
    await expect(aiItem(page, "First").getByText("Default", { exact: true })).toHaveCount(0);

    await aiItem(page, "First").getByRole("button", { name: "Delete", exact: true }).click();
    const confirm = aiItem(page, "First").getByRole("group", { name: "Confirm deleting First" });
    await expect(confirm).toBeVisible();
    await confirm.getByRole("button", { name: "Keep profile", exact: true }).click();
    await expect(aiItem(page, "First")).toBeVisible();

    await aiItem(page, "First").getByRole("button", { name: "Delete", exact: true }).click();
    await aiItem(page, "First").getByRole("group", { name: "Confirm deleting First" }).getByRole("button", { name: "Delete profile", exact: true }).click();
    await expect(aiRegion(page).getByRole("status")).toHaveText("First was deleted.");
    await expect(aiItem(page, "First")).toHaveCount(0);
  });

  test("deleting the default with two other profiles left shows the no-default warning", async ({ page, request }) => {
    const users = await prepareUsers(request);
    await signIn(page, users.a, users.password);
    await openProfiles(page);
    await createProfile(page, { name: "Alpha", protocol: "Realtime (WebSocket)", endpoint: REALTIME_ENDPOINT, model: "gpt-realtime-sim", voice: "marin", apiKey: acceptedKey() });
    await createProfile(page, { name: "Beta", protocol: "GPT-Live (WebSocket)", endpoint: LIVE_ENDPOINT, model: "gpt-live-sim", voice: "alloy", apiKey: acceptedKey() });
    await createProfile(page, { name: "Gamma", protocol: "Realtime (WebSocket)", endpoint: REALTIME_ENDPOINT, model: "gpt-realtime-sim", voice: "marin", apiKey: acceptedKey() });

    // Alpha is the default. Deleting it leaves Beta and Gamma with no default.
    await aiItem(page, "Alpha").getByRole("button", { name: "Delete", exact: true }).click();
    await aiItem(page, "Alpha").getByRole("group", { name: "Confirm deleting Alpha" }).getByRole("button", { name: "Delete profile", exact: true }).click();
    await expect(aiRegion(page).getByRole("status")).toHaveText("Alpha was deleted.");
    await expect(aiRegion(page).getByRole("alert")).toHaveText("Calls are refused until you choose a default AI profile.");

    await aiItem(page, "Beta").getByRole("button", { name: "Set as default", exact: true }).click();
    await expect(aiRegion(page).getByRole("status")).toHaveText("Beta is now your default AI profile.");
    await expect(aiRegion(page).getByRole("alert")).toHaveCount(0);
  });

  test("a second user cannot see the first user's profiles", async ({ page, request, browser }) => {
    const users = await prepareUsers(request);
    await signIn(page, users.a, users.password);
    await openProfiles(page);
    await createProfile(page, { name: "Private to A", protocol: "Realtime (WebSocket)", endpoint: REALTIME_ENDPOINT, model: "gpt-realtime-sim", voice: "marin", apiKey: acceptedKey() });

    const other = await browser.newContext();
    try {
      const otherPage = await other.newPage();
      await signIn(otherPage, users.b, users.password);
      await openProfiles(otherPage);
      await expect(otherPage.getByText("You have no AI profiles yet.")).toBeVisible();
      await expect(otherPage.getByText("Private to A", { exact: true })).toHaveCount(0);
    } finally {
      await other.close();
    }
  });
});

test.describe("Telnyx profiles", () => {
  test("the Telnyx create form has no axe violations", async ({ page, request }) => {
    const users = await prepareUsers(request);
    await signIn(page, users.a, users.password);
    await openProfiles(page);

    await page.getByRole("button", { name: "New Telnyx profile", exact: true }).click();
    await expect(page.getByRole("form", { name: "New Telnyx profile", exact: true })).toBeVisible();
    const results = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21aa", "wcag22aa"]).analyze();
    expect(results.violations).toEqual([]);
  });

  test("a webhook key the server rejects shows the specific server copy, not the raw text", async ({ page, request }) => {
    const users = await prepareUsers(request);
    await signIn(page, users.a, users.password);
    await openProfiles(page);

    // The client only checks that the webhook key is non-empty, so this value reaches the server. The server
    // rejects it as invalid input: "invalid input: webhook_public_key must be a base64 Ed25519 key".
    await page.getByRole("button", { name: "New Telnyx profile", exact: true }).click();
    const form = page.getByRole("form", { name: "New Telnyx profile", exact: true });
    await form.getByLabel("Name", { exact: true }).fill("Bad key line");
    await form.getByLabel("Caller number", { exact: true }).fill("+15550001234");
    await form.getByLabel("Connection ID", { exact: true }).fill("conn-e2e-bad-key");
    await form.getByLabel("Telnyx API key", { exact: true }).fill(`KEY_telnyx_${randomBytes(4).toString("hex")}`);
    await form.getByLabel("Webhook public key", { exact: true }).fill("not-a-base64-ed25519-key");
    await form.getByRole("button", { name: "Create profile", exact: true }).click();

    const alert = form.getByRole("alert");
    await expect(alert).toHaveText(
      "The server rejected the profile. Check the name, caller number, connection ID and keys. The webhook public key must be a base64 Ed25519 public key.",
    );
    await expect(alert).not.toContainText("webhook_public_key");

    // The exact server string the unit test mocks. Asked directly, so the copy above is tied to real output.
    const csrf = await signInAPI(request, users.a, users.password);
    const probe = await request.post("/api/v1/telephony-profiles", {
      headers: { "X-CSRF-Token": csrf },
      data: { name: "Probe", caller_number: "+15550001234", connection_id: "conn-probe", api_key: "KEY_probe", webhook_public_key: "not-a-base64-ed25519-key" },
    });
    expect(probe.status()).toBe(400);
    expect((await probe.json()).error).toMatchObject({
      code: "invalid_input",
      message: "invalid input: webhook_public_key must be a base64 Ed25519 key",
    });
  });

  test("create, edit and delete a Telnyx profile without contacting Telnyx", async ({ page, request }) => {
    const users = await prepareUsers(request);
    const token = randomBytes(4).toString("hex");
    const apiKey = `KEY_telnyx_${token}`;
    const { publicKey } = generateKeyPairSync("ed25519");
    // The SPKI DER encoding of an Ed25519 key ends with the raw 32-byte public key.
    const webhookKey = publicKey.export({ format: "der", type: "spki" }).subarray(-32).toString("base64");

    // Any request to Telnyx would be a bug, so record every request URL.
    const outbound: string[] = [];
    page.on("request", (req) => {
      if (req.url().includes("telnyx.com")) outbound.push(req.url());
    });

    await signIn(page, users.a, users.password);
    await openProfiles(page);

    await page.getByRole("button", { name: "New Telnyx profile", exact: true }).click();
    const createForm = page.getByRole("form", { name: "New Telnyx profile", exact: true });
    await createForm.getByLabel("Name", { exact: true }).fill("Main Telnyx");
    await createForm.getByLabel("Caller number", { exact: true }).fill("+15550001234");
    await createForm.getByLabel("Connection ID", { exact: true }).fill("conn-e2e-42");
    await createForm.getByLabel("Telnyx API key", { exact: true }).fill(apiKey);
    await createForm.getByLabel("Webhook public key", { exact: true }).fill(webhookKey);
    await createForm.getByRole("button", { name: "Create profile", exact: true }).click();
    await expect(telnyxRegion(page).getByRole("status")).toHaveText("Created Main Telnyx.");

    // Write-only: neither secret is shown after saving.
    let html = await page.content();
    expect(html).not.toContain(apiKey);
    expect(html).not.toContain(webhookKey);

    await telnyxItem(page, "Main Telnyx").getByRole("button", { name: "Edit", exact: true }).click();
    const editForm = page.getByRole("form", { name: "Edit Main Telnyx", exact: true });
    await editForm.getByLabel("Caller number", { exact: true }).fill("+15550009876");
    await editForm.getByRole("button", { name: "Remove webhook public key", exact: true }).click();
    await editForm.getByRole("button", { name: "Save changes", exact: true }).click();
    await expect(telnyxRegion(page).getByRole("status")).toHaveText("Saved Main Telnyx. Validate the connection again.");
    await expect(telnyxItem(page, "Main Telnyx").getByText("+15550009876", { exact: true })).toBeVisible();

    await telnyxItem(page, "Main Telnyx").getByRole("button", { name: "Delete", exact: true }).click();
    await telnyxItem(page, "Main Telnyx").getByRole("group", { name: "Confirm deleting Main Telnyx" }).getByRole("button", { name: "Delete profile", exact: true }).click();
    await expect(telnyxRegion(page).getByRole("status")).toHaveText("Main Telnyx was deleted.");
    await expect(telnyxItem(page, "Main Telnyx")).toHaveCount(0);

    html = await page.content();
    expect(html).not.toContain(apiKey);
    expect(outbound, "no request left for Telnyx").toEqual([]);
  });
});

test.describe("AI profiles API secrets", () => {
  test("the profile list body never carries the key", async ({ page, request }) => {
    const users = await prepareUsers(request);
    await signIn(page, users.a, users.password);
    const key = `sk-listed-${randomBytes(10).toString("hex")}`;
    const csrf = await csrfFromPage(page);
    const created = await page.request.post("/api/v1/ai-profiles", {
      headers: { "X-CSRF-Token": csrf },
      data: {
        name: "Listed",
        protocol: "realtime_ws",
        endpoint_url: REALTIME_ENDPOINT,
        model: "gpt-realtime-sim",
        voice: "marin",
        api_key: key,
      },
    });
    expect(created.status()).toBe(201);
    const list = await page.request.get("/api/v1/ai-profiles");
    expect(list.status()).toBe(200);
    expect(await list.text()).not.toContain(key);
  });
});
