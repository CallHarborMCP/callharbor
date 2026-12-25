# CallHarbor design system

Source: `web/src/design/`. Components consume tokens and do not hard-code colours.

## How to check

- `npm run check:design` (`web/scripts/check-design-classes.mjs`) checks the `ch-*` classes against `design-system.css`.
- `web/tests-unit/designSystem.test.ts` runs the same class check in the unit suite.
- Visual regression baselines and their settings are in [browser-e2e.md](../development/browser-e2e.md).

## Tokens

`tokens.css` defines CSS custom properties on `:root`, selected by data attributes set on `<html>` (`AppearanceProvider.tsx` sets `data-theme`, `data-preset`, `data-accent` and `data-density`):

- `data-theme`: `light` or `dark`, under `[data-theme="dark"]`. `system` follows `prefers-color-scheme`.
- `data-preset`: `console` (default) or `harbor`.
- `data-accent`: `blue` (default), `teal`, `violet` or `green`.
- `data-density`: `comfortable` (default) or `compact`.

Spacing (`--space-1` to `--space-4`, and `--space-6`), radius, control size (`--control-min`, 44px tap target), focus ring (`--focus-ring-width`, 3px) and motion durations are tokens. With reduced motion, `--motion-fast` and `--motion-base` are 0ms.

## Appearance preferences

- Model and validation: `appearance.ts`. Unknown values fall back to defaults per field. Defaults are `system`, `console`, `blue` and `comfortable`.
- Provider: `AppearanceProvider.tsx` applies the attributes and follows OS scheme changes.
- Settings UI: `AppearanceSettings.tsx`, English-only copy.
- Storage: per user on the server, through `GET` and `PUT /api/preferences/appearance` (`internal/identity/http.go`, table `user_preferences` in `internal/storage/preferences.go`). `localStorage` holds a per-user cache for the first paint. On sign-in, the server value overwrites that cache (`AppearanceProvider.tsx`, `saveAppearance` on the fetched value).

A choice saved on one device applies on another after sign-in. `functional-gaps.spec.ts` checks this against the real server and SQLite.

## Layout and responsiveness

