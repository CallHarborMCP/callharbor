import { rmSync } from "node:fs";

/**
 * Runs once after every test and after the web servers have stopped. It removes
 * only directories playwright.config.ts created, each marked by an OWNED variable:
 * the shared data directory, the call-detail data directory, the call-detail
 * master-key directory and the per-run OIDC directory. A directory the caller
 * named is never marked.
 */
export default function globalTeardown(): void {
  for (const path of [
    process.env.CALLHARBOR_E2E_OWNED_DATA_DIR,
    process.env.CALLHARBOR_E2E_DETAIL_OWNED_DATA_DIR,
    process.env.CALLHARBOR_E2E_KEY_DIR,
    // Holds the per-run OIDC client secret and provider file.
    process.env.CALLHARBOR_E2E_OIDC_DIR,
  ]) {
    if (path) rmSync(path, { recursive: true, force: true });
  }
}
