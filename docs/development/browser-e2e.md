# Browser end-to-end and visual regression tests

The browser suite in `web/tests-e2e` runs Playwright against the production binary, a real SQLite data directory and simulated provider endpoints. Nothing in it calls a real provider or incurs a charge.

## Projects

`web/playwright.config.ts` defines the projects. Each one is a separate Playwright project with its own servers and data.

| Project | Specs | Browser | Purpose |
| --- | --- | --- | --- |
| `identity` | `identity.spec.ts` | local Chromium | First-run setup and role checks. Runs first. |
| `chromium` | most functional specs | local Chromium | Calls, call detail, appearance, OAuth and OIDC on the main server. |
| `profile-bootstrap`, `profile` | profile and settings specs | local Chromium | AI profiles, settings and admin on the profile server. |
| `functional-gaps` | `functional-gaps.spec.ts` | local Chromium | Cross-device appearance, English-only output under cs-CZ, keyboard-only journey, touch targets, the phone Menu disclosure, and focus not obscured by the phone top bar (WCAG 2.4.11) at 390 and 768. |
| `visual-wizard` | `visual-wizard.spec.ts` | pinned container | First-run setup wizard screens on a fresh server, then creates the administrator through the real form. |
| `visual-setup` | `visual-setup.spec.ts` | local Chromium | Creates the visual user and the empty-state user once, and seeds the showcase history. |
| `visual` | `visual-screens.spec.ts`, `visual-states.spec.ts`, `visual-admin.spec.ts`, `visual-zoom.spec.ts` | pinned container | Signed-in screens at six widths, both themes, presets, AI profiles, consent and error states, administration screens, empty-state users, and 200% and 400% zoom with reflow checks. |
| `visual-oauth` | `visual-oauth.spec.ts` | pinned container | OAuth consent, connected apps and the "Continue with Sim" sign-in link, on the main server (4173). |
| `readme` | `readme.spec.ts` | pinned container | Compares the README screenshots in `docs/assets/screenshots` (depends on `visual-setup`). Checks that the README references, the PNGs and the images registry in `readme.spec.ts` match one-to-one. |
| `prototypes` | `prototypes.spec.ts` | pinned container | Design prototypes A and B at 390 and 1440, against `docs/design/screenshots`. |

## Servers

| Port | Server | Notes |
| --- | --- | --- |
| 4173 | main production server | Public URL, OIDC simulator, call worker off. |
| 4174 | call-detail server | Master key, no public URL. |
| 4175 | OIDC simulator | Test tooling only. |
| 4176 | voice simulator | Test tooling only. |
| 4177 | profile server | Master key, simulator allowlist. |
| 4178 | visual server | Master key, no public URL, retention at 3650 days, showcase data. |
| 4179 | prototype preview | `vite preview` of `vite.prototypes.config.ts`. |
| 4180 | browser server | Pinned Playwright container, `run-server`. |

The visual server has no public URL, so OAuth and MCP routes do not exist on it. The product rejects an OIDC provider file without a public URL, and starting a public URL would start the call worker. That is why the consent and connected-apps screens run on the main server.

## The browser container

Visual projects render in the pinned image `mcr.microsoft.com/playwright`, so screenshots match on any host. `web/tests-e2e/browser.Dockerfile` holds the one `FROM` line that names the image. Renovate tracks that file and groups it with `@playwright/test` under the `playwright` group. Renovate has no release timestamp for Microsoft tags, so it does not age-gate the image. The image normally moves only with an npm version that has passed the 3-day `minimumReleaseAge`. This is not atomic: if a second Playwright release lands inside that window, a group PR can pair the older aged npm version with the newer image. The `browser-e2e` stage then fails with a version-mismatch error from `browser-server.sh`. It clears when the newer npm ages and Renovate updates the branch. Approving a held group on the Dependency Dashboard only skips the `minimumGroupSize` wait; it does not re-pair versions.

`web/tests-e2e/browser-server.sh` starts the container in the foreground with `docker run --name`, a unique per-run name, `--network host`, `--init`, `--rm`, and a read-only mount of `web/node_modules`. Playwright connects to it over `ws://127.0.0.1:4180/`. The script's EXIT trap removes the container by name when the script exits normally. A killed run may not reach the trap, so `--rm` (the container is removed when it stops) and the unique per-run name are the backstop. A leftover container from a killed run is removed by `docker rm` if you need to clear it by hand.