- Desktop (above 768px): a sidebar with the brand, grouped navigation (Calls, Configuration and, for administrators, Administration), and the signed-in account at its foot. The sidebar is sticky at the top of the viewport and as tall as the viewport (`100vh`, or `100dvh` where supported). When its content is taller, it scrolls itself, so the account block and Sign out stay reachable (`design-system.css`, the `.ch-sidebar` rules).
- Phone and tablet (768px and below): a compact sticky top app bar with the brand and a Menu button. Menu opens a panel (`aside.ch-sidebar`) with the same grouped navigation and the account block, in one column. The open panel is `position: fixed` under the bar, fills the space below it and scrolls itself when taller. At these widths `html` has `scroll-padding-top: var(--topbar-height)`, so a control that Tab or Shift+Tab reaches is scrolled clear of the bar.
- No horizontal scrolling of the page. The widths captured for each screen are listed in [What is captured](../development/browser-e2e.md#what-is-captured).
- Breakpoints in `design-system.css`: 768px (phone and tablet), 360px (narrow phone), 560px (two-column fields and grants), and 960px (dashboard and call-detail two-column layouts).
- The calls list renders a table or a card list, chosen by `useMediaQuery(PHONE_QUERY)` at `(max-width: 768px)` (`useMediaQuery.ts`). Only the chosen layout is in the DOM.
- Signed-out screens (setup, sign-in and the gate error) use `.ch-gate`. It centres one column of at most 26rem (`.ch-gate > *`).
- The "Continue with Sim" link is in `.ch-gate .ch-provider-links a`, with a `--control-min` (44px) minimum height. `visual-oauth.spec.ts` asserts that the link is at least 44px tall and sits at least 8px below the Sign in button.
- Forms (setup, sign-in, admin user creation and password reset) use `ch-form` and `ch-field`. Labels sit above their inputs at 390px. `visual-wizard.spec.ts` and `visual-admin.spec.ts` assert this.

## Navigation

- Sections are URL paths: `/` (dashboard), `/calls`, `/calls/{id}`, `/profiles` and `/apps`. Settings has three pages: `/settings` (Appearance), `/settings/recording` (Recording and retention) and `/settings/sign-in` (Sign-in methods), with a `Settings sections` sub-navigation above the h1. An unknown settings address shows "Page not found". Back and forward work.
- Administration is under `/admin/{area}` for administrators: `users`, `policies`, `sharing`, `audit`, `diagnostics` and `content` (`web/src/shell/routes.ts`, `adminAreas.ts`). `/users` is an alias of the Users area.
- Navigation items are buttons in a `Sections` landmark (`AppShell.tsx`), grouped under headings, with `aria-current="page"` on the active item. The visible label is the accessible name. The administration group has no heading and no name, because its one item already says "Administration".
- After a view change, focus moves to that view's h1.
- At 768px and narrower, the Menu button has `aria-expanded` and `aria-controls`. Choosing a destination closes the panel. Escape closes it and returns focus to Menu. The Menu also closes on back and forward, and when the viewport becomes desktop. The closed panel is not in the tab order, and its Escape listener runs only while the panel is open.
- Non-administrators see no Administration group. Opening `/users` or any `/admin/*` path shows "This page is available to administrators only." (`ADMIN_RESTRICTED_MESSAGE`, `adminAreas.ts`). The server still returns 403 for the underlying API.
- Administrators see one "Administration" item with the full label, with no short form and no `aria-label`. `admin.spec.ts` checks that the label stays on one line at 320, 360, 768 and 1440px.
- Inside an administration area, a sub-navigation (`nav.ch-subnav`, labelled "Administration sections") sits above the h1. Its six links are real links, and the current one has `aria-current="page"`. Tab order is primary navigation, then the sub-navigation, then the h1 and content.

## Administration

- `ch-subnav`: the area links. It wraps and never scrolls sideways. Two per row at 360px and narrower.
- `ch-limit-field` and `ch-limit-cap`: a limit input with its installation cap beside it. Two columns from 560px, one column below.
- `ch-choice-list` and `ch-choice`: radio option cards. The selected card is outlined and tinted, so colour is not the only cue.
- Users (`UserAdmin.tsx`): each row shows the role, status, counts and the actions Make admin / Make user, Deactivate / Activate, Unlink SSO, and Revoke sessions and app access. Password reset is not open in the row. "Reset password" reveals a form with a "New password for {user}" field and Save password / Cancel. Opening focuses the field. Escape or Cancel closes the form, clears the typed value and returns focus to the button. A failed save keeps the form open with the value. A successful save closes it. The disclosure has `aria-expanded` and `aria-controls`.
- `ch-row-reset`: the row's reset form, capped at 28rem, with a top rule separating it from the actions.
- `ch-create-user`: the Create user form in its own `ch-panel`, capped at 36rem, below the users list.
- On the signed-in administrator's own row, a hint reads "You cannot change your own role or status. Another administrator must do it." It sits under the row's actions (`UserAdmin.tsx`).
- `ch-table-wrap:focus-visible`: the focus ring for a scrolling table wrapper, which takes keyboard focus.
- `ch-badge--outcome-denied`: the audit "Denied" outcome. The text carries the meaning, not the colour.
- `ch-diagnostics-panels`: the diagnostics detail panels. One column on phones, two from 768px.
- `ch-diagnostics` and `ch-content-access`: the roots of the diagnostics and content access screens. They are grids that may shrink, so wide content cannot widen the page.
- Destructive confirmations use `ch-grant-confirm` (`ConfirmGroup.tsx`, `role="group"` with a label). Focus opens on the safe button. Escape cancels and returns focus to the trigger.

## Dashboard

- Stats come from one request per window: "Last 7 days", "Last 30 days" and "All time" (`DashboardView.tsx`). The window control uses `aria-pressed`. The default is "Last 7 days". Visual baselines always use "All time", because "Last 7 days" depends on the live clock.
- Layout, top to bottom: the window control, a compact KPI strip (`ch-kpis`: Total calls, Connected calls, Success rate), then recent calls beside the task outcome and cost panels from 960px (one column below). Technical status is last, in a collapsed `<details>`.
- Connected calls and task success are separate figures. The connected-calls note says it reached the recipient and is not task success. Success rate counts only assessed calls. It shows "—" when none are assessed, with "No assessed calls yet" beneath (`formatRate`, `successRate` in `calls/format.ts`).
- Technical status lists only the states that have calls. It says how a call ran, not whether the task was done.
- Costs are grouped by currency and never summed across currencies. "Confirmed (provider-reported)" and "Estimated" are separate groups. Calls without cost data are counted in a note.
- A window with no calls hides the outcome, cost and technical panels. The recent-calls panel does not follow the window: it lists the five latest calls, and shows "No calls yet" only when the account has none.

## Badges

- Status and outcome are text badges (`ch-badge`, with `ch-badge--{status}` and `ch-badge--outcome-{outcome}` modifiers). Colour supports the text and never replaces it.
- Pending assessment is dashed (`ch-badge--outcome-pending`), to read as "not yet known" rather than as a result.

## Table and card patterns

- Desktop table: `<caption>`, `<th scope="col">` headers, and the recipient as the only link in the row.
- Phone card list: each card is one link to the call. The recipient and muted number share the first line, time and duration the second, then badges with the cost (shown only when it has an amount) on the last row.
- Filters: the search field's character limit and separator hint sit under the input and are linked with `aria-describedby`. Status and Outcome selects sit side by side on phones.
- A missing recipient reads "No recipient recorded". Timestamps use `<time dateTime>`.

## Accessibility

- The focus ring uses the `--focus-ring-width` token (3px) on all interactive controls.
- Toggle groups use `aria-pressed`. Swatch buttons are labelled.
- Settings changes are announced through a polite live region. The calls list announces its count and "more calls loaded" the same way.
- Visual captures run axe with the `wcag2a`, `wcag2aa`, `wcag21a`, `wcag21aa` and `wcag22aa` tags (`visual-helpers.ts`). Critical and serious violations fail the capture.

## Call detail

`/calls/{id}` is one page of independent sections. Each section has its own loading, error and Retry state, and aborts its request on unmount. A failed section never hides the others.

- Layout: one column on phones and tablets (`.ch-detail-layout`). From 960px, the main column (summary, outcome, recording, conversation) sits beside a side column (brief, timeline, technical details). The side column's disclosures are collapsed by default.
- Summary header (`CallFacts.tsx`): the recipient is the title, then the number, the status and outcome badges, and the date, connected time, cost, language, answered and ended times. The status-versus-outcome note appears once, here. Raw codes are not shown in the header.
- Outcome (`OutcomePanel.tsx`): the outcome badge and one sentence, then the reasons in words and the evidence. Evidence lists the criterion number and text, a Met or Not met badge, and a link that moves focus to `#turn-{seq}` without changing the URL. The transcript is always rendered, so the link works whatever the side column shows. A turn that is not loaded yet gets no focus. A status line names the turn and points to Retry or "Load more turns". Pending reads "Not assessed yet". Raw reason and event codes are in Technical details.
- Recording (`RecordingPlayer.tsx`): directly above the conversation. It shows "Recording was off for this call." when recording was off. Otherwise, the metadata decides the state: a native `audio` element for complete or partial audio, "Recording in progress" with no player, or a plain message for 404 and 503. Partial recordings show a warning with their flags, and their raw codes are in a "Technical codes" disclosure. The download link uses `download_path?download=1`.
- Conversation (`TranscriptPanel.tsx`): always rendered. Each turn is a row, `li#turn-{seq}`, with a speaker label (Assistant, Recipient or System) and a left accent rule. System turns use a dashed rule, so the speaker is never shown by colour alone. The start time is a seek button when the recording can play. A "Partial" badge marks partial turns. Paged with "Load more turns".
- Brief (`BriefPanel.tsx`): a collapsed disclosure with the full brief, with no truncation. Text uses `white-space: pre-wrap` and `overflow-wrap: anywhere` (`.ch-brief-text`). Success criteria are a numbered list, because evidence refers to them by index. A purged brief reads "This call's brief was removed by retention."
- Timeline (`EventTimeline.tsx`): a collapsed disclosure. Each event shows its label, time, state and reason in words. Problems carry a text marker, "Problem:", and a left rule. Each event has a "Technical" disclosure with its raw codes. Paged with "Load more events".
- Technical details (`TechnicalDetails.tsx`): a collapsed disclosure with the raw identifiers: the technical status and reason codes, the task outcome code, the assessment source, the outcome reason codes, the evidence references, and the brief record (version and sha256).
- Disclosures are native `details` elements with a `summary` that holds the section heading, so the region keeps its heading name. Each summary is at least 44px tall (`.ch-disclosure details > summary`).

Tokens used on the call detail: `--accent` for the assistant rule and cues, `--muted` for the recipient rule and secondary text, `--warn` for partial banners, `--fail` only with the problem rule and the error alert, and `--accent-soft` for the focused turn.

Call detail baselines are `call-detail-recorded-{width}` (320 to 1440px) and `call-detail-recorded-dark-390`, captured from the production build on the visual server with synthetic seeded data. See [browser-e2e.md](../development/browser-e2e.md).

## Coverage outside the visual matrix

- The recording-off call detail is covered by functional tests (`call-detail.spec.ts`, "Recording was off for this call.") and by `settings.spec.ts`, not by a baseline.
- The "Last 7 days" window is covered by unit tests (`DashboardView.test.tsx`), not by a visual baseline.
- The prototypes in `web/prototypes/` are checked by the `prototypes` project against the baselines in `docs/design/screenshots/`. Their decision record is in [direction-review.md](direction-review.md).
