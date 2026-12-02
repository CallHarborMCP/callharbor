import { existsSync, lstatSync, mkdtempSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { execFileSync } from "node:child_process";
import { randomBytes } from "node:crypto";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { defineConfig, devices } from "@playwright/test";

// A key directory older than this, holding only master.key, is left by a run that
// was killed before its cleanup could run. Younger ones may belong to a live run.
const STALE_KEY_DIR_MS = 60 * 60 * 1000;
const KEY_DIR_PREFIX = "callharbor-e2e-key-";

/** Removes key directories a killed run left in the temp dir. Only directories holding exactly master.key are touched. */
function removeStaleKeyDirs(now: number): void {
  const root = tmpdir();
  for (const name of readdirSync(root)) {
    if (!name.startsWith(KEY_DIR_PREFIX)) continue;
    const dir = join(root, name);
    try {
      const stat = lstatSync(dir);
      if (!stat.isDirectory() || now - stat.mtimeMs < STALE_KEY_DIR_MS) continue;
      const entries = readdirSync(dir);
      if (entries.length !== 1 || entries[0] !== "master.key") continue;
      rmSync(dir, { recursive: true, force: true });
    } catch {
      // Another run may be removing the same directory. Leaving it is safe.
    }
  }
}

// Both web servers run serve-e2e.sh, and each would build web/static when it is
// missing. Two builds at once delete and copy the same directory, so the assets
// are built here, once, before any server starts. Playwright runs this config
// from web/, as the webServer commands assume.
if (!existsSync("static/index.html")) {
  execFileSync("bash", ["../scripts/build-web.sh"], { stdio: "inherit" });
}

const port = 4173;
// The main server must stay worker-less in its env, with no master key, and with
// no AI allowlist. Its calls spec seeds pending outcomes. A server with a public
// URL and a master key starts the call worker, whose outcome pass would judge
// those old pending calls as failed. Keep it on the defaults.
// The call-detail server runs beside the default one. It has its own data
// directory and master key, and no public URL, so its call worker never starts
// and the calls specs' pending outcomes are never touched.
const detailPort = 4174;
// The profile and settings server needs a master key (AI profile secrets) and the
// voice simulator allowlist. It has no public URL, so it starts no worker either.
// The specs bootstrap their own administrator and users through the first-run UI.
const profilePort = 4177;
// The voice provider simulator (internal/voicesim) stands in for Realtime and
// GPT-Live endpoints. It listens on loopback only. The profile server may dial it
// because the AI private-network allowlist names exactly this address.
const voiceSimPort = 4176;
const voiceSimAllowlist = "127.0.0.1/32";
// The OIDC simulator is test tooling (internal/oidcsim). It is not a production
// identity provider. Only the main server is configured to use it.
const oidcSimPort = 4175;
const oidcProviderID = "sim";

// Like the key directory, the OIDC client secret and provider file are created
// once by the main process and inherited through the environment. The secret
// is random per run. Only a directory created here is marked for removal, so
// globalTeardown never deletes a directory the caller supplied.
if (process.env.CALLHARBOR_E2E_OIDC_DIR) {
  // A caller's directory is never owned here, even if an earlier run left the mark set.
  delete process.env.CALLHARBOR_E2E_OIDC_OWNED_DIR;
} else {
  const oidcDir = mkdtempSync(join(tmpdir(), "callharbor-e2e-oidc-"));
  process.env.CALLHARBOR_E2E_OIDC_OWNED_DIR = oidcDir;
  const secret = randomBytes(32).toString("base64url");
  const secretFile = join(oidcDir, "client-secret");
  writeFileSync(secretFile, `${secret}\n`, { mode: 0o600 });
  const providerFile = join(oidcDir, "oidc.json");
  writeFileSync(
    providerFile,
    `${JSON.stringify({
      providers: [
        {
          id: oidcProviderID,
          display_name: "Sim",
          issuer: `http://127.0.0.1:${oidcSimPort}`,
          client_id: "callharbor",
          client_secret_file: secretFile,
          allow_signup: false,
        },
      ],
    })}\n`,
    { mode: 0o600 },
  );
  process.env.CALLHARBOR_E2E_OIDC_DIR = oidcDir;
  process.env.CALLHARBOR_E2E_OIDC_SECRET = secret;
}
const oidcProviderFile = join(process.env.CALLHARBOR_E2E_OIDC_DIR ?? "", "oidc.json");

// This config is evaluated again in every worker. The detail directories and key
// are created once, by the main process, and inherited through the environment.
// The key directory lives outside the data directory; globalTeardown removes both.
if (!process.env.CALLHARBOR_E2E_KEY_DIR) {
  removeStaleKeyDirs(Date.now());
  const keyDir = mkdtempSync(join(tmpdir(), KEY_DIR_PREFIX));
  writeFileSync(join(keyDir, "master.key"), `${randomBytes(32).toString("base64")}\n`, { mode: 0o600 });
  process.env.CALLHARBOR_E2E_KEY_DIR = keyDir;
  process.env.CALLHARBOR_E2E_DETAIL_DATA_DIR = mkdtempSync(join(tmpdir(), "callharbor-e2e-detail-"));
  process.env.CALLHARBOR_E2E_DETAIL_OWNED_DATA_DIR = process.env.CALLHARBOR_E2E_DETAIL_DATA_DIR;
  process.env.CALLHARBOR_E2E_PROFILE_DATA_DIR = mkdtempSync(join(tmpdir(), "callharbor-e2e-profile-"));
  process.env.CALLHARBOR_E2E_PROFILE_OWNED_DATA_DIR = process.env.CALLHARBOR_E2E_PROFILE_DATA_DIR;
}
const detailDataDir = process.env.CALLHARBOR_E2E_DETAIL_DATA_DIR ?? "";
const detailKeyFile = join(process.env.CALLHARBOR_E2E_KEY_DIR ?? "", "master.key");
// One per-run master key is shared by the detail and profile servers. The key
// lives in the key directory, which globalTeardown removes.
const profileDataDir = process.env.CALLHARBOR_E2E_PROFILE_DATA_DIR ?? "";
const profileKeyFile = detailKeyFile;

// The voice simulator key is random per run, like the OIDC secret. It is
// inherited through the environment and never placed on a command line.
if (!process.env.CALLHARBOR_E2E_VOICESIM_KEY) {
  process.env.CALLHARBOR_E2E_VOICESIM_KEY = randomBytes(32).toString("base64url");
}

// One data directory for the whole run, shared by the server and by specs that
// seed it. Set once at load time, so workers and the web server inherit it.
// A caller-provided CALLHARBOR_E2E_DATA_DIR must be a fresh directory: the
// identity and calls specs assume a new database and the fixed root password.
// Only a directory created here is marked for removal; globalTeardown deletes
// that mark's directory after the web server stops.
if (process.env.CALLHARBOR_E2E_DATA_DIR) {
  // A caller's directory is never owned here, even if an earlier run left the mark set.
  delete process.env.CALLHARBOR_E2E_OWNED_DATA_DIR;
} else {
  process.env.CALLHARBOR_E2E_DATA_DIR = mkdtempSync(join(tmpdir(), "callharbor-e2e-"));
  process.env.CALLHARBOR_E2E_OWNED_DATA_DIR = process.env.CALLHARBOR_E2E_DATA_DIR;
}
const e2eDataDir = process.env.CALLHARBOR_E2E_DATA_DIR;

export default defineConfig({
  testDir: "./tests-e2e",
  globalTeardown: "./tests-e2e/global-teardown.ts",
  fullyParallel: false,
  workers: 1,
  forbidOnly: !!process.env.CI,
  retries: process.env.CI ? 1 : 0,
  reporter: [["list"], ["html", { open: "never", outputFolder: "playwright-report" }]],
  use: {
    baseURL: `http://127.0.0.1:${port}`,
    trace: "retain-on-failure",
    reducedMotion: "reduce",
  },
  // identity.spec.ts runs the first-run setup wizard, which exists only while no
  // administrator does. It runs first, in its own project, so no other spec's
  // setup can create the administrator before it. Every other spec depends on it.
  projects: [
    {
      name: "identity",
      testMatch: /identity\.spec\.ts/,
      use: { ...devices["Desktop Chrome"] },
    },
    {
      name: "chromium",
      testIgnore: [
        /identity\.spec\.ts/,
        /profile-bootstrap\.spec\.ts/,
        /profiles\.spec\.ts/,
        /settings\.spec\.ts/,
        // admin.spec.ts needs the profile server's master key and simulator allowlist.
        /admin\.spec\.ts/,
        ...(process.env.CALLHARBOR_CAPTURE_SCREENSHOTS ? [] : [/screenshots\.spec\.ts/]),
      ],
      dependencies: ["identity"],
      use: { ...devices["Desktop Chrome"] },
    },
    {
      // The profile server (4177) starts with no administrator. profile-bootstrap
      // creates the first one through the real setup wizard, then the profile
      // and settings specs run against that server.
      name: "profile-bootstrap",
      testMatch: /profile-bootstrap\.spec\.ts/,
      use: { ...devices["Desktop Chrome"], baseURL: `http://127.0.0.1:${profilePort}` },
    },
    {
      name: "profile",
      testMatch: /(profiles|settings|admin)\.spec\.ts/,
      dependencies: ["profile-bootstrap"],
      use: { ...devices["Desktop Chrome"], baseURL: `http://127.0.0.1:${profilePort}` },
    },
  ],
  // gracefulShutdown makes Playwright send SIGTERM before any SIGKILL. Without it,
  // the EXIT traps in serve-e2e.sh never run, and the key and data directories remain.
  webServer: [
    {
      command: "bash ../scripts/serve-e2e.sh",
      url: `http://127.0.0.1:${port}/healthz`,
      reuseExistingServer: false,
      timeout: 240_000,
      gracefulShutdown: { signal: "SIGTERM", timeout: 5000 },
      env: { CALLHARBOR_E2E_DATA_DIR: e2eDataDir, CALLHARBOR_E2E_OIDC_CONFIG_FILE: oidcProviderFile },
    },
    {
      command: "bash ../scripts/serve-e2e.sh",
      url: `http://127.0.0.1:${detailPort}/healthz`,
      reuseExistingServer: false,
      timeout: 240_000,
      gracefulShutdown: { signal: "SIGTERM", timeout: 5000 },
      // E2E_PUBLIC_URL is set empty on purpose: no CALLHARBOR_PUBLIC_URL, no worker.
      env: {
        CALLHARBOR_E2E_DATA_DIR: detailDataDir,
        E2E_PORT: String(detailPort),
        E2E_PUBLIC_URL: "",
        E2E_MASTER_KEY_FILE: detailKeyFile,
      },
    },
    {
      // The profile server has a master key and the sim allowlist, and no public
      // URL, so no call worker starts on it. The main server stays as it was.
      command: "bash ../scripts/serve-e2e.sh",
      url: `http://127.0.0.1:${profilePort}/healthz`,
      reuseExistingServer: false,
      timeout: 240_000,
      gracefulShutdown: { signal: "SIGTERM", timeout: 5000 },
      env: {
        CALLHARBOR_E2E_DATA_DIR: profileDataDir,
        E2E_PORT: String(profilePort),
        E2E_PUBLIC_URL: "",
        E2E_MASTER_KEY_FILE: profileKeyFile,
        // Allowlist only the loopback simulator. Unrestricted private networks are never enabled.
        CALLHARBOR_AI_PRIVATE_NETWORKS: voiceSimAllowlist,
      },
    },
    {
      // The voice simulator has no health route and every route needs the Bearer
      // key, so readiness is the startup log line. The key comes from the environment only.
      command: "cd .. && go run ./scripts/voicesim",
      wait: { stderr: /voice simulator listening/ },
      reuseExistingServer: false,
      timeout: 240_000,
      gracefulShutdown: { signal: "SIGTERM", timeout: 5000 },
      env: {
        VOICESIM_LISTEN: `127.0.0.1:${voiceSimPort}`,
        VOICESIM_API_KEY: process.env.CALLHARBOR_E2E_VOICESIM_KEY ?? "",
      },
    },
    {
      // The simulator only answers on loopback. Its client secret comes from
      // the environment, never from a command line.
      command: "cd .. && go run ./scripts/oidcsim",
      url: `http://127.0.0.1:${oidcSimPort}/.well-known/openid-configuration`,
      reuseExistingServer: false,
      timeout: 240_000,
      gracefulShutdown: { signal: "SIGTERM", timeout: 5000 },
      env: {
        OIDCSIM_LISTEN: `127.0.0.1:${oidcSimPort}`,
        OIDCSIM_ISSUER: `http://127.0.0.1:${oidcSimPort}`,
        OIDCSIM_CLIENT_ID: "callharbor",
        OIDCSIM_CLIENT_SECRET: process.env.CALLHARBOR_E2E_OIDC_SECRET ?? "",
        OIDCSIM_REDIRECT_URIS: `http://127.0.0.1:${port}/api/oidc/${oidcProviderID}/callback`,
      },
    },
  ],
});
