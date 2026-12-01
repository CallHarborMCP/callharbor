import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { defineConfig, devices } from "@playwright/test";

const port = 4173;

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
  webServer: {
    command: "bash ../scripts/serve-e2e.sh",
    url: `http://127.0.0.1:${port}/healthz`,
    reuseExistingServer: false,
    timeout: 240_000,
    env: { CALLHARBOR_E2E_DATA_DIR: e2eDataDir },
  },
});
