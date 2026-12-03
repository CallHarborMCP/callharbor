import { execFileSync } from "node:child_process";
import { writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { expect, test, type APIRequestContext } from "@playwright/test";
import { EMPTY_USER, ROOT_USERNAME, SEED_NOW, VISUAL_ORIGIN, VISUAL_USER, manifestPath, visualPassword, type VisualManifest } from "./visual-fixture";

// Seeds the visual server once, before the visual specs run. The administrator is
// created earlier, by visual-wizard.spec.ts, through the real setup form. This spec
// creates the visual user through the admin API, and seeds the showcase history at
// a fixed clock. Nothing here is a screenshot.

const REPO_ROOT = resolve(process.cwd(), "..");
const SEED_TIMEOUT_MS = 180_000;

/**
 * Ensures an administrator exists. In full verification the wizard project has already
 * created it through the form, so this only checks. In quick verification, which has no
 * wizard project, the administrator is created here through the same setup endpoint.
 */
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

async function createUser(api: APIRequestContext, csrf: string, username: string, password: string) {
  const response = await api.post("/api/users", {
    headers: { "X-CSRF-Token": csrf },
    data: { username, password, role: "user" },
  });
  expect(response.status(), `create user ${username}`).toBe(201);
}

/**
 * Seeds the showcase for the visual user. The master key comes from the 0600 key
 * file the config created, through the environment, never a command line argument.
 */
function runShowcaseSeeder(dataDir: string, keyFile: string, token: string): VisualManifest {
  const args = [
    "run", "./scripts/e2eseed",
    "--data-dir", dataDir,
    "--token", token,
    "--scenario", "showcase",
    "--owner", VISUAL_USER,
    "--now", SEED_NOW,
  ];
  const stdout = execFileSync("go", args, {
    cwd: REPO_ROOT,
    encoding: "utf8",
    timeout: SEED_TIMEOUT_MS,
    env: { ...process.env, CALLHARBOR_MASTER_KEY_FILE: keyFile },
  });
  return JSON.parse(stdout) as VisualManifest;
}

test.setTimeout(SEED_TIMEOUT_MS);

test("seeds the visual server with the showcase history", async ({ playwright }) => {
  const dataDir = process.env.CALLHARBOR_E2E_VISUAL_DATA_DIR;
  const keyDir = process.env.CALLHARBOR_E2E_KEY_DIR;
  if (!dataDir || !keyDir) throw new Error("visual server paths are not set; playwright.config.ts sets them");
  const keyFile = join(keyDir, "master.key");

  // Letters and digits only, as the seeder requires. Fresh per run.
  const token = `vs${Date.now().toString(36)}`;

  const api = await playwright.request.newContext({ baseURL: VISUAL_ORIGIN });
  await ensureAdministrator(api, visualPassword("root"));
  const csrf = await signInAPI(api, ROOT_USERNAME, visualPassword("root"));
  await createUser(api, csrf, VISUAL_USER, visualPassword("user"));
  // Created once here, never in a spec. A spec's beforeAll would run again on every --repeat-each
  // or retry against the same server and collide on the fixed name.
  await createUser(api, csrf, EMPTY_USER, visualPassword(EMPTY_USER));
  await api.dispose();

  const manifest = runShowcaseSeeder(dataDir, keyFile, token);
  const owner = manifest.owners.find((o) => o.username === VISUAL_USER);
  expect(owner?.showcase?.recorded, "showcase recorded call id").toBeTruthy();
  writeFileSync(manifestPath(), JSON.stringify(manifest), { mode: 0o600 });
});
