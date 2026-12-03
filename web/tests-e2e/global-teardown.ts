import { rmSync } from "node:fs";

/**
 * Runs once after every test and after the web servers have stopped. It removes
 * only directories playwright.config.ts created, each marked by an OWNED variable:
 * the shared data directory, the call-detail, profile and visual data directories,
 * the master-key directory and the per-run OIDC directory. A directory the caller
 * named is never marked, so it is never removed here.
 */
export default function globalTeardown(): void {
  for (const path of [
    process.env.CALLHARBOR_E2E_OWNED_DATA_DIR,
    process.env.CALLHARBOR_E2E_DETAIL_OWNED_DATA_DIR,
    process.env.CALLHARBOR_E2E_PROFILE_OWNED_DATA_DIR,
    process.env.CALLHARBOR_E2E_VISUAL_OWNED_DATA_DIR,
    process.env.CALLHARBOR_E2E_KEY_DIR,
    // Holds the per-run OIDC client secret and provider file. Only the
    // directory this run created is marked; a caller-supplied one is kept.
    process.env.CALLHARBOR_E2E_OIDC_OWNED_DIR,
  ]) {
    if (path) rmSync(path, { recursive: true, force: true });
  }
}
