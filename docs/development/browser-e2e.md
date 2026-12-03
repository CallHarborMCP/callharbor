# Browser end-to-end and visual regression tests

The browser suite in `web/tests-e2e` runs Playwright against the production binary, a real SQLite data directory and simulated provider endpoints. Nothing in it calls a real provider or incurs a charge.

## Projects

`web/playwright.config.ts` defines the projects. Each one is a separate Playwright project with its own servers and data.

| Project | Specs | Browser | Purpose |
| --- | --- | --- | --- |
| `identity` | `identity.spec.ts` | local Chromium | First-run setup and role checks. Runs first. |
| `chromium` | most functional specs | local Chromium | Calls, call detail, appearance, OAuth and OIDC on the main server. |
| `profile-bootstrap`, `profile` | profile and settings specs | local Chromium | AI profiles, settings and admin on the profile server. |
| `visual-setup` | `visual-setup.spec.ts` | local Chromium | Creates the administrator and visual user, seeds the showcase. |
| `functional-gaps` | `functional-gaps.spec.ts` | local Chromium | Cross-device appearance, English-only output under cs-CZ, keyboard focus, 44px touch targets. |
| `visual-wizard` | `visual-wizard.spec.ts` | pinned container | First-run setup wizard screens, on a fresh server. |
| `visual-setup` | `visual-setup.spec.ts` | local Chromium | Creates the administrator and visual user, seeds the showcase. |
| `functional-gaps` | `functional-gaps.spec.ts` | local Chromium | Cross-device appearance, English-only output under cs-CZ, keyboard-only journey, touch targets, recording-off coverage. |
| `visual` | `visual-screens.spec.ts`, `visual-states.spec.ts`, `visual-admin.spec.ts`, `visual-zoom.spec.ts` | pinned container | Signed-in screens at six widths, both themes, presets, AI profiles, consent and error states, administration screens, empty-state users, and 200% and 400% zoom with reflow checks. |
| `visual-oauth` | `visual-oauth.spec.ts` | pinned container | OAuth consent and connected apps, and sign-in with the "Continue with Sim" link, on the main server (4173). |
| `readme` | `readme.spec.ts` | pinned container | Compares the README screenshots in `docs/assets/screenshots` and checks that every reference and every PNG is used. |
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

Visual projects render in the pinned image `mcr.microsoft.com/playwright`, so screenshots match on any host. `web/tests-e2e/browser.Dockerfile` holds the one `FROM` line that names the image. Renovate tracks that file and groups it with `@playwright/test` under the `playwright` group.

`web/tests-e2e/browser-server.sh` starts the container in the foreground with `docker run --name`, a unique per-run name, `--network host`, `--init`, `--rm`, and a read-only mount of `web/node_modules`. Playwright connects to it over `ws://127.0.0.1:4180/`. The script removes the container by name on exit, and on SIGTERM, so a killed run leaves no container behind.

The script checks that the image tag matches the installed `@playwright/test` version and fails before starting if they differ. Update both together, through the Renovate group.

## Quick and full runs

`mise exec -- bash scripts/verify-local.sh --quick` runs without Docker. It sets `CALLHARBOR_E2E_SKIP_BROWSER_SERVER=1`, which removes the browser and prototype servers and skips the visual, README and prototype projects. The functional projects still run on local Chromium.

Full verification and CI unset that variable, so every project runs.

## Visual baselines

Baselines are stored under `web/tests-e2e/__screenshots__/` (one folder per spec) and `docs/design/screenshots/` (prototypes). File names have no platform suffix.

Every visual capture uses the same settings, set in `web/tests-e2e/visual-helpers.ts`:

- animations disabled, caret hidden, CSS pixel scale
- `timezoneId: "UTC"` and `locale: "en-US"`
- `maxDiffPixelRatio: 0.002`. The value leaves room for sub-pixel anti-aliasing noise, and fails a moved control or changed word, which changes hundreds of pixels at once.
- every capture asserts its viewport size, runs an axe check for WCAG 2.2 A/AA (zero critical or serious violations) and asserts no horizontal scroll, before the image is compared

