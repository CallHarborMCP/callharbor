import { execFileSync } from "node:child_process";
import { randomBytes } from "node:crypto";
import { mkdirSync, readFileSync } from "node:fs";
import { join, resolve } from "node:path";
import AxeBuilder from "@axe-core/playwright";
import { expect, test, type APIRequestContext, type Locator, type Page } from "@playwright/test";

// This spec runs against the call-detail server that playwright.config.ts starts
// on its own port, with its own data directory and master key. It never shares
// data with the default server, so the calls specs' statistics are untouched.
const ORIGIN = "http://127.0.0.1:4174";
const ROOT_USERNAME = "root";
// package.json is "type": "module", so __dirname is not defined. Playwright runs
// from web/, the same assumption playwright.config.ts makes for serve-e2e.sh.
const REPO_ROOT = resolve(process.cwd(), "..");
const SEED_TIMEOUT_MS = 180_000;
// Screenshots are committed review evidence in the design folder, as the
// existing screenshots.spec.ts writes them. Resolved from the repository root.
const DOCS_SCREENSHOTS_DIR = resolve(REPO_ROOT, "docs/design/screenshots");
// The administrator of the call-detail data directory. The directory is fresh
// for each run, so a fixed password is safe, as in calls.spec.ts.
const ROOT_PASSWORD = "correct horse battery root";

test.use({ baseURL: ORIGIN });

interface DetailManifest {
  readonly recorded: string;
  readonly partial_recording: string;
  readonly no_recording: string;
  readonly failed: string;
  readonly brief_end_marker: string;
  readonly transcript_turns: number;
  readonly recording_duration_ms: number;
  readonly recording_byte_count: number;
}

interface ManifestOwner {
  readonly username: string;
  readonly detail?: DetailManifest;
}

interface Manifest {
  readonly owners: readonly ManifestOwner[];
}

interface Fixture {
  readonly detail: DetailManifest;
  readonly aName: string;
  readonly bName: string;
  /** The password both fixture users share. */
  readonly password: string;
}

// Explicit options rather than a device descriptor, as in calls.spec.ts.
const viewports = {
  desktop: { viewport: { width: 1440, height: 900 }, isMobile: false, hasTouch: false },
  phone: { viewport: { width: 412, height: 915 }, isMobile: true, hasTouch: true, deviceScaleFactor: 2.625 },
} as const;

/** Paths of the call API that must answer identically for a foreign and a missing call. */
const CALL_API_SUFFIXES = ["", "/brief", "/events", "/transcript", "/recording", "/recording/audio"] as const;

let fixture: Fixture | undefined;

function fx(): Fixture {
  if (!fixture) throw new Error("fixture was not prepared in beforeAll");
  return fixture;
}

async function ensureAdministrator(api: APIRequestContext, password: string) {
  const status = await api.get("/api/setup");
  expect(status.ok()).toBeTruthy();
  const body = (await status.json()) as { setup_required: boolean };
  if (body.setup_required) {
    const created = await api.post("/api/setup", { data: { username: ROOT_USERNAME, password } });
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

/**
 * Seeds the detail scenario into the call-detail data directory. The master key
 * comes from the 0600 key file the config created; the seeder fails without it.
 */
function runSeeder(dataDir: string, keyFile: string, token: string, owners: readonly string[]): Manifest {
  const args = ["run", "./scripts/e2eseed", "--data-dir", dataDir, "--token", token, "--scenario", "detail"];
  for (const owner of owners) args.push("--owner", owner);
  const stdout = execFileSync("go", args, {
    cwd: REPO_ROOT,
    encoding: "utf8",
    timeout: SEED_TIMEOUT_MS,
    env: { ...process.env, CALLHARBOR_MASTER_KEY_FILE: keyFile },
  });
  return JSON.parse(stdout) as Manifest;
}

/**
 * Creates the administrator and two users unique to this run, then seeds the
 * detail calls for the first user. Passwords are generated for every run.
 */
async function prepareFixture(playwright: { request: { newContext(options: { baseURL: string }): Promise<APIRequestContext> } }): Promise<Fixture> {
  const dataDir = process.env.CALLHARBOR_E2E_DETAIL_DATA_DIR;
  const keyDir = process.env.CALLHARBOR_E2E_KEY_DIR;
  if (!dataDir || !keyDir) throw new Error("detail server paths are not set; playwright.config.ts sets them");
  const keyFile = join(keyDir, "master.key");

  // Letters and digits only: the seeder needs an alphanumeric token.
  const token = `dt${randomBytes(5).toString("hex")}`;
  const aName = `detail-a-${token}`;
  const bName = `detail-b-${token}`;
  const password = `detail-pass-${token}-long`;

  // The administrator is created once per data directory, so its password is
  // fixed. A worker restart runs this again, and must sign in as the same root.
  const api = await playwright.request.newContext({ baseURL: ORIGIN });
  await ensureAdministrator(api, ROOT_PASSWORD);
  const csrf = await signInAPI(api, ROOT_USERNAME, ROOT_PASSWORD);
  await createUser(api, csrf, aName, password);
  await createUser(api, csrf, bName, password);
  await api.dispose();

  const manifest = runSeeder(dataDir, keyFile, token, [aName, bName]);
  const owner = manifest.owners.find((o) => o.username === aName);
  if (!owner?.detail) throw new Error("the seeder wrote no detail manifest for the first owner");
  return { detail: owner.detail, aName, bName, password };
}

/** Signs a browser context in through the real sign-in form. */
async function signIn(page: Page, username: string, password: string, role: "user" | "administrator" = "user") {
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "Sign in to CallHarbor" })).toBeVisible();
  await page.getByLabel("Username").fill(username);
  await page.getByLabel("Password").fill(password);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByText(`Signed in as ${username} (${role})`)).toBeVisible();
}

