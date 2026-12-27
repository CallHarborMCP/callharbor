# Browser end-to-end and visual regression tests

The browser suite in `web/tests-e2e` runs Playwright against the production binary, a real SQLite data directory and simulated provider endpoints. Nothing in it calls a real provider or incurs a charge.

Run it from `web/`:

```sh
cd web
npx playwright test                 # every project
npx playwright test --retries=0     # to see flakes without CI's retry
```

Or run the stage the way CI does: `mise exec -- bash scripts/verify-local.sh --stage browser-e2e`. It needs Docker: every project, not only the visual ones, connects to the pinned browser container. The stage installs no browser of its own.

## Projects

`web/playwright.config.ts` defines the projects. Some projects share a server and its data (see [Servers](#servers)).

| Project | Specs | Browser | Purpose |
| --- | --- | --- | --- |
| `identity` | `identity.spec.ts` | pinned container | First-run setup and role checks. Runs first. |
| `chromium` | `appearance.spec.ts`, `calls.spec.ts`, `call-detail.spec.ts`, `oauth.spec.ts`, `oidc.spec.ts` | pinned container | Calls, call detail, appearance, OAuth and OIDC on the main server (4173). `admin.spec.ts` is excluded and runs in `profile`. |
| `profile-bootstrap` | `profile-bootstrap.spec.ts` | pinned container | Creates the first administrator through the setup wizard on the profile server (4177). |
| `profile` | `profiles.spec.ts`, `settings.spec.ts`, `admin.spec.ts` | pinned container | AI profiles, settings and administration on the profile server. Depends on `profile-bootstrap`. |
| `functional-gaps` | `functional-gaps.spec.ts` | pinned container | Cross-device appearance, English-only output under cs-CZ, keyboard-only use, touch targets, the phone Menu, and focus not obscured by the phone top bar (WCAG 2.4.11). |
| `visual-wizard` | `visual-wizard.spec.ts` | pinned container | Setup wizard screens on a fresh visual server, then creates the administrator through the real form. |
| `visual-setup` | `visual-setup.spec.ts` | pinned container | Creates the visual users and seeds the showcase history. Seeding is API and CLI only. |
| `visual` | `visual-screens`, `visual-states`, `visual-admin`, `visual-zoom` | pinned container | Signed-in screens, both themes, presets, AI profiles, consent and error states, administration, and 200% and 400% zoom. |
| `visual-oauth` | `visual-oauth.spec.ts` | pinned container | OAuth consent, connected apps and the "Continue with Sim" link, on the main server (4173). Depends on `chromium`. |
| `readme` | `readme.spec.ts` | pinned container | Compares the README screenshots (see [README images](#readme-images)). Depends on `visual-setup`. |
| `prototypes` | `prototypes.spec.ts` | pinned container | Design prototypes A and B at 390x844 and 1440x900, against `docs/design/screenshots`. |

## Servers

`web/playwright.config.ts` starts these servers. `serve-e2e.sh` starts each production server.

| Port | Server | Notes |
| --- | --- | --- |
| 4173 | main server | Public URL, OIDC simulator, call worker off. |
| 4174 | call-detail server | Master key, no public URL. |
| 4175 | OIDC simulator | Test tooling. |
| 4176 | voice simulator | `scripts/voicesim`, test tooling. |
| 4177 | profile server | Master key, simulator allowlist, no administrator until `profile-bootstrap`. |
| 4178 | visual server | Master key, no public URL, retention 3650 days, showcase data. |
| 4179 | prototype preview | `vite preview` of `vite.prototypes.config.ts`. |
| 4180 | browser server | Pinned Playwright container, `run-server`. |

The visual server has no public URL, so it has no OAuth or MCP routes. The product rejects an OIDC provider file without a public URL, and a public URL would start the call worker. That is why the consent and connected-apps screens run on the main server.

## The browser container

Visual projects render in the pinned image, so screenshots match on any host. `web/tests-e2e/browser.Dockerfile` holds the `FROM` line. Renovate tracks it under the `playwright` group with `@playwright/test` (`renovate.json`).

The group is not atomic. If a second Playwright release lands inside the 3-day `minimumReleaseAge`, a group PR can pair the older npm version with the newer image. `browser-e2e` then fails with a version-mismatch error from `browser-server.sh`. It clears when the newer npm version ages and Renovate updates the branch. Approving a held group on the Dependency Dashboard does not re-pair versions.

`web/tests-e2e/browser-server.sh` checks that the image tag matches the installed `@playwright/test` version and fails before starting if they differ. It starts the container in the foreground with `docker run --name "callharbor-browser-$$-$RANDOM" --network host --init --rm`, with `web/node_modules` mounted read-only. Playwright connects to `ws://127.0.0.1:4180/`. The script's EXIT trap runs `docker rm -f` on that name. A killed run can skip the trap, so `--rm` and the unique name are the backstop. To clear a leftover container by hand, run `docker rm -f <name>`.

**Shared hosts.** The browser server is unauthenticated and listens on 127.0.0.1 with `--network host`. Any local user or process can reach port 4180 while a run is active, and drive a real browser with no login. On a shared host, run the visual projects only on a machine you control, or stop the run as soon as it finishes.

To change the image and the npm version, update both together through the Renovate group.

## Quick and full runs

`mise exec -- bash scripts/verify-local.sh --quick` runs without Docker. It sets `CALLHARBOR_E2E_SKIP_BROWSER_SERVER=1`, which removes the browser and prototype servers and excludes the `visual-wizard`, `visual`, `visual-oauth`, `readme` and `prototypes` projects. It passes these specs to Playwright: `appearance`, `oidc`, `calls`, `call-detail`, `profile-bootstrap`, `profiles`, `settings`, `admin` and `functional-gaps` (`verify-local.sh`, web stage). Projects they depend on also run, so `identity.spec.ts` and `visual-setup.spec.ts` run too. `oauth.spec.ts` runs only in the full suite.

Full verification and CI unset that variable. The `web` stage then runs lint, typecheck, Vitest with coverage and the build, and the `browser-e2e` stage runs `npx playwright test` for every project. Every project connects to the pinned browser container, so the stage downloads no browser. The quick subset is part of that run, so it is not run a second time. Quick mode runs without Docker, so it is the only path that installs a local Chromium (`npx playwright install --with-deps chromium` in the `web` stage); that install is for local developers and is not used by CI.

## Visual baselines

Baselines are stored beside their spec under `web/tests-e2e/__screenshots__/<spec>/` (`visualSnapshotPath` in `playwright.config.ts`). Prototype baselines are in `docs/design/screenshots/`, and README baselines are in `docs/assets/screenshots/`. File names have no platform suffix.

Every visual capture uses the same settings. Except where noted, they are in `web/tests-e2e/visual-helpers.ts` and `visual-session.ts`:

- animations disabled, caret hidden, CSS pixel scale;
- `timezoneId: "UTC"` and `locale: "en-US"`, set in `web/playwright.config.ts`;
- `maxDiffPixels: 20`, with Playwright's default colour `threshold`. The budget is absolute, not a ratio, because a ratio allows more pixels on a taller page. One changed short word or digit changes about 30 to 90 pixels, so 20 still catches it. The budget is not raised to hide a change. A capture that differs by more than 20 pixels is investigated, and the cause is fixed in the test or the product. There is no other tolerance;
- every capture asserts its viewport size, runs an axe check (WCAG 2.2 A/AA, zero critical or serious violations) and asserts no horizontal scroll, before the image is compared.

Two rules keep the images honest.

**Masks cover only values that change between runs, and each mask has a reason in its spec.**

- **Call recording player** (not masked). `checkRecordingPlayer` runs in every capture that shows it. The capture passes its call id (`captureChecked` option `callId`). The check asserts the player is visible with `controls`, at least 44px tall, filling its column without overflow, its duration matches the seeded metadata, and the product's "Duration" text shows the same m:ss value. It then fills the buffer by playback (see [Recording player playback](#recording-player-playback)), so the progress track paints the same on every run. The product still renders `preload="metadata"`, and no CSS is overridden. README images are never masked.
- **Audit log** (`visual-admin.spec.ts`). The Resource id `<code>` holds the target's random user id (`usr_` plus base64url, which can contain "-"). It is masked in every audit capture. It is rendered with `word-break: break-all` (`.ch-resource-id`), so its wrapped height depends only on its length. A "-" at a wrap point can change a cell's line count and the page height. The unit test covers an id that contains "-". The captures show one seeded event for `maya.chen`, so the row is fixed.
- **Users table** (`visual-admin.spec.ts`, `sessionCounts`). Session and connected-app counts change with each run's sign-ins.
- **OAuth consent** (`visual-oauth.spec.ts`). The generated client id (`.ch-identity-value`). The user name is fixed, so the footer, including "Not you? Sign out", is not masked.
- **Connected apps** (`visual-oauth.spec.ts`). The client id `<code>` in each grant (`.ch-grant-main > .ch-break > code`) and the grant dates (`.ch-grant-dates`), which come from the run's clock. Scope codes (`mcp:read`, `mcp:call`) are fixed and visible.

Fixed accounts are created by setup steps, never by a capture: the empty-state user `sam.rivera` by `visual-setup.spec.ts`, and the OAuth user `visual-app-user` by `createUser` in `visual-oauth.spec.ts`. `createUser` treats a 409 `username_taken` as "already exists", so a restarted worker or a repeat continues. Passwords come from `visualPassword(...)` and are the same for every worker of a run. The OAuth tests revoke the user's existing grants before they grant their own client (`clearGrants`), so the connected-apps list shows only the test's grant. The showcase owner's AI profile names are fixed, so the profile list is not masked.

**Recording state.** The seeder leaves recording on for the visual user. A capture that shows the preference or the player first asserts that state with `ensureRecordingOn`. The consent test turns recording off, and its `finally` block restores it.

**Phone navigation is closed during a capture, with no adjustment.** On phones the top app bar is sticky and the Menu panel is closed until opened, so a full-page capture shows the bar once and no navigation panel. Captures that need the Menu open call `openMenuIfPhone` first.

### Recording player playback

`checkRecordingPlayer` sets the audio element to muted and 16x playback, plays it to `ended`, rewinds to 0:00, and restores the muted state and rate. Chromium buffers only ahead of the playhead, so a paused player does not fill the progress track on every run. The test then asserts one buffered range from 0 to the end, a paused player and a playhead at 0:00. This is a test-time step; the product's markup and CSS are unchanged.

### What is captured

- **Widths.** Dashboard, calls, call detail and settings (light), the admin users list, the audit log, AI profiles and the recording consent dialog are captured at all six widths: 320, 360, 390, 768, 1024 and 1440 (`widths` in `visual-helpers.ts`). Dashboard and calls are also captured in dark at all six widths. Settings in dark is captured at 390 and 1440. The call detail in dark is captured at 390, and the admin users list in dark at 1440.
- **Setup wizard, sign-in, OAuth consent and connected apps** are captured at 390, 768 and 1440.
- **Call detail** (`call-detail-recorded-{width}`) is captured at 320, 360, 390, 768, 1024 and 1440, plus `call-detail-recorded-dark-390`.
- **Dashboard** always uses the **All time** window. `visual-session.ts` switches the window before each capture. The "Last 7 days" window is computed from the live server clock, so its rows drift. No baseline captures it.
- The seed clock is `SEED_NOW` in `visual-fixture.ts`, passed to the seeder as `--now`. The same clock always yields the same rows.

### Deliberate omissions

- **320 and 360 for connected apps and the Sim sign-in link.** These are one column of the same controls at every phone width, so 390 covers the narrowest phone layout. The OAuth consent screen is the exception with a check at 320 and 360 but no screenshot: `visual-oauth.spec.ts` asserts the viewport, no horizontal scroll, that Allow is in view, and no serious axe violations at both widths.
- **320 and 360 for the setup wizard and sign-in.** The label-geometry check in `visual-wizard.spec.ts` runs at 390, the narrowest width that still shows the label column.
- **Dark settings at widths other than 390 and 1440, and dark admin screens other than the desktop users list.** They use the same tokens as the captured dark views.

## README images

The README images are the registry in `readme.spec.ts` (file, width, appearance and screen). Every README image must be referenced once as markdown with alt text, have one registry entry and have one PNG in `docs/assets/screenshots`. The `README screenshot references` test fails on any mismatch, and its message names the fix. Any other mention of `docs/assets/screenshots` (HTML `<img>`, a link) fails the test.

`dashboard-desktop.png` and `call-detail-desktop.png` duplicate matrix baselines on purpose: they capture the same screens as `dashboard-light-1440` and `call-detail-recorded-1440`.

The `readme` project compares each image with `toHaveScreenshot` at the same tolerance as the visual baselines, in the required `browser-e2e` stage. A missing PNG fails, because Playwright's default update mode writes the actual image and then fails the test. A metadata-only PNG change (for example a text chunk) passes, because the comparison is on decoded pixels.

When an intended UI change alters a README screenshot, regenerate it (see below), review the changed PNG against the screen it shows, and commit it in the same PR as the UI change. CI never runs `--update-snapshots` and never commits or pushes images.

## Updating baselines

Only the visual projects update baselines. Run this from `web/`:

```sh
npx playwright test --project=visual-wizard --project=visual-setup --project=visual --project=visual-oauth --project=readme --project=prototypes --update-snapshots --retries=0 --workers=1
```

To regenerate only the README images:

```sh
npx playwright test --project=readme --update-snapshots --retries=0 --workers=1
```

This also runs `visual-wizard` and `visual-setup`, which `readme` depends on. `--update-snapshots` without a value means `changed`, so only a snapshot that differs or is missing is written.

Before a baseline run:

- Do not start a second Playwright run while one is active. Each run starts every server in `playwright.config.ts` on its fixed port, so concurrent runs collide.
- Check that the served bundle matches the source. The visual servers serve the embedded build in `web/static`. `scripts/serve-e2e.sh` rebuilds it when it is missing or older than the web sources. If a stale bundle is served anyway, the capture shows the old UI and the diff looks like flake.

After a run, review each changed PNG against the screen it shows, and confirm the diff is the intended change. Never update the baselines of the functional projects. Do not commit a baseline change without independent review: the author of a change does not approve its own baseline.

## OAuth registration limit

Dynamic client registration allows 20 registrations per 10-minute window per client IP (`registerPerWindow`, `internal/oauth/register.go`). Repeats beyond that return HTTP 429. Per full run against the main server (4173), `oauth.spec.ts` registers 5 clients and `visual-oauth.spec.ts` registers 2, 7 in total. Do not run the OAuth group with a high `--repeat-each` against one server. The limit is intentional and is not raised.

## Outputs

Failures keep their traces and screenshots in `web/test-results`, and the HTML report is in `web/playwright-report`. CI uploads both as an artifact when the `browser-e2e` stage fails, for 14 days.

## Voice simulator for manual testing

`scripts/voicesim` is a loopback-only stand-in for the voice providers. Use it to test AI profiles without a paid provider. It is test tooling, not a provider.

- `VOICESIM_API_KEY` is required and must be at least 16 bytes. Every route requires it as a Bearer token.
- `VOICESIM_LISTEN` defaults to `127.0.0.1:4180`. It must be a loopback IP address. Host names are refused. Port 4180 is also the browser server, so set another port if you run both.
- Routes (`internal/voicesim/sim.go`): `/v1/realtime`, `/v1/live/sessions`, `/v1/text-only` and `/v1/stall`, plus `GET /_sim/observations` (recorded connections, no secrets) and `PUT /_sim/reset`.

Use an endpoint such as `ws://127.0.0.1:4180/v1/realtime`. Loopback is a private destination, so list it in `CALLHARBOR_AI_PRIVATE_NETWORKS=127.0.0.1/32`. Without that, validation shows **The endpoint resolves to a private address that this server does not allow.**

## Scope limits

- The visual server has no OIDC provider and no OAuth routes. OIDC sign-in is covered on the main server by `oidc.spec.ts`.
- Recording-off call detail is covered by `call-detail.spec.ts` (the `no_recording` fixture) and by `settings.spec.ts`. The showcase has one recorded call, so the visual matrix has no recording-off capture.