**Shared hosts.** The browser server is unauthenticated and listens on 127.0.0.1 with `--network host`, so every local user and process can reach it on port 4180 while a run is active. It drives a real browser with no login. On a shared host, run the visual projects only on a machine you control, or stop the run as soon as it finishes.

The script checks that the image tag matches the installed `@playwright/test` version and fails before starting if they differ. Update both together, through the Renovate group.

## Quick and full runs

`mise exec -- bash scripts/verify-local.sh --quick` runs without Docker. It sets `CALLHARBOR_E2E_SKIP_BROWSER_SERVER=1`, which removes the browser and prototype servers and skips the visual, README and prototype projects. The functional projects still run on local Chromium.

Full verification and CI unset that variable, so every project runs. In full mode, the `web` stage runs only the Vitest and build checks, and the `browser-e2e` stage runs the complete `npx playwright test` suite. That suite contains every test of the quick-mode subset, so the subset is not run a second time.

## Visual baselines

Baselines are stored under `web/tests-e2e/__screenshots__/` (one folder per spec) and `docs/design/screenshots/` (prototypes). File names have no platform suffix.

Every visual capture uses the same settings, set in `web/tests-e2e/visual-helpers.ts`:

- animations disabled, caret hidden, CSS pixel scale
- `timezoneId: "UTC"` and `locale: "en-US"`
- `maxDiffPixels: 20`, with Playwright's default colour `threshold`. The budget is absolute, because a ratio would allow more pixels on a taller page. Two clean local runs measured 0 differing pixels. CI runs the same pinned image on a different host CPU, where Skia's SIMD paths can change anti-aliasing slightly, so the budget leaves room for that. One changed short word or digit changes about 30 to 90 pixels, so 20 still catches it. The budget is not raised to hide a change: a capture that differs by more than 20 pixels is investigated, and the cause is fixed in the test or the product. There is no measured-noise constant: the budget is the only tolerance. One audit log capture (a 22px page-height difference at 360, 390 and 768) failed once in an earlier visual run and did not recur in 36 isolated repeats or in the later runs. Its cause is explained under the audit log mask below (a dash in a random user id changed a wrap point), so it is not treated as noise.
- every capture asserts its viewport size, runs an axe check for WCAG 2.2 A/AA (zero critical or serious violations) and asserts no horizontal scroll, before the image is compared

Two rules keep the images honest:

- **Masks cover only values that change between runs, and each mask has a reason in its spec.** The current masks are:
  - The call recording player is not masked. `checkRecordingPlayer` in `visual-helpers.ts` runs in every capture that shows it, and each such capture names its call id (`captureChecked` option `callId`). It checks that the player is visible with `controls`, that it is at least 44px tall (the `--control-min` touch target), that it fills its column without overflow, that its duration matches the seeded recording metadata, and that the product's "Duration" text shows the same m:ss value. Then it fills the buffer by playback (see the playback step below), so the progress track paints the same on every run. The track used to paint only the part the browser had fetched: with `preload="metadata"` the amount differed between runs (8 to 39 seconds of a 134-second file were measured, a 250 to 320 pixel diff), and no wait fixed that. The product still renders `preload="metadata"`, and no CSS is overridden. The README images are never masked.
  - Audit log (`visual-admin.spec.ts`): the Resource id `<code>`, which holds the target's random user id (`usr_` plus base64url, so it can contain "-"), in every audit log capture at all six widths: the table at 1024 and 1440, and the cards at 320, 360, 390 and 768. The id is masked because its value differs per run. It is also rendered with `word-break: break-all` (`.ch-resource-id`), so its wrapped height depends only on its length. Before that, a "-" that landed at a wrap point changed the cell's line count and the page height by 22px (measured in CI and reproduced by a probe: 1284 against 1262 at 360px). The unit test covers an id that contains "-". The captures filter to the seeder's `recording.preference_changed` for `maya.chen` in a window at the seed clock (`2026-11-28T11:00` to `13:00`), so each shows exactly one event with a fixed "When". The cell texts of that row are also asserted as text, and overflow is checked by `audit cells hold their content without overflow`.
  - Users table (`visual-admin.spec.ts`, `sessionCounts`): the session and connected-app counts, in table columns 4 and 5 and the profile facts. They change with each run's sign-ins.
  - OAuth consent (`visual-oauth.spec.ts`): the generated client id only (`.ch-identity-value`). The user name is fixed, so the footer, including "Not you? Sign out", is not masked and stays part of the baseline.
  - Connected apps (`visual-oauth.spec.ts`): the client id `<code>` in each grant (`.ch-grant-main > .ch-break > code`) and the grant dates (`.ch-grant-dates`), which come from the run's clock. The scope codes (`mcp:read`, `mcp:call`) are fixed and stay visible, and the signed-in header is not masked.

  The fixed visual accounts are created by a setup step, never by a capture: the empty-state user `sam.rivera` by `visual-setup.spec.ts`, and the OAuth user `visual-app-user` by `createUser` in `visual-oauth.spec.ts`, which every OAuth test calls. `createUser` treats a 409 `username_taken` as "already exists", so a restarted worker or a repeat continues. Each account's password is derived from the run key by `visualPassword(...)`, so every worker of the run computes the same password. Specs only sign in. The OAuth tests revoke that user's existing grants before they grant their own client, so the connected-apps list shows only the test's own grant.

  The showcase owner's AI profiles use fixed names ("Telnyx main line" and "Appointment assistant"), so the profile list is not masked.

  **Recording state.** The seeder leaves recording on for the visual user. A capture that shows the preference or the player asserts that state first with `ensureRecordingOn`. The consent test turns recording off, and its `finally` block turns it back on, so a failure cannot leak "off" into later specs.