/**
 * Opens the history list and clicks through to one call. The list link is the
 * card link on phone and the table row link on desktop, as in calls.spec.ts.
 */
async function openCallFromList(page: Page, phone: boolean, callId: string) {
  await page.goto("/calls");
  await expect(page.getByRole("heading", { level: 1, name: "Calls" })).toBeVisible();
  await expect(page.getByText("Loading calls…", { exact: true })).toHaveCount(0);
  const selector = phone ? ".ch-card-link" : ".ch-row-link";
  await page.locator(`${selector}[href="/calls/${callId}"]`).click();
  await expect(page).toHaveURL(new RegExp(`/calls/${callId}$`));
}

/**
 * Waits until no detail section is still loading. Each section shows its own
 * loading text with role status; they must all be gone before a capture or an
 * assertion relies on the page.
 */
async function waitForDetailSettled(page: Page) {
  const loading = page.getByRole("status").filter({ hasText: /^Loading / });
  await expect(loading).toHaveCount(0);
  await expect(page.getByText("Loading…", { exact: true })).toHaveCount(0);
}

function region(page: Page, name: string): Locator {
  return page.getByRole("region", { name, exact: true });
}

function audioElement(page: Page): Locator {
  return page.getByLabel("Call recording", { exact: true });
}

/** Resolves once the audio element has metadata, or at once if it already has it. */
async function waitForMetadata(audio: Locator) {
  await audio.evaluate(
    (el: HTMLAudioElement) =>
      new Promise<void>((resolve, reject) => {
        if (el.readyState >= 1) {
          resolve();
          return;
        }
        el.addEventListener("loadedmetadata", () => resolve(), { once: true });
        el.addEventListener("error", () => reject(new Error("audio element failed to load")), { once: true });
      }),
  );
}

/** Finds the "data" chunk of a RIFF/WAVE file. */
function wavDataChunk(bytes: Buffer): { start: number; size: number } {
  expect(bytes.toString("ascii", 0, 4)).toBe("RIFF");
  expect(bytes.toString("ascii", 8, 12)).toBe("WAVE");
  let offset = 12;
  while (offset + 8 <= bytes.length) {
    const id = bytes.toString("ascii", offset, offset + 4);
    const size = bytes.readUInt32LE(offset + 4);
    if (id === "data") return { start: offset + 8, size };
    offset += 8 + size + (size % 2);
  }
  throw new Error("WAV file has no data chunk");
}

