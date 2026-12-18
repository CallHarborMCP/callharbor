# DEV-19 direction review

Two interactive prototypes were built and compared. The chosen direction is **Prototype A (Console)**, per the CEO decision recorded on DEV-19. This review does not change that decision.

## Evidence

The prototypes live in `web/prototypes/a` and `web/prototypes/b`. The `prototypes` Playwright project builds them with `web/vite.prototypes.config.ts` and serves them with `vite preview`. It then walks each view at 390x844 (phone) and 1440x900 (desktop) in the pinned Playwright browser container. Every capture also checks the viewport size, the absence of horizontal page scroll, and that axe (WCAG 2.2 AA rule tags) reports no serious or critical violations. The images are committed baselines, so required CI fails when a prototype drifts from them.

| View | Prototype A | Prototype B |
| --- | --- | --- |
| Dashboard / home | `prototype-a-dashboard-{phone,desktop}.png` | `prototype-b-home-{phone,desktop}.png` |
| Call history | `prototype-a-calls-{phone,desktop}.png` | `prototype-b-calls-{phone,desktop}.png` |
| Call detail | `prototype-a-detail-{phone,desktop}.png` | `prototype-b-detail-{phone,desktop}.png` |
| Settings | `prototype-a-settings-{phone,desktop}.png` | `prototype-b-settings-{phone,desktop}.png` |
| Admin | `prototype-a-admin-{phone,desktop}.png` | `prototype-b-admin-{phone,desktop}.png` |
| Forbidden | `prototype-a-forbidden-{phone,desktop}.png` | `prototype-b-forbidden-{phone,desktop}.png` |
| Empty search | not available (see below) | `prototype-b-empty-search-{phone,desktop}.png` |

All files are in `docs/design/screenshots/`. To refresh them after an intentional prototype change, run `cd web && npx playwright test --project=prototypes --update-snapshots`, then review each changed image as described in `docs/development/browser-e2e.md`.

The data in both prototypes is the synthetic fixture set in `web/prototypes/fixtures/calls.ts`.

## Comparison

| Aspect | A: Console | B: Harbor cards |
| --- | --- | --- |
| Desktop navigation | Left sidebar | Top navigation |
| Phone navigation | Bottom bar | Bottom tabs |
| Call history | Dense table; cards on phones | Card list on all sizes |
| Typography | System font, 15px | System display font, 16px |
| Surfaces | Cool neutral | Warm neutral |
| Information density | High (operations tool) | Low to medium |

## Agent screenshot review of the prototypes

This section records an agent's review of the committed prototype screenshots for issue #77. It is evidence for the decision recorded below, not a replacement for it.

What works in A:

- The desktop calls table reads well for repeated scanning. Recipient, objective, start time and outcome sit in fixed columns, and recipients are clear link targets.
- The phone detail view puts the transcript first, then the timeline, outcome and audio. That order matches the questions a user has after a call.
- The forbidden state says plainly what happened ("You do not have access"), what to do about it, and offers one way back.

What works in B:

- The home summary sentence ("9 of 14 calls succeeded, 2 calls need your review") is easier to read than three separate counters.
- The empty search result explains itself and suggests a next step. The search field's focus ring is clearly visible on the warm surface.
- The warm surfaces and rounded cards give a calmer look. That look is now available as the production `harbor` preset.

Weaknesses found, in the prototypes only:

- **B, call detail (desktop):** the metadata grid has almost no space between the objective line and the "Started" label. The audio player sits directly under the last transcript line with no separating gap. The view looks cramped even though the page has plenty of empty space.
- **B, call history:** the card list fits phones well. On a 1440px desktop it shows one call per row in a centred column, so far fewer calls fit on screen than with A's table.
- **B, forbidden:** the heading still says "Users" above the "Administrator access required" card. The denied state therefore reads as part of the admin page rather than as its own outcome.
- **A, settings:** the view is titled "Appearance and recording" but shows only the recording switch. Neither prototype offers theme, preset or accent controls, so the appearance design was not explored in the prototypes.
- **A, dashboard (phone):** the page has no app name or header. B keeps a "CallHarbor" header bar on phones.
- **Both, admin:** the admin view is a placeholder with a "Simulate non-admin" button and no user list, so neither prototype explored the administration layout.
- **Both, audio:** the player shows `0:00 / 0:00` because the prototypes have no audio source. The playback design was not explored either.

Flows the prototypes cannot show:

- **Prototype A has no empty-search state.** It has no search field, and the "Failed" filter still matches fixture rows, so the "No calls match this filter." message cannot be reached with the fixture data. Adding one would have meant inventing a prototype feature, so the gap is recorded instead.
- **Prototype B has no separate forbidden page.** Its denied state is the admin tab after "Simulate non-admin", and that is what is captured as its forbidden view.
- Neither prototype has onboarding, sign-in, AI profiles, recording consent, audit, an error state or zoom behaviour. These were designed in production and are reviewed from the production baselines in `web/tests-e2e/__screenshots__/`, not here.

None of these weaknesses reverse the decision. The ones in B support it: B's layout suits small lists and loses density on desktop, which matters most for an operations tool. For A's gaps, the production baselines in `web/tests-e2e/__screenshots__/` show the following:

- **Appearance controls:** present in production. `visual-screens.spec.ts/settings-light-*.png` shows the theme, preset, accent, density and preview controls.
- **Admin layout:** present in production. `visual-admin.spec.ts/admin-users-*.png` and `admin-audit-*.png` show the user list with actions, the create-user form and the filtered audit log.
- **Phone header:** still open. At phone widths production shows the navigation and the "Signed in as" line, but no "CallHarbor" app name (for example `settings-light-320.png`). Resolved by #208: the phone top app bar now shows the "CallHarbor" brand with a Menu button. Whether phones should show the app name is a design question for the DEV-32 review. This review does not decide it.

## Decision

Prototype A is the production direction. CallHarbor is an operations tool for call history, administration and diagnostics. The dense table and sidebar suit repeated scanning of many calls better than B's card-led layout. B's warmer surfaces are kept as the `harbor` preset, so users can still pick that look.

## Open item

Direction A was selected by the human board user (decision 60c30a5f). The agent review above covers the committed prototype screenshots only. It is not a human visual approval. The final visual check of the release candidate still belongs to the DEV-32 Human Acceptance gate.
