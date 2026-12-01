import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import { execFileSync } from "node:child_process";
import { randomBytes } from "node:crypto";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { defineConfig, devices } from "@playwright/test";

// Both web servers run serve-e2e.sh, and each would build web/static when it is
// missing. Two builds at once delete and copy the same directory, so the assets
// are built here, once, before any server starts. Playwright runs this config
// from web/, as the webServer commands assume.
if (!existsSync("static/index.html")) {
  execFileSync("bash", ["../scripts/build-web.sh"], { stdio: "inherit" });
}

const port = 4173;
// The call-detail server runs beside the default one. It has its own data
// directory and master key, and no public URL, so its call worker never starts
// and the calls specs' pending outcomes are never touched.
const detailPort = 4174;

// This config is evaluated again in every worker. The detail directories and key
// are created once, by the main process, and inherited through the environment.
// The key directory lives outside the data directory; globalTeardown removes both.
if (!process.env.CALLHARBOR_E2E_KEY_DIR) {
  const keyDir = mkdtempSync(join(tmpdir(), "callharbor-e2e-key-"));
  writeFileSync(join(keyDir, "master.key"), `${randomBytes(32).toString("base64")}\n`, { mode: 0o600 });
  process.env.CALLHARBOR_E2E_KEY_DIR = keyDir;
  process.env.CALLHARBOR_E2E_DETAIL_DATA_DIR = mkdtempSync(join(tmpdir(), "callharbor-e2e-detail-"));
  process.env.CALLHARBOR_E2E_DETAIL_OWNED_DATA_DIR = process.env.CALLHARBOR_E2E_DETAIL_DATA_DIR;
}
const detailDataDir = process.env.CALLHARBOR_E2E_DETAIL_DATA_DIR ?? "";
const detailKeyFile = join(process.env.CALLHARBOR_E2E_KEY_DIR ?? "", "master.key");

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
      testIgnore: [/identity\.spec\.ts/, ...(process.env.CALLHARBOR_CAPTURE_SCREENSHOTS ? [] : [/screenshots\.spec\.ts/])],
      dependencies: ["identity"],
      use: { ...devices["Desktop Chrome"] },
    },
  ],
  webServer: [
    {
      command: "bash ../scripts/serve-e2e.sh",
      url: `http://127.0.0.1:${port}/healthz`,
      reuseExistingServer: false,
      timeout: 240_000,
      env: { CALLHARBOR_E2E_DATA_DIR: e2eDataDir },
    },
    {
      command: "bash ../scripts/serve-e2e.sh",
      url: `http://127.0.0.1:${detailPort}/healthz`,
      reuseExistingServer: false,
      timeout: 240_000,
      // E2E_PUBLIC_URL is set empty on purpose: no CALLHARBOR_PUBLIC_URL, no worker.
      env: {
        CALLHARBOR_E2E_DATA_DIR: detailDataDir,
        E2E_PORT: String(detailPort),
        E2E_PUBLIC_URL: "",
        E2E_MASTER_KEY_FILE: detailKeyFile,
      },
    },
  ],
});
