import { createHmac } from "node:crypto";
import { readFileSync } from "node:fs";
import { join } from "node:path";

// The shared fixture of the visual server. visual-setup.spec.ts writes it once per
// run, and every visual spec reads it. It lives in the run's key directory, which
// playwright.config.ts creates and globalTeardown and serve-e2e.sh remove, so no
// fixture file outlives the run.

export const VISUAL_ORIGIN = "http://127.0.0.1:4178";
export const ROOT_USERNAME = "root";
export const VISUAL_USER = "maya.chen";
/**
 * The ordinary user with no calls, created once by visual-setup.spec.ts. The name is fixed so the
 * "Signed in as" header is the same on every run; the visual data directory is fresh per run, so
 * it cannot already exist.
 */
export const EMPTY_USER = "sam.rivera";
/**
 * The clock the showcase is seeded at. Calls are placed relative to it, so the same
 * clock always yields the same rows. The live server reads the real date, so the
 * dashboard "Last 7 days" window is not reproducible here: the visual dashboard
 * captures use "All time".
 */
export const SEED_NOW = "2026-11-28T12:00:00Z";

export interface VisualManifest {
  readonly owners: readonly {
    readonly username: string;
    readonly user_id: string;
    readonly call_ids: readonly string[];
    readonly showcase?: { readonly recorded: string; readonly transcript_turns: number };
  }[];
}

/** The run's key directory, which holds the master key and the visual manifest. */
function keyDir(): string {
  const dir = process.env.CALLHARBOR_E2E_KEY_DIR;
  if (!dir) throw new Error("key directory is not set; playwright.config.ts sets it");
  return dir;
}

/** Where the setup writes the manifest the visual specs read. */
export function manifestPath(): string {
  return join(keyDir(), "visual-manifest.json");
}

/** The seeded ids. Throws if the setup did not run, so a spec never guesses an id. */
export function readManifest(): VisualManifest {
  return JSON.parse(readFileSync(manifestPath(), "utf8")) as VisualManifest;
}

/** The OAuth user, created by visual-oauth.spec.ts. Its name is fixed, like the other visual accounts. */
export const OAUTH_USER = "visual-app-user";

/** The visual accounts that sign in: the administrator, the showcase owner, the empty-state user and the OAuth user. */
export type VisualAccount = "root" | "user" | typeof EMPTY_USER | typeof OAUTH_USER;

/**
 * The passwords the visual accounts sign in with. They are derived from the run's
 * master key, so they are unique per run and are never written to disk or put on a
 * command line. Only this process and the seeded server know the key.
 */
export function visualPassword(account: VisualAccount): string {
  const master = readFileSync(join(keyDir(), "master.key"), "utf8").trim();
  const digest = createHmac("sha256", master).update(`visual-${account}`).digest("base64url");
  return `visual-${account}-${digest.slice(0, 24)}`;
}