Two rules keep the images honest:

- **Masks cover only per-run values, and each mask has a reason in its spec.** Every mask is one of these:
  - OAuth captures (`visual-oauth.spec.ts`): the generated client id (on the consent and connected-apps screens), the per-run user name and the grant dates, which come from the run's clock.
  - Users table (`visual-admin.spec.ts`): the session and connected-app counts, which change with each run's sign-ins.
  - Audit log (`visual-admin.spec.ts`): the Resource id `<code>` in the 1440 table and the 390 card, which holds the target's random user id. The captures filter to the seeder's `recording.preference_changed` for `maya.chen` in a window at the seed clock (`2026-11-28T11:00` to `13:00`), so each shows exactly one event with a fixed "When". The cell texts of that row are also asserted as text, and overflow is checked by `audit cells hold their content without overflow`.
  - Connected apps (`visual-oauth.spec.ts`): only the client id `<code>` in each grant. The scope codes (`mcp:read`, `mcp:call`) are fixed and stay visible.

  The empty-state user is `sam.rivera`, created once by `visual-setup.spec.ts` with a password derived from the run key (`visualPassword("sam.rivera")`). Specs only sign in; no spec creates a user, so repeats and retries do not collide. The name is fixed, so its "Signed in as" header is not masked.

  The AI profile names are not masked. The showcase gives the owner fixed names ("Telnyx main line" and "Appointment assistant"), so the profile list is the same on every run.
- **The phone navigation is static during a capture.** On phones the primary navigation is a fixed bar at the bottom of the viewport. A full-page capture would draw it over the content, so `captureChecked` and the README captures make it static for the capture only. The product's fixed behaviour is unchanged.

Dashboard captures use the **All time** window. The "Last 7 days" window is computed from the live server clock, not the seed clock, so its rows drift as real time passes. No baseline captures it.

The seed is fixed at `SEED_NOW` in `visual-fixture.ts`. The seeder's `--now` flag sets the clock, so the same clock always yields the same rows.

### Updating baselines

Only the visual projects update baselines:

```sh
cd web
npx playwright test --project=visual-wizard --project=visual-setup --project=visual --project=visual-oauth --project=readme --project=prototypes --update-snapshots --retries=0 --workers=1
```

Run `visual-oauth` and `visual` one at a time: both start a server on a fixed port, so running them together collides. Capture every visual state on the "All time" dashboard window only. The "Last 7 days" window is not captured, and a comment in each spec says so.

The visual servers serve the embedded build in `web/static`. `scripts/serve-e2e.sh` rebuilds it when it is missing or older than the web sources, so a baseline is always captured from the current UI. Before a baseline run, check that the served bundle matches the source. A bundle built before a product change captures the old UI, and the diff then looks like flake.

Never update the baselines of the functional projects. Do not commit a baseline change without independent review: the author of a change does not approve its own baseline. Review each changed PNG against the screen it shows, and confirm that the diff is the intended change.

## Running the suite

```sh
cd web
npx playwright test                 # every project; zero skipped in a clean run
npx playwright test --retries=0     # to see flakes without CI's retry
```

Failures keep their traces and screenshots in `web/test-results`, and the HTML report is in `web/playwright-report`. CI uploads both folders as an artifact when a run fails, for 14 days.

## Scope limits

- The visual server has no OIDC provider and no OAuth routes. OIDC sign-in is covered on the main server by `oidc.spec.ts`.
- The recording-off state is covered by `call-detail.spec.ts` (the `no_recording` fixture) and by `settings.spec.ts`. The showcase has one recorded call, so the visual matrix does not include a recording-off capture.
- The prototypes have no separate forbidden screen in prototype B. Its admin tab carries a denied state, which is captured as the forbidden view.