- **The phone navigation is closed during a capture, with no adjustment.** On phones the top app bar is sticky at the top of the page, and the Menu panel is closed until the user opens it, so a full-page capture shows the bar once and no navigation panel. `captureChecked` and the README captures make no change to the navigation. Captures that need the Menu open use `openMenuIfPhone` first.
- **The recording player is filled by playback before its capture.** `checkRecordingPlayer` sets the audio element to muted and 16x playback, plays it to `ended` (about 8.5 seconds for the 134-second showcase recording), rewinds to 0:00, and restores the muted state and rate. Chromium stops buffering ahead of a paused element, so a paused load (even with `preload="auto"`) stopped at 100 of 134 seconds in a probe. Playback fills the whole file. The test then asserts one buffered range from 0 to the end, a paused player and a playhead at 0:00. This is a test-time playback step, not a style change: the product's markup and CSS are unchanged. It is documented here next to the navigation change above. Headless playback needed no user gesture in the probes.

**Widths.** The signed-in screens (dashboard, calls, call detail, settings in light), the admin users list, the admin audit log, AI profiles and the recording consent dialog are captured at all six widths (320, 360, 390, 768, 1024, 1440) in light. Dashboard and calls are also captured in dark at all six widths. Settings in dark is captured at 390 and 1440, and the call detail in dark at 390. The admin users list is also captured in dark at 1440. The setup wizard, sign-in, OAuth consent and connected apps are captured at 390, 768 and 1440.

Deliberate omissions, and why:

- **320 and 360 screenshots for connected apps and the Sim sign-in link.** These screens are one column of the same controls at every phone width, so 390 already covers the narrowest phone layout. The visual server has no OAuth routes, so these run on the main server, which keeps that matrix small. The OAuth consent screen is the one exception that has a check at 320 and 360 without a screenshot: `visual-oauth.spec.ts` asserts its viewport, no horizontal scroll, that the Allow button is in view, and zero serious axe violations at both widths.
- **320 and 360 for the setup wizard and sign-in.** Both are one column of the same controls. The label-geometry regression in `visual-wizard.spec.ts` runs at 390, the narrowest width that still shows the label column.
- **Dark settings at widths other than 390 and 1440, and dark admin screens other than the desktop users list.** Those screens use the same tokens as the captured dark views, so the two bracketing widths cover the theme.

**README images.** The README images are the registry in `readme.spec.ts` (file, width, appearance and screen). The README image references, the PNGs in `docs/assets/screenshots` and the registry must match one-to-one: every image is referenced once with alt text, has one registry entry and has one PNG. The `README screenshot references` test fails on any mismatch, and its message names the fix. Write each README screenshot as a markdown image: any other mention of `docs/assets/screenshots` (HTML `<img>`, a link) fails the test. Some README images duplicate matrix baselines on purpose: `dashboard-desktop.png` and `call-detail-desktop.png` capture the same screens as `dashboard-light-1440` and `call-detail-recorded-1440`.

The `readme` project compares each image with the same `toHaveScreenshot` check and tolerance as the visual baselines, in the required `browser-e2e` stage. A missing PNG fails, because Playwright's default update mode writes the actual image and then fails the test. A metadata-only PNG change (for example a text chunk) passes, since the comparison is on decoded pixels. When an intended UI change alters a README screenshot, regenerate it with the command above, review the changed PNG against the screen it shows, and commit it in the same PR as the UI change. CI never runs `--update-snapshots` and never commits or pushes images.

