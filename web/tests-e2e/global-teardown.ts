import { rmSync } from "node:fs";

/**
 * Runs once after every test and after the web server has stopped. It removes
 * the data directory only when playwright.config.ts created it, which it marks
 * with CALLHARBOR_E2E_OWNED_DATA_DIR. A directory the caller named through
 * CALLHARBOR_E2E_DATA_DIR is never marked, so it is never removed.
 */
export default function globalTeardown(): void {
  const owned = process.env.CALLHARBOR_E2E_OWNED_DATA_DIR;
  if (!owned) return;
  rmSync(owned, { recursive: true, force: true });
}
