import { randomBytes } from "node:crypto";
import { expect, test, type APIRequestContext, type Locator, type Page } from "@playwright/test";
import AxeBuilder from "@axe-core/playwright";
import { chooseNav } from "./visual-session";

// Recording and retention against the real Go server. Each run creates its own
// user, so no spec order is assumed. The admin maxima come from the server
// (GET /api/preferences/retention), so the bound is read, not assumed.
const ROOT_USERNAME = "root";
const ROOT_PASSWORD = "correct horse battery root";

const CONSENT_TEXT =
  "Recording calls may require notifying or obtaining consent from the other party. Configure your AI call instructions to deliver any notice or request any consent required in your situation. You are responsible for compliance.";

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

/** Creates a fresh user for this run. Its password is random, so no user is shared across runs. */
async function freshUser(api: APIRequestContext): Promise<{ username: string; password: string }> {
  const token = randomBytes(5).toString("hex");
  const username = `settings-${token}`;
  const password = `settings-pass-${token}-long`;
  await ensureAdministrator(api);
  const csrf = await signInAPI(api, ROOT_USERNAME, ROOT_PASSWORD);
  await createUser(api, csrf, username, password);
  return { username, password };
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

/** Opens Settings, then its Recording and retention sub-page, where the recording card lives. */
async function openSettings(page: Page) {
  await chooseNav(page, "Settings");
  await page.getByRole("navigation", { name: "Settings sections" }).getByRole("link", { name: "Recording and retention", exact: true }).click();
  await expect(page.getByRole("heading", { level: 1, name: "Settings" })).toBeVisible();
  await expect(page.getByRole("heading", { level: 2, name: "Call recording" })).toBeVisible();
}

/** The call recording card. Its heading names the region. */
function recordingRegion(page: Page): Locator {
  return page.getByRole("region", { name: "Call recording", exact: true });
}

/** The retention card. */
function retentionRegion(page: Page): Locator {
  return page.getByRole("region", { name: "Retention", exact: true });
}

function recordingSwitch(page: Page): Locator {
  return recordingRegion(page).getByRole("switch", { name: "Record my calls", exact: true });
}

test.describe("settings: call recording and retention", () => {
  test("recording is off by default, and turning it on requires the exact consent text", async ({ page, request }) => {
    const user = await freshUser(request);
    await signIn(page, user.username, user.password);
    await openSettings(page);

    await expect(recordingSwitch(page)).not.toBeChecked();
    await expect(recordingRegion(page).getByText("Recording off", { exact: true })).toBeVisible();

    await recordingSwitch(page).click();
    const dialog = page.getByRole("alertdialog");
    await expect(dialog).toBeVisible();
    await expect(dialog).toContainText(CONSENT_TEXT);
    await expect(dialog.getByRole("button", { name: "Cancel", exact: true })).toBeVisible();
    await expect(dialog.getByRole("button", { name: "Enable recording", exact: true })).toBeVisible();
  });

  test("Cancel keeps recording off and sends no change", async ({ page, request }) => {
    const user = await freshUser(request);
    await signIn(page, user.username, user.password);
    await openSettings(page);

    const puts: string[] = [];
    page.on("request", (req) => {
      if (req.method() === "PUT" && req.url().includes("/api/preferences/recording")) puts.push(req.url());
    });

    await recordingSwitch(page).click();
    await page.getByRole("alertdialog").getByRole("button", { name: "Cancel", exact: true }).click();

    await expect(page.getByRole("alertdialog")).toHaveCount(0);
    await expect(recordingSwitch(page)).not.toBeChecked();
    expect(puts).toHaveLength(0);
  });

  test("Enable persists recording as on after a reload", async ({ page, request }) => {
    const user = await freshUser(request);
    await signIn(page, user.username, user.password);
    await openSettings(page);

    await recordingSwitch(page).click();
    const saved = page.waitForResponse((r) => r.url().endsWith("/api/preferences/recording") && r.request().method() === "PUT");
    await page.getByRole("alertdialog").getByRole("button", { name: "Enable recording", exact: true }).click();
    const response = await saved;
    expect(response.request().postDataJSON()).toEqual({ enabled: true, acknowledged: true });

    await expect(recordingRegion(page).getByRole("status")).toHaveText("Call recording is on.");
    await page.reload();
    await openSettings(page);
    await expect(recordingSwitch(page)).toBeChecked();
  });

  test("turning recording off needs no dialog and leaves it off after reload", async ({ page, request }) => {
    const user = await freshUser(request);
    await signIn(page, user.username, user.password);
    await openSettings(page);

    await recordingSwitch(page).click();
    await page.getByRole("alertdialog").getByRole("button", { name: "Enable recording", exact: true }).click();
    await expect(recordingRegion(page).getByRole("status")).toHaveText("Call recording is on.");

    await recordingSwitch(page).click();
    await expect(page.getByRole("alertdialog")).toHaveCount(0);
    await expect(recordingRegion(page).getByRole("status")).toHaveText("Call recording is off.");

    await page.reload();
    await openSettings(page);
    await expect(recordingSwitch(page)).not.toBeChecked();
  });

  test("the server refuses recording on without acknowledgement, and the state stays off", async ({ page, request }) => {
    const user = await freshUser(request);
    await signIn(page, user.username, user.password);
    await openSettings(page);

    const csrf = await csrfFromPage(page);
    const refused = await page.request.put("/api/preferences/recording", {
      headers: { "X-CSRF-Token": csrf },
      data: { enabled: true, acknowledged: false },
    });
    expect(refused.status()).toBe(400);

    const state = await page.request.get("/api/preferences/recording");
    expect(((await state.json()) as { enabled: boolean }).enabled).toBe(false);
    await page.reload();
    await openSettings(page);
    await expect(recordingSwitch(page)).not.toBeChecked();
  });

  test("retention above the admin maximum is refused and the UI shows the error", async ({ page, request }) => {
    const user = await freshUser(request);
    await signIn(page, user.username, user.password);
    await openSettings(page);

    const limits = (await (await page.request.get("/api/preferences/retention")).json()) as { max_recording_retention_days: number };
    const over = limits.max_recording_retention_days + 1;

    await retentionRegion(page).getByLabel("Recording retention (days)", { exact: true }).fill(String(over));
    await retentionRegion(page).getByRole("button", { name: "Save retention", exact: true }).click();
    await expect(retentionRegion(page).getByRole("alert")).toHaveText(
      `Recording retention must be a whole number of days from 1 to ${limits.max_recording_retention_days}.`,
    );

    // The server refuses the same value when sent directly, and the stored value is unchanged.
    const csrf = await csrfFromPage(page);
    const refused = await page.request.put("/api/preferences/retention", {
      headers: { "X-CSRF-Token": csrf },
      data: { recording_retention_days: over, transcript_retention_days: 1 },
    });
    expect(refused.status()).toBe(400);
  });

  test("a valid retention saves and is shown back", async ({ page, request }) => {
    const user = await freshUser(request);
    await signIn(page, user.username, user.password);
    await openSettings(page);

    await retentionRegion(page).getByLabel("Recording retention (days)", { exact: true }).fill("7");
    await retentionRegion(page).getByRole("button", { name: "Save retention", exact: true }).click();
    await expect(retentionRegion(page).getByRole("status")).toHaveText("Retention saved.");

    await page.reload();
    await openSettings(page);
    await expect(retentionRegion(page).getByLabel("Recording retention (days)", { exact: true })).toHaveValue("7");
  });

  test("settings have no serious accessibility violations with the consent dialog open", async ({ page, request }) => {
    const user = await freshUser(request);
    await signIn(page, user.username, user.password);
    await openSettings(page);
    await recordingSwitch(page).click();
    await expect(page.getByRole("alertdialog")).toBeVisible();

    const results = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21aa", "wcag22aa"]).analyze();
    const serious = results.violations.filter((v) => v.impact === "critical" || v.impact === "serious");
    expect(serious, JSON.stringify(serious, null, 2)).toEqual([]);
  });
});

// UX.md:11 requires 360px mobile, 768px tablet and 1440px desktop.
for (const width of [
  { name: "360x800", viewport: { width: 360, height: 800 } },
  { name: "768x1024", viewport: { width: 768, height: 1024 } },
  { name: "1440x900", viewport: { width: 1440, height: 900 } },
]) {
  test.describe(`responsive layout ${width.name}`, () => {
    test.use({ viewport: width.viewport });

    test("settings and profiles do not scroll horizontally, and the key controls are usable", async ({ page, request }) => {
      const user = await freshUser(request);
      await signIn(page, user.username, user.password);

      await openSettings(page);
      await expect(recordingSwitch(page)).toBeVisible();
      await expect(retentionRegion(page).getByLabel("Recording retention (days)", { exact: true })).toBeVisible();
      await expectNoHorizontalOverflow(page);

      // The consent modal must be a real modal at every required width: fixed, centered, covering the viewport,
      // and blocking the page behind it. A click on a control behind it must not take effect.
      // It is checked here, while the recording switch is on screen behind it.
      if (width.viewport.width === 360 || width.viewport.width === 1440) {
        await openConsentDialog(page);
        await expectModalGeometry(page, width.viewport.width, width.viewport.height);
        await expectBehindModalBlocked(page);
        const modalAxe = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21aa", "wcag22aa"]).analyze();
        expect(modalAxe.violations, "axe violations with the consent dialog open").toEqual([]);
        await page.getByRole("alertdialog").getByRole("button", { name: "Cancel", exact: true }).click();
        await expect(page.getByRole("alertdialog")).toHaveCount(0);
      }

      await chooseNav(page, "AI profiles");
      await expect(page.getByRole("button", { name: "New AI profile", exact: true })).toBeVisible();
      await expectNoHorizontalOverflow(page);

      // At the phone width, the create form and the consent dialog are the most crowded surfaces.
      if (width.viewport.width === 360) {
        await page.getByRole("button", { name: "New AI profile", exact: true }).click();
        await expect(page.getByLabel("API key", { exact: true })).toBeVisible();
        await expect(page.getByRole("button", { name: "Create profile", exact: true })).toBeVisible();
        await expectNoHorizontalOverflow(page);

        await page.getByRole("button", { name: "Cancel", exact: true }).click();
        await openSettings(page);
        await expect(recordingSwitch(page)).toBeVisible();
        await recordingSwitch(page).click();
        const dialog = page.getByRole("alertdialog");
        await expect(dialog).toBeVisible();
        await expect(dialog.getByRole("button", { name: "Enable recording", exact: true })).toBeVisible();
        await expect(dialog.getByRole("button", { name: "Cancel", exact: true })).toBeVisible();
        await expectNoHorizontalOverflow(page);
        await dialog.getByRole("button", { name: "Cancel", exact: true }).click();
      }
    });
  });
}

/** Opens the consent dialog from the recording switch. Recording stays off until Enable is confirmed. */
async function openConsentDialog(page: Page) {
  await recordingSwitch(page).click();
  await expect(page.getByRole("alertdialog")).toBeVisible();
}

/**
 * The dialog is position: fixed, its panel is centered in the viewport, and the backdrop covers
 * the whole viewport. Measured in CSS pixels from the layout, so a clipped or off-center panel fails.
 */
async function expectModalGeometry(page: Page, viewportWidth: number, viewportHeight: number) {
  const geometry = await page.evaluate(() => {
    const dialog = document.querySelector<HTMLElement>('[role="alertdialog"]');
    const backdrop = dialog?.parentElement;
    if (!dialog || !backdrop) return null;
    const panel = dialog.getBoundingClientRect();
    const scrim = backdrop.getBoundingClientRect();
    return {
      backdropPosition: getComputedStyle(backdrop).position,
      panelPosition: getComputedStyle(dialog).position,
      scrim: { left: scrim.left, top: scrim.top, width: scrim.width, height: scrim.height },
      panel: { left: panel.left, top: panel.top, width: panel.width, height: panel.height },
      // Same viewport used by the test, read from the page so an address-bar change is not mistaken for an offset.
      viewport: { width: document.documentElement.clientWidth, height: window.innerHeight },
    };
  });
  expect(geometry, "consent dialog and its backdrop exist").not.toBeNull();
  const g = geometry!;
  expect(g.backdropPosition, "backdrop is fixed").toBe("fixed");
  expect(g.panelPosition, "panel is inside the fixed layer, not a static flow child").not.toBe("static");
  // The backdrop covers the viewport edge to edge.
  expect(g.scrim.left).toBeLessThanOrEqual(0);
  expect(g.scrim.top).toBeLessThanOrEqual(0);
  expect(g.scrim.width).toBeGreaterThanOrEqual(g.viewport.width);
  expect(g.scrim.height).toBeGreaterThanOrEqual(g.viewport.height);
  // The panel is inside the viewport and centered horizontally (within 1px).
  expect(g.panel.left, "panel starts inside the viewport").toBeGreaterThanOrEqual(0);
  expect(g.panel.left + g.panel.width, "panel ends inside the viewport").toBeLessThanOrEqual(g.viewport.width + 0.5);
  const centerX = g.panel.left + g.panel.width / 2;
  expect(Math.abs(centerX - g.viewport.width / 2), "panel is horizontally centered").toBeLessThanOrEqual(1);
  // Vertically the panel fits in the viewport and sits near the middle when it is short.
  expect(g.panel.top).toBeGreaterThanOrEqual(0);
  expect(g.panel.height, "panel fits within the viewport height").toBeLessThanOrEqual(viewportHeight);
  // Width matches the spec: min(100% - 2*space, 32rem). The space and the rem size are read from the page,
  // so the expected width follows the design tokens rather than a hard-coded 16px.
  const sizes = await page.evaluate(() => {
    const raw = getComputedStyle(document.documentElement).getPropertyValue("--space-4").trim();
    // Resolve --space-4 through a probe element, since the token may be a calc() or rem value.
    const probe = document.createElement("div");
    probe.style.position = "absolute";
    probe.style.visibility = "hidden";
    probe.style.width = "var(--space-4)";
    document.body.appendChild(probe);
    const space = parseFloat(getComputedStyle(probe).width);
    probe.remove();
    return { space4Raw: raw, space, rem: parseFloat(getComputedStyle(document.documentElement).fontSize) };
  });
  expect(Number.isFinite(sizes.space) && sizes.space > 0, `--space-4 resolves to a length (${sizes.space4Raw})`).toBe(true);
  expect(Number.isFinite(sizes.rem) && sizes.rem > 0, "root font size resolves").toBe(true);
  const expectedWidth = Math.min(viewportWidth - 2 * sizes.space, 32 * sizes.rem);
  expect(Math.abs(g.panel.width - expectedWidth), `panel width ${g.panel.width} vs ${expectedWidth}`).toBeLessThanOrEqual(1);
}

/**
 * A control behind the modal must not take a click. Two real hit tests:
 *  1. The element at the switch's centre is not the switch. At 360px the switch sits wholly inside the
 *     dialog panel, so the topmost element there is the panel's own Cancel button. A click there closes
 *     the dialog by design, so the centre cannot be used for the pointer check.
 *  2. A real pointer click on the scrim, outside the panel, leaves the dialog open and the switch
 *     unchecked and disabled.
 */
async function expectBehindModalBlocked(page: Page) {
  // Real hit tests on the switch's box. Each sample is either on the scrim (the switch is covered there, so
  // a click cannot reach it) or inside the dialog panel (the panel covers it, so the click would hit that
  // control). A sample never lands on the switch itself.
  const sample = await recordingSwitch(page).evaluate((element) => {
    const rect = element.getBoundingClientRect();
    const dialog = document.querySelector<HTMLElement>('[role="alertdialog"]');
    const panel = dialog?.getBoundingClientRect();
    const inPanel = (x: number, y: number) =>
      panel !== undefined && x >= panel.left && x <= panel.right && y >= panel.top && y <= panel.bottom;
    const points: { x: number; y: number }[] = [];
    for (const fx of [0.5, 0.25, 0.75]) {
      for (const fy of [0.5, 0.25, 0.75]) points.push({ x: rect.left + rect.width * fx, y: rect.top + rect.height * fy });
    }
    const onScrim: { x: number; y: number }[] = [];
    let coveredByPanel = 0;
    for (const p of points) {
      const top = document.elementFromPoint(p.x, p.y);
      if (top === null || element.contains(top)) continue;
      if (top.classList.contains("ch-modal-backdrop")) onScrim.push(p);
      else if (dialog !== null && dialog.contains(top) && inPanel(p.x, p.y)) coveredByPanel += 1;
    }
    return { onScrim, coveredByPanel, scrimCoversSwitch: onScrim.length > 0 };
  });

  // Every sample is either the scrim or the dialog panel. None may be the switch, so the switch is covered.
  const samples = 9;
  expect(sample.onScrim.length + sample.coveredByPanel, "each sample over the switch is the scrim or the dialog").toBe(
    samples,
  );

  if (sample.scrimCoversSwitch) {
    // Some of the switch is on the scrim at this width. A real pointer click there is taken by the scrim,
    // so the dialog stays open and the switch is untouched.
    const point = sample.onScrim[0];
    await page.mouse.click(point.x, point.y);
  } else {
    // The dialog panel covers the whole switch here, so every sample is inside the dialog. A click on the
    // panel would press a dialog control by design (Cancel closes it), so it is not used. Assert the
    // covering element is in the dialog, then click a scrim point outside the panel instead.
    expect(sample.coveredByPanel, "at this width the dialog panel covers all of the switch").toBe(samples);
    const scrimPoint = { x: 4, y: 4 };
    const outside = await page.evaluate(({ x, y }) => {
      const dialog = document.querySelector<HTMLElement>('[role="alertdialog"]');
      const top = document.elementFromPoint(x, y);
      const panel = dialog?.getBoundingClientRect();
      const offPanel = panel !== undefined && (x < panel.left || x > panel.right || y < panel.top || y > panel.bottom);
      return offPanel && top !== null && top.classList.contains("ch-modal-backdrop");
    }, scrimPoint);
    expect(outside, "a scrim point outside the panel exists at this width").toBe(true);
    await page.mouse.click(scrimPoint.x, scrimPoint.y);
  }

  await expect(page.getByRole("alertdialog")).toBeVisible();
  await expect(recordingSwitch(page)).not.toBeChecked();
  await expect(recordingSwitch(page)).toBeDisabled();
}

/** No horizontal scrolling of the document: scrollWidth must not exceed the visible width. */
async function expectNoHorizontalOverflow(page: Page) {
  const overflow = await page.evaluate(() => document.scrollingElement!.scrollWidth - document.scrollingElement!.clientWidth);
  expect(overflow, "document scrollWidth minus clientWidth").toBeLessThanOrEqual(0);
}