Dashboard captures use the **All time** window. The "Last 7 days" window is computed from the live server clock, not the seed clock, so its rows drift as real time passes. No baseline captures it.

The seed is fixed at `SEED_NOW` in `visual-fixture.ts`. The seeder's `--now` flag sets the clock, so the same clock always yields the same rows.

### Updating baselines

Only the visual projects update baselines:

```sh
cd web
npx playwright test --project=visual-wizard --project=visual-setup --project=visual --project=visual-oauth --project=readme --project=prototypes --update-snapshots --retries=0 --workers=1
```

The command above runs `visual-oauth` and `visual` in one invocation. To regenerate only the README images, run:

```sh
cd web
npx playwright test --project=readme --update-snapshots --retries=0 --workers=1
```

This also runs `visual-wizard` and `visual-setup`, which the `readme` project depends on. `--update-snapshots` without a value means `changed`, so only a snapshot that differs (or is missing) is written. Do not start a second Playwright run while one is active: each run starts every server in `playwright.config.ts` on its fixed port, whichever projects it selects, so concurrent runs collide. Capture every visual state on the "All time" dashboard window only. The "Last 7 days" window is not captured, and a comment in each spec says so.

The visual servers serve the embedded build in `web/static`. `scripts/serve-e2e.sh` rebuilds it when it is missing or older than the web sources, so a baseline is always captured from the current UI. Before a baseline run, check that the served bundle matches the source. A bundle built before a product change captures the old UI, and the diff then looks like flake.

Never update the baselines of the functional projects. Do not commit a baseline change without independent review: the author of a change does not approve its own baseline. Review each changed PNG against the screen it shows, and confirm that the diff is the intended change.

## Running the suite

```sh
cd web
npx playwright test                 # every project; zero skipped in a clean run
npx playwright test --retries=0     # to see flakes without CI's retry
```

Do not run the OAuth group (`oauth.spec.ts`) with a high `--repeat-each` against one server. Dynamic client registration is rate-limited to 20 registrations per 10-minute window per client IP (`registerPerWindow`, `internal/oauth/register.go`), so repeats are refused with HTTP 429. Per full run against the main server (4173), `oauth.spec.ts` registers 5 clients and `visual-oauth.spec.ts` registers 2 (one client each for the consent and connected-apps screens, shared across widths), 7 in total. `visual-oauth.spec.ts` shares one client per name across widths, because the consent screen never skips for an existing grant, and each connected-apps test clears the user's grants first. The limit is intentional and is not raised.

Failures keep their traces and screenshots in `web/test-results`, and the HTML report is in `web/playwright-report`. CI uploads both folders as an artifact when a run fails, for 14 days.

## Voice simulator for manual testing

`scripts/voicesim` is a loopback-only stand-in for the voice providers. Use it to test AI profiles without a paid provider. It is test tooling, not a provider.

- `VOICESIM_API_KEY` is required and must be at least 16 bytes. Every route requires it as a Bearer token.
- `VOICESIM_LISTEN` defaults to `127.0.0.1:4180`. It must be a loopback IP address. Host names are refused. The browser server in [Servers](#servers) also uses port 4180, so set another port if you run both.
- Routes: `/v1/realtime`, `/v1/live/sessions` (no query string), `/v1/text-only` (plain HTTP) and `/v1/stall` (accepts the upgrade and then sends nothing).
- `GET /_sim/observations` lists recorded connections without secrets. `PUT /_sim/reset` clears them.

Use an endpoint such as `ws://127.0.0.1:4180/v1/realtime`. Loopback is a private destination, so list it: `CALLHARBOR_AI_PRIVATE_NETWORKS=127.0.0.1/32`. Without that, validation shows **The endpoint resolves to a private address that this server does not allow.**

## Scope limits

- The visual server has no OIDC provider and no OAuth routes. OIDC sign-in is covered on the main server by `oidc.spec.ts`.
- The recording-off state is covered by `call-detail.spec.ts` (the `no_recording` fixture) and by `settings.spec.ts`. The showcase has one recorded call, so the visual matrix does not include a recording-off capture.
- The prototypes have no separate forbidden screen in prototype B. Its admin tab carries a denied state, which is captured as the forbidden view.