/** A well-formed call id that names no call: the real id with its last character changed. */
function absentCallID(callId: string): string {
  const last = callId.slice(-1);
  return callId.slice(0, -1) + (last === "x" ? "y" : "x");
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

function viewportSuite(label: keyof typeof viewports) {
  const phone = label === "phone";

  test.describe(label, () => {
    test.use(viewports[label]);

    test("recorded call shows the brief, outcome, transcript, audio and download", async ({ page }) => {
      const { detail, aName, password } = fx();
      await signIn(page, aName, password);
      await openCallFromList(page, phone, detail.recorded);

      await expect(region(page, "Brief")).toContainText(detail.brief_end_marker);
      await expect(region(page, "Call facts")).toContainText("cs-CZ");
      await expect(region(page, "Timeline").locator("li").first()).toBeVisible();

      const outcome = region(page, "Task outcome");
      await expect(outcome).toContainText("Partial success");
      await expect(outcome).toContainText("Some success criteria were met, but not all of them.");
      await expect(outcome.getByRole("link", { name: "Transcript turn 1", exact: true })).toHaveAttribute("href", "#turn-1");
      await expect(outcome.getByRole("link", { name: "Transcript turn 3", exact: true })).toHaveAttribute("href", "#turn-3");

      const transcript = region(page, "Transcript");
      await expect(transcript.locator("li[id^='turn-']")).toHaveCount(detail.transcript_turns);
      await expect(transcript.locator("#turn-2")).toContainText("Recipient");
      await expect(transcript.locator("#turn-2")).toContainText("Approximate (speech recognition)");
      await expect(transcript.locator("#turn-3")).toContainText("Assistant");
      await expect(transcript.locator("#turn-3")).toContainText("Includes text that was not played");
      await expect(transcript.locator("#turn-3")).toContainText("Played time estimated: 0:05");
      await expect(transcript.locator("#turn-4").locator(".ch-badge--partial")).toHaveText("Partial");

      const audio = audioElement(page);
      await waitForMetadata(audio);
      const media = await audio.evaluate((el: HTMLAudioElement) => ({ readyState: el.readyState, duration: el.duration }));
      expect(media.readyState).toBeGreaterThanOrEqual(1);
      expect(Math.abs(media.duration - detail.recording_duration_ms / 1000)).toBeLessThanOrEqual(0.1);

      // Pause, then seek while paused: no playback runs between the seek and the check,
      // so currentTime can be compared to the turn start exactly rather than within a window.
      await audio.evaluate((el: HTMLAudioElement) => el.play().catch(() => undefined));
      await expect.poll(() => audio.evaluate((el: HTMLAudioElement) => el.currentTime)).toBeGreaterThan(0);
      await audio.evaluate((el: HTMLAudioElement) => el.pause());
      await expect.poll(() => audio.evaluate((el: HTMLAudioElement) => el.paused)).toBe(true);

      await expect(transcript.getByRole("button", { name: /^Play recording from / })).toHaveCount(detail.transcript_turns);
      // Listen for the seek before clicking. The handler pauses and reads currentTime
      // inside the seeked event, so no playback runs between the seek and the read.
      // The seek button calls play() right after it sets currentTime; the pause in the
      // handler stops that playback before it advances.
      await audio.evaluate((el: HTMLAudioElement) => {
        (window as unknown as { seekedAt: Promise<{ time: number; paused: boolean }> }).seekedAt = new Promise((resolve) => {
          el.addEventListener(
            "seeked",
            () => {
              el.pause();
              resolve({ time: el.currentTime, paused: el.paused });
            },
            { once: true },
          );
        });
      });
      await transcript.getByRole("button", { name: "Play recording from 0:04, assistant turn 3", exact: true }).click();
      const seeked = await audio.evaluate(
        () => (window as unknown as { seekedAt: Promise<{ time: number; paused: boolean }> }).seekedAt,
      );
      expect(seeked.paused).toBe(true);
      // Turn 3 starts at 4.2 s. The recording is PCM WAV, so the seek lands on a sample,
      // and the 50 ms tolerance is for the browser's float time rounding and the
      // seeked event's delivery. Playback is stopped inside the handler, so the read
      // cannot include more than that delivery delay.
      expect(Math.abs(seeked.time - 4.2)).toBeLessThanOrEqual(0.05);

      // Range requests through the same session cookies as the page.
      const src = await audio.getAttribute("src");
      expect(src).not.toBeNull();
      const ranged = await page.request.get(src ?? "", { headers: { Range: "bytes=0-99" } });
      expect(ranged.status()).toBe(206);
      expect(ranged.headers()["content-range"]).toMatch(/^bytes 0-99\/\d+$/);

      // The download is a WAV whose data chunk is exactly the recorded PCM byte count.
      const downloaded = page.waitForEvent("download");
      await page.getByRole("link", { name: "Download recording", exact: true }).click();
      const bytes = readFileSync(await (await downloaded).path());
      const data = wavDataChunk(bytes);
      expect(data.size).toBe(detail.recording_byte_count);
      expect(bytes.length - data.start).toBe(detail.recording_byte_count);
    });

    test("partial recording shows the partial warning and an unknown outcome", async ({ page }) => {
      const { detail, aName, password } = fx();
      await signIn(page, aName, password);
      await openCallFromList(page, phone, detail.partial_recording);

      const recording = region(page, "Recording");
      await expect(recording).toContainText("Partial recording.");
      await expect(recording.getByText("agent_playout_estimated", { exact: true })).toBeVisible();
      await expect(recording.getByText("write_failed", { exact: true })).toBeVisible();
      await waitForMetadata(audioElement(page));

      const outcome = region(page, "Task outcome");
      await expect(outcome).toContainText("Unknown");
      await expect(outcome).toContainText("There was not enough evidence to decide the outcome.");
      // The reason is shown as its label and as its raw code.
      await expect(outcome.getByText("No transcript was available", { exact: true })).toBeVisible();
      await expect(outcome.locator("code", { hasText: "transcript_unavailable" })).toBeVisible();
    });

    test("call without a recording says so, has a failed outcome and no audio", async ({ page }) => {
      const { detail, aName, password } = fx();
      await signIn(page, aName, password);
      await openCallFromList(page, phone, detail.no_recording);

      await expect(region(page, "Recording")).toContainText("Recording was off for this call.");
      await expect(audioElement(page)).toHaveCount(0);

      const outcome = region(page, "Task outcome");
      await expect(outcome).toContainText("Failed");
      await expect(outcome).toContainText("The call did not meet its success criteria.");

      const audio = await page.request.get(`/api/v1/calls/${detail.no_recording}/recording/audio`);
      expect(audio.status()).toBe(404);
    });

    test("failed call shows the technical reason and the error in the timeline", async ({ page }) => {
      const { detail, aName, password } = fx();
      await signIn(page, aName, password);
      await openCallFromList(page, phone, detail.failed);

      // The call's technical reason sits in Call facts, as label and code.
      const facts = region(page, "Call facts");
      await expect(facts).toContainText("Technical reason: Line busy (busy)");

      // The failed outcome lists the busy reason, shown as its label and its code.
      const outcome = region(page, "Task outcome");
      await expect(outcome).toContainText("Failed");
      await expect(outcome.getByText("Line busy", { exact: true })).toBeVisible();
      await expect(outcome.locator("code", { hasText: /^busy$/ })).toBeVisible();

      // The provider.error event is a Problem row. Its code is the busy code, and
      // its reason is shown with the same label.
      const timeline = region(page, "Timeline");
      const problem = timeline.locator("li.ch-timeline-item--problem").filter({ hasText: "provider.error" });
      await expect(problem).toHaveCount(1);
      await expect(problem).toContainText("Problem:");
      await expect(problem.locator("code", { hasText: /^busy$/ })).toHaveCount(1);
      await expect(problem).toContainText("Line busy");
    });

    test("another user gets Call not found, and identical API errors for foreign and missing calls", async ({ page }) => {
      const { detail, bName, password } = fx();
      await signIn(page, bName, password);
      await page.goto(`/calls/${detail.recorded}`);
      await expect(page.getByText("Call not found.", { exact: true })).toBeVisible();

      const missing = absentCallID(detail.recorded);
      for (const suffix of CALL_API_SUFFIXES) {
        const foreign = await page.request.get(`/api/v1/calls/${detail.recorded}${suffix}`);
        const absent = await page.request.get(`/api/v1/calls/${missing}${suffix}`);
        expect(foreign.status(), `foreign ${suffix}`).toBe(404);
        expect(absent.status(), `missing ${suffix}`).toBe(404);
        const foreignBody = await foreign.text();
        expect(foreignBody, `body ${suffix}`).toContain('"not_found"');
        expect(foreignBody, `identical body ${suffix}`).toBe(await absent.text());
      }
    });

    test("the administrator cannot open another user's call either", async ({ page }) => {
      const { detail } = fx();
      // The administrator is the root account. An administrator gets no owner access to
      // another user's call, so the page and the API match a missing call exactly.
      await signIn(page, ROOT_USERNAME, ROOT_PASSWORD, "administrator");
      await page.goto(`/calls/${detail.recorded}`);
      await expect(page.getByText("Call not found.", { exact: true })).toBeVisible();

      const missing = absentCallID(detail.recorded);
      for (const suffix of CALL_API_SUFFIXES) {
        const foreign = await page.request.get(`/api/v1/calls/${detail.recorded}${suffix}`);
        const absent = await page.request.get(`/api/v1/calls/${missing}${suffix}`);
        expect(foreign.status(), `admin foreign ${suffix}`).toBe(404);
        expect(await foreign.text(), `admin body ${suffix}`).toBe(await absent.text());
      }
    });

    test("anonymous requests to the call API get 401", async ({ request }) => {
      const { detail } = fx();
      for (const suffix of CALL_API_SUFFIXES) {
        const response = await request.get(`/api/v1/calls/${detail.recorded}${suffix}`);
        expect(response.status(), `anonymous ${suffix}`).toBe(401);
      }
    });

    test("recorded call has no serious accessibility violations and no horizontal scroll", async ({ page }) => {
      const { detail, aName, password } = fx();
      await signIn(page, aName, password);
      await openCallFromList(page, phone, detail.recorded);
      await waitForMetadata(audioElement(page));
      await expect(region(page, "Transcript").locator("li[id^='turn-']")).toHaveCount(detail.transcript_turns);

      await expectNoHorizontalScroll(page);
      await expectNoSeriousA11y(page);
    });

  });
}

// Review evidence, not regression baselines. Gated behind CALLHARBOR_CAPTURE_DETAIL_SCREENSHOTS
// so a normal run never writes into the repository. Each image is a production-build
// full-page capture of synthetic seeded data, written to docs/design/screenshots/
// next to the existing design screenshots.
const captureEnabled = Boolean(process.env.CALLHARBOR_CAPTURE_DETAIL_SCREENSHOTS);

interface Capture {
  readonly file: string;
  readonly viewport: keyof typeof viewports;
  readonly theme: "light" | "dark";
  readonly call: "recorded" | "partial_recording" | "no_recording";
}

const captures: readonly Capture[] = [
  { file: "call-detail-recorded-desktop-light.png", viewport: "desktop", theme: "light", call: "recorded" },
  { file: "call-detail-recorded-desktop-dark.png", viewport: "desktop", theme: "dark", call: "recorded" },
  { file: "call-detail-recorded-phone-light.png", viewport: "phone", theme: "light", call: "recorded" },
  { file: "call-detail-recorded-phone-dark.png", viewport: "phone", theme: "dark", call: "recorded" },
  { file: "call-detail-partial-desktop-light.png", viewport: "desktop", theme: "light", call: "partial_recording" },
  { file: "call-detail-no-recording-phone-dark.png", viewport: "phone", theme: "dark", call: "no_recording" },
];

// One describe per viewport, because test.use must sit at describe level.
for (const viewport of ["desktop", "phone"] as const) {
  test.describe(`call detail screenshots, ${viewport}`, () => {
    test.skip(!captureEnabled, "set CALLHARBOR_CAPTURE_DETAIL_SCREENSHOTS to capture");
    test.use(viewports[viewport]);

    for (const capture of captures.filter((c) => c.viewport === viewport)) {
      test(`captures ${capture.file}`, async ({ page }) => {
        const { detail, aName, password } = fx();
        mkdirSync(DOCS_SCREENSHOTS_DIR, { recursive: true });
        await signIn(page, aName, password);
        await setTheme(page, capture.theme);
        await openCallFromList(page, viewport === "phone", detail[capture.call]);
        await waitForDetailSettled(page);
        // Audio is awaited only where the call has one. The no-recording call has no player.
        if (capture.call !== "no_recording") await waitForMetadata(audioElement(page));
        // The phone navigation is fixed to the bottom of the viewport. In a full-page
        // capture it would be drawn over the middle of the page, so it is hidden for
        // this capture only. The app itself is unchanged.
        // The app's CSP forbids inline style tags, so the element's own style is set instead.
        await page.evaluate(() => {
          document.querySelectorAll<HTMLElement>(".ch-sidebar").forEach((el) => {
            el.style.setProperty("display", "none", "important");
          });
        });
        // Phone captures are taken at 1x. At the 2.6x device scale used for interaction,
        // a full-page phone capture is about 1.6 MB each; at 1x it stays small and
        // still shows every section at a legible size.
        await page.screenshot({ path: join(DOCS_SCREENSHOTS_DIR, capture.file), fullPage: true, type: "png", scale: "css" });
      });
    }
  });
}

test.beforeAll(async ({ playwright }) => {
  test.setTimeout(SEED_TIMEOUT_MS);
  fixture = await prepareFixture(playwright);
});

viewportSuite("phone");
viewportSuite("desktop");
